  function extractWorkerTargetFromEl(a) {
    if (!a || a.id === "wd-popout" || a.closest?.("#worker-drawer")) return null;
    const href = a.getAttribute?.("href") || "";
    const directWorker = String(a.dataset?.openWorker || a.dataset?.sideWorker || a.dataset?.railWorker || a.dataset?.worker || a.dataset?.tdWorker || a.dataset?.npWorker || "").trim();
    const archiveOnly = a.dataset?.archiveOnly === "1";
    if (archiveOnly) {
      const histId = String(a.dataset?.histId || "").trim()
        || (href.startsWith("#/h/") ? decodeURIComponent(href.slice(4)).trim() : "");
      if (histId) return { worker: directWorker !== ROUTER ? directWorker : "", paneId: "", histId, archiveOnly: true };
    }
    if (directWorker && directWorker !== ROUTER) {
      const paneId = String(a.dataset?.paneId || a.dataset?.railPane || "").trim()
        || (href.startsWith("#/p/") ? decodeURIComponent(href.slice(4)).trim() : "")
        || paneOf(directWorker) || "";
      const histId = String(a.dataset?.histId || "").trim()
        || (href.startsWith("#/h/") ? decodeURIComponent(href.slice(4)).trim() : "");
      return { worker: directWorker, paneId, histId };
    }
    if (a.classList?.contains("event")) {
      const ref = String(a.dataset?.ref || "").trim();
      if (ref && ref !== ROUTER && !ref.startsWith("h:") && !isPeerRef(ref)) {
        const paneId = href.startsWith("#/p/") ? decodeURIComponent(href.slice(4)) : (paneOf(ref) || "");
        const histId = href.startsWith("#/h/") ? decodeURIComponent(href.slice(4)) : "";
        return { worker: ref, paneId, histId };
      }
    }
    if (href.startsWith("#/w/")) {
      const wName = decodeURIComponent(href.slice(4)).trim();
      if (wName && wName !== ROUTER) {
        return { worker: wName, paneId: paneOf(wName) || "", histId: "" };
      }
    }
    if (href.startsWith("#/p/")) {
      const paneId = decodeURIComponent(href.slice(4)).trim();
      if (paneId) {
        const ag = find(paneId);
        const wName = ag && ag.name && ag.name !== ROUTER ? ag.name : "";
        return { worker: wName, paneId, histId: "" };
      }
    }
    if (href.startsWith("#/h/")) {
      const histId = decodeURIComponent(href.slice(4)).trim();
      const hRec = histId ? hist.find((x) => x.id === histId) : null;
      const wName = String(a.dataset?.ref || hRec?.name || "").trim();
      if (wName && wName !== ROUTER && !wName.startsWith("h:") && !isPeerRef(wName) && (getWorkerLookup().byName.has(wName) || a.classList?.contains("event") || a.closest?.(".mem-crew"))) {
        return { worker: wName, paneId: "", histId };
      }
    }
    return null;
  }

  function openWorkerFromLink(a, ev, fromThreadRoot = "", opts = {}) {
    if (!a || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || ev.button !== 0) return false;
    if (!opts.allowAnyView && view !== "calico") return false;
    const target = extractWorkerTargetFromEl(a);
    if (!target) return false;
    ev.preventDefault();
    const inSuper = !!(a.closest?.("#super-thread") || $("#super-thread")?.contains?.(a));
    const anchorEntryId = inSuper ? (a.closest?.(".msg[data-id], .event[data-id]")?.dataset?.id || "") : "";
    openWorkerDrawer({ worker: target.worker, paneId: target.paneId, histId: target.histId, archiveOnly: !!target.archiveOnly, fromThreadRoot, anchorEntryId });
    return true;
  }

  $("#super-thread").addEventListener("click", async (e) => {
    const msgSgBtn = e.target.closest?.(".msg-suggest");
    if (msgSgBtn) {
      e.preventDefault();
      e.stopPropagation();
      acceptComposerSuggest(msgSgBtn.dataset?.msgSuggest || "");
      return;
    }
    const dismissNudge = e.target.closest?.('[data-act="dismiss-mobile-nudge"]');
    if (dismissNudge) {
      e.preventDefault();
      e.stopPropagation();
      store.set("nudge.mobileDismissed", true);
      renderSuper({ force: true });
      return;
    }
    const openMobConn = e.target.closest?.('[data-act="open-mobile-connect"]');
    if (openMobConn) {
      e.preventDefault();
      e.stopPropagation();
      openMobileConnectSheet();
      return;
    }
    const morningYes = e.target.closest?.('[data-act="morning-nudge-yes"]');
    if (morningYes) {
      e.preventDefault();
      e.stopPropagation();
      handleMorningNudgePick(true);
      return;
    }
    const morningNo = e.target.closest?.('[data-act="morning-nudge-no"]');
    if (morningNo) {
      e.preventDefault();
      e.stopPropagation();
      handleMorningNudgePick(false);
      return;
    }
    const wkLink = e.target.closest('a[data-open-worker], a.event[href], a.need[href], .ask-head a[href], a[href^="#/w/"], a[href^="#/p/"], a[href^="#/h/"]');
    if (wkLink && openWorkerFromLink(wkLink, e, "")) return;
    const idea = e.target.closest("[data-idea]")?.dataset.idea;
    if (idea) {
      const superInp = superInputEl();
      if (superInp) {
        superInp.value = idea;
        grow(superInp);
        $("#super-composer")?._syncComposerUI?.();
        superInp.focus();
      }
    }
  });

  const AGY_EFFORT_RE = /-(low|medium|high|xhigh|max)$/i;
  const PI_THINKING_SUFFIX_RE = /:(off|minimal|low|medium|high|xhigh|max|auto)$/i;
  function agyRejectsEffort(model) {
    const m = (model || "").trim();
    return AGY_EFFORT_RE.test(m) || /orchestrator/i.test(m);
  }
  function effortsFor(info, kind, model) {
    const sel = String(model || "").trim();
    if ((kind === "cursor" || kind === "cursor-agent") && /\[[^\]]*\beffort\s*=/i.test(sel)) return [];
    if ((kind === "agy" || kind === "antigravity") && sel && agyRejectsEffort(sel)) return [];
    if ((kind === "pi" || kind === "omp" || kind === "oh-my-pi") && sel && PI_THINKING_SUFFIX_RE.test(sel)) return [];
    const id = sel || String(info?.default || "").trim();
    const m = id && Array.isArray(info?.models) ? info.models.find((x) => x?.id === id) : null;
    if (m && Array.isArray(m.efforts) && (sel || m.efforts.length)) return m.efforts;
    return Array.isArray(info?.efforts) ? info.efforts : [];
  }
  function defaultModelName(info) {
    const id = String(info?.default || "").trim();
    return id && id.toLowerCase() !== "default" ? catalogModelName((info.models || []).find((m) => m?.id === id) || { id }) : "";
  }
  function normModelKind(kind) {
    const k = String(kind || "").trim();
    if (k === "antigravity") return "agy";
    if (k === "cursor-agent") return "cursor";
    if (k === "oh-my-pi") return "omp";
    return k;
  }
  function formatRunModelDisplay(run, kind, info = {}) {
    let [model, effort] = run;
    model = String(model || "").trim();
    if (model.toLowerCase() === "default") model = "";
    effort = normalizeEffortValue(effort);
    const own = !model;
    if (own) {
      model = String(info.default || "").trim();
      if (model.toLowerCase() === "default") model = "";
    }
    if (!effort && info.default_effort && effortsFor(info, kind, model).includes(info.default_effort)) {
      effort = normalizeEffortValue(info.default_effort);
    }
    const modelName = modelNameOf(model, { info, kind }), effortLabel = effortBeside(modelName, effort);
    const modelMain = modelName ? modelName + (own ? tx("common.defaultParen", "（默认）") : "") : tx("common.defaultModel", "默认模型");
    const modelEffort = effortLabel;
    const modelStr = modelName ? (effortLabel ? `${modelName} · ${effortLabel}` : modelName) : (effortLabel || modelMain);
    const modelTitle = [engineDisplayName(kind), model || modelName, effortLabel].filter(Boolean).join(" · ");
    return { model, rawModel: model, effort, own, modelName, modelMain, modelEffort, modelStr, modelTitle };
  }
  function emptyModelInfo(kind) {
    const k = normModelKind(kind);
    return {
      models: [],
      efforts: k === "agy" ? []
        : k === "pi" ? ["off", "minimal", "low", "medium", "high", "xhigh", "max"]
        : k === "omp" ? ["off", "minimal", "low", "medium", "high", "xhigh", "max", "auto"]
        : ["low", "medium", "high", "xhigh", "max"],
    };
  }
  function hasModelCatalog(info) {
    return !!(info && Array.isArray(info.models) && info.models.length > 0);
  }
  async function modelsFor(kind, machine, opts = {}) {
    const normKind = normModelKind(kind);
    const key = normKind + "@" + (machine || "");
    const force = !!opts?.refresh;
    const passive = !!opts?.passive;
    const now = Date.now();
    const stale = modelInfoAt[key] && (now - modelInfoAt[key] > MODEL_INFO_TTL_MS);
    if (force || stale) {
      delete modelInfo[key];
      delete modelInfoAt[key];
    }
    if (force || !passive) {
      delete modelWarmRetryAt[key];
      if (force) delete modelWarmBackoffMs[key];
    }
    if (!modelInfo[key]) {
      if (passive && !force && modelWarmRetryAt[key] && now < modelWarmRetryAt[key]) {
        return modelInfoResolved[key] || emptyModelInfo(normKind);
      }
      const q = new URLSearchParams({ kind: normKind });
      if (machine) q.set("machine", machine);
      if (force) q.set("refresh", "1");
      let failed = false;
      // A launch-prefs reply can carry the same local catalog. Let later
      // pickers share it through the usual cache and expiry path.
      const ready = !force && !machine && opts?.localInfo?.kind === normKind && hasModelCatalog(opts.localInfo);
      const req = (ready ? Promise.resolve(opts.localInfo) : api("/api/models?" + q)).catch(() => {
        failed = true;
        return emptyModelInfo(normKind);
      }).then((info) => {
        const normalized = info && typeof info === "object" ? info : emptyModelInfo(normKind);
        if (!failed && hasModelCatalog(normalized)) {
          modelInfoResolved[key] = normalized;
          modelInfoAt[key] = Date.now();
          delete modelWarmRetryAt[key];
          delete modelWarmBackoffMs[key];
        } else {
          if (modelInfo[key] === req) delete modelInfo[key];
          const nextBackoff = Math.min(60000, (modelWarmBackoffMs[key] || 7500) * 2);
          modelWarmBackoffMs[key] = nextBackoff;
          modelWarmRetryAt[key] = Date.now() + nextBackoff;
          if (!hasModelCatalog(modelInfoResolved[key])) {
            delete modelInfoResolved[key];
          } else if (failed) {
            return modelInfoResolved[key];
          }
        }
        return normalized;
      });
      modelInfo[key] = req;
    }
    return modelInfo[key];
  }
  let target = null, targetDefault = null, targetExpanded = false, _renderTargetSig = "";
  let lastTargetEffState = { hideEff: false, eff: "", defOwn: "", modelLabel: "", machineName: "", manyMachines: false };
  var _composerDispatchBarEnabled = null;
  function composerDispatchBarEnabled() {
    if (_composerDispatchBarEnabled === null) {
      _composerDispatchBarEnabled = typeof store !== "undefined" ? store.get("composerDispatchBarEnabled", false) === true : false;
    }
    return _composerDispatchBarEnabled === true;
  }
  function applyComposerDispatchBarPref(nextEnabled, opts = {}) {
    const on = nextEnabled === true;
    const prev = composerDispatchBarEnabled();
    const changed = prev !== on;
    _composerDispatchBarEnabled = on;
    if (opts.persist !== false && typeof store !== "undefined") {
      store.set("composerDispatchBarEnabled", on);
    }
    if (changed && !on) {
      target = null;
      targetExpanded = false;
      _renderTargetSig = "";
      if (pickOpen && $("#t-controls")?.contains(pickOpen)) closePick();
    } else if (changed) {
      _renderTargetSig = "";
    }
    const bar = $("#t-bar");
    if (bar) bar.hidden = !on;
    if (on) {
      if (changed || !targetDefault) void renderTarget(!targetDefault);
      else updateDispatchBar();
    } else {
      updateDispatchBar();
    }
    if (changed && opts.rerender && typeof renderPrefs === "function" && typeof view !== "undefined" && view === "prefs") {
      renderPrefs();
    }
    return changed;
  }
  function targetOverrideFlags() {
    const d = targetDefault || { machine: "", kind: "claude", model: "", effort: "" };
    if (!composerDispatchBarEnabled()) {
      return {
        any: false,
        machineChanged: false, kindChanged: false, modelChanged: false, effortChanged: false,
        t: { ...d }, d, model: d.model || "", eff: "",
      };
    }
    const t = targetNow();
    const { model, effort, d: md } = modelNow(t);
    const machineChanged = t.machine !== d.machine;
    const kindChanged = t.kind !== d.kind;
    const modelChanged = (model || "") !== (md.model || "");
    const eff = lastTargetEffState.hideEff ? "" : (effort || "");
    const defOwn = lastTargetEffState.hideEff ? "" : (md.effort || "");
    const effortChanged = !lastTargetEffState.hideEff && eff !== defOwn && eff !== "";
    return {
      any: machineChanged || kindChanged || modelChanged || effortChanged,
      machineChanged, kindChanged, modelChanged, effortChanged,
      t, d, model, eff,
    };
  }
  function updateDispatchBar() {
    const bar = $("#t-bar"), toggle = $("#t-toggle"), lbl = $("#t-toggle-lbl"), controls = $("#t-controls"), reset = $("#t-reset");
    const enabled = composerDispatchBarEnabled();
    if (bar) bar.hidden = !enabled;
    if (!enabled) {
      if (controls) controls.hidden = true;
      if (bar) bar.classList.add("is-collapsed");
      if (toggle) {
        toggle.setAttribute("aria-expanded", "false");
        toggle.classList.remove("is-override");
      }
      if (reset) reset.hidden = true;
      syncQuotaContext();
      return;
    }
    if (!bar || !toggle || !controls) {
      syncQuotaContext();
      return;
    }
    const ov = targetOverrideFlags();
    const expanded = targetExpanded;
    bar.classList.toggle("is-collapsed", !expanded);
    controls.hidden = !expanded;
    toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
    toggle.classList.toggle("is-override", ov.any);
    if (reset) reset.hidden = !ov.any;

    const d = ov.d;
    const ms = (state.machines || []).filter((m) => !m.hub);
    const defMachineObj = ms.find((m) => m.id === d.machine);
    const defMachineName = defMachineObj ? machineDisplay(defMachineObj) : (d.machine || tx("common.localMachine", "本机"));
    const defKindLabel = pluginLabelOf(d.kind) || "Claude";
    const defModelShort = modelNameOf(d.model, { kind: d.kind }) || tx("common.defaultModel", "默认模型");
    const defParts = [ms.length > 1 ? defMachineName : "", defKindLabel, defModelShort].filter(Boolean);
    const fallbackDesc = tx("calico.dispatchFallbackTip", "按记忆偏好优先，未命中时兜底：{parts}（点击可临时指定本次派活目标）", { parts: defParts.join(" · ") });

    if (expanded) {
      if (lbl) lbl.textContent = ov.any ? tx("calico.dispatchOverrideLabel", "本次派活") : tx("calico.dispatchLabel", "派活");
      toggle.title = tx("calico.dispatchCollapseTip", "收起本次派活选项");
      toggle.setAttribute("aria-description", fallbackDesc);
    } else if (ov.any) {
      const chosen = [];
      if (ov.machineChanged && lastTargetEffState.machineName) chosen.push(lastTargetEffState.machineName);
      if (ov.kindChanged || ov.modelChanged || ov.effortChanged) chosen.push(pluginLabelOf(ov.t.kind));
      if (ov.modelChanged && lastTargetEffState.modelLabel) chosen.push(lastTargetEffState.modelLabel);
      if (ov.effortChanged && ov.eff) chosen.push(ov.eff);
      if (lbl) lbl.textContent = tx("calico.dispatchChosen", "本次 · {parts}", { parts: chosen.filter(Boolean).join(" · ") || tx("calico.dispatchSpecified", "已指定") });
      const tip = tx("calico.dispatchOverrideTip", "已临时覆盖本次派活：{parts}（点击展开调整，或点右侧恢复默认）", { parts: chosen.filter(Boolean).join(" · ") });
      toggle.title = tip;
      toggle.setAttribute("aria-description", tip);
    } else {
      if (lbl) lbl.textContent = tx("calico.dispatchDefault", "派活 · 默认");
      toggle.title = fallbackDesc;
      toggle.setAttribute("aria-description", fallbackDesc);
    }
    syncQuotaContext();
  }
  function resolveActiveQuotaContext() {
    const normKind = (k) => {
      const s = String(k || "").trim().toLowerCase();
      if (s === "antigravity") return "agy";
      if (s === "cursor-agent") return "cursor";
      if (s === "oh-my-pi") return "omp";
      return s;
    };
    const cachedDefaultModel = (kind, machine = "") => {
      if (!kind) return "";
      const info = modelInfoResolved[kind + "@" + (machine || "")] || modelInfoResolved[kind + "@"];
      return info?.default || "";
    };
    const warmDefaultModel = (kind, machine = "") => {
      if (!kind || cachePreAuth) return;
      const normKind = typeof normModelKind === "function" ? normModelKind(kind) : kind;
      const key = normKind + "@" + (machine || "");
      if (modelInfoResolved[key] || modelInfo[key]) return;
      if (modelWarmRetryAt[key] && Date.now() < modelWarmRetryAt[key]) return;
      modelsFor(normKind, machine || "", { passive: true }).then((info) => {
        if (info && (info.default || hasModelCatalog(info))) syncQuotaContext();
      }).catch(() => {});
    };

    const routerQuotaContext = (fallbackKind = "", fallbackModel = "", machine = "") => {
      const r = sup.router || {};
      const liveKind = normKind(r.kind || fallbackKind);
      const kind = normKind(r.quota_kind || liveKind);
      let model = r.model || fallbackModel || "";
      if (!model) {
        let modelKind = "";
        if (kind && (!liveKind || kind === liveKind)) {
          modelKind = kind;
        } else if (!r.fallback_active && !r.pending && typeof chpUseSettingsBase === "function" && chpUseSettingsBase(r) && chpSettingsBase?.router_kind) {
          modelKind = normKind(chpSettingsBase.router_kind);
        }
        if (modelKind) {
          model = cachedDefaultModel(modelKind, machine);
          if (!model) warmDefaultModel(modelKind, machine);
        }
      }
      return { kind, model, machine, source: "router" };
    };

    if (view === "pane" && current) {
      const v = find(current);
      if (v && v.is_agent) {
        if (v.name === ROUTER) {
          return routerQuotaContext(v.kind, v.run?.[0] || "", v.machine || "");
        }
        const w = v.run ? null : liveWorkerOf(v);
        const run = v.run || w?.run;
        const kind = normKind(v.run ? v.kind : (w?.kind || v.kind));
        const machine = v.run ? (v.machine || "") : (w?.machine || "");
        let model = run?.[0] || w?.model || "";
        if (!model && !hubOf(v.pane_id)) {
          model = cachedDefaultModel(kind, machine);
          if (!model) warmDefaultModel(kind, machine);
        }
        return { kind, model, machine, source: "pane" };
      }
    }

    if (view === "ext" && extCur) {
      if (extCur.startsWith("h:")) {
        const hid = extCur.slice(2);
        const h = (hist || []).find((x) => x.id === hid);
        if (h?.kind) {
          const kind = normKind(h.kind);
          const machine = h.machine || "";
          let model = h.model || "";
          if (!model) {
            model = cachedDefaultModel(kind, machine);
            if (!model) warmDefaultModel(kind, machine);
          }
          return { kind, model, machine, source: "history" };
        }
      } else {
        const e = (ext || []).find((x) => x.id === extCur);
        if (e?.kind) {
          const kind = normKind(e.kind);
          const machine = e.machine || "";
          let model = e.model || "";
          if (!model) {
            model = cachedDefaultModel(kind, machine);
            if (!model) warmDefaultModel(kind, machine);
          }
          return { kind, model, machine, source: "external" };
        }
      }
    }

    if (view === "calico") {
      const ov = targetOverrideFlags();
      if (targetExpanded || ov.kindChanged || ov.modelChanged || ov.effortChanged) {
        const kind = normKind(ov.t?.kind);
        const machine = ov.t?.machine || "";
        let model = ov.model || "";
        if (!model) {
          model = cachedDefaultModel(kind, machine);
          if (!model) warmDefaultModel(kind, machine);
        }
        return { kind, model, machine, source: "dispatch" };
      }
      if (activeWorkerKey) {
        const { supW, liveAgent } = resolveWorkerContext();
        if (liveAgent && liveAgent.is_agent) {
          const run = liveAgent.run || supW?.run;
          const kind = normKind(liveAgent.run ? liveAgent.kind : (supW?.kind || liveAgent.kind));
          const machine = liveAgent.run ? (liveAgent.machine || "") : (supW?.machine || "");
          let model = run?.[0] || supW?.model || "";
          if (!model && !(liveAgent.pane_id && hubOf(liveAgent.pane_id))) {
            model = cachedDefaultModel(kind, machine);
            if (!model) warmDefaultModel(kind, machine);
          }
          return { kind, model, machine, source: "worker" };
        }
      }
    }

    return routerQuotaContext("", "", "");
  }
  function resolveDispatchQuotaContext() {
    if (!composerDispatchBarEnabled()) {
      return { enabled: false, kind: "", model: "", machine: "", source: "dispatch" };
    }
    if (!targetDefault && !target) {
      return { enabled: true, kind: "", model: "", machine: "", source: "dispatch" };
    }
    const normKind = (k) => {
      const s = String(k || "").trim().toLowerCase();
      if (s === "antigravity") return "agy";
      if (s === "cursor-agent") return "cursor";
      if (s === "oh-my-pi") return "omp";
      return s;
    };
    const t = targetNow();
    const { model: chosenModel } = modelNow(t);
    const kind = normKind(t.kind);
    const machine = t.machine || "";
    let model = chosenModel || "";
    if (kind && !model) {
      const info = modelInfoResolved[kind + "@" + machine] || modelInfoResolved[kind + "@"];
      model = info?.default || "";
      if (!model && !cachePreAuth) {
        const key = kind + "@" + machine;
        if (!modelInfoResolved[key] && !modelInfo[key]) {
          modelsFor(kind, machine).then(() => syncQuotaContext()).catch(() => {});
        }
      }
    }
    return { enabled: true, kind, model, machine, source: "dispatch" };
  }
  function syncQuotaContext() {
    try { window.__calicoQuota?.onContextChange?.(); } catch {}
  }
  function resetTargetOverride() {
    target = null;
    targetExpanded = false;
    _renderTargetSig = "";
    closePick();
    renderTarget();
  }
  async function renderTarget(fresh) {
    if (!targetDefault || fresh) {
      _renderTargetSig = "";
      try {
        const fetchOpts = fresh === "force" ? undefined : { maxAgeMs: 5000 };
        const s = ((await fetchSettingsCached(fetchOpts)) || {}).settings || {};
        targetDefault = { machine: s.worker_machine || "", kind: s.worker_kind === "antigravity" ? "agy" : s.worker_kind === "oh-my-pi" ? "omp" : s.worker_kind || "claude", model: s.worker_model || "", effort: s.worker_effort || "" };
      } catch { targetDefault ||= { machine: "", kind: "claude", model: "", effort: "" }; }
    }
    const bar = $("#t-bar"), mSel = $("#t-machine"), kSel = $("#t-kind");
    if (!composerDispatchBarEnabled()) {
      if (bar) bar.hidden = true;
      const defMach = targetDefault?.machine || "";
      if (!pluginCatalogByMachine.has(defMach)) {
        loadAgentPlugins(defMach).catch(() => {});
      }
      syncQuotaContext();
      return;
    }
    if (bar) bar.hidden = false;
    if (!bar || !mSel || !kSel) { syncQuotaContext(); return; }
    const t = targetNow();
    const ms = (state.machines || [{ id: "", name: tx("common.localMachine", "本机"), local: true }]).filter((m) => !m.hub && (m.local ? state.ok !== false : m.online || m.id === t.machine));
    if (!pluginCatalogByMachine.has(t.machine || "")) {
      loadAgentPlugins(t.machine || "").then((rec) => {
        if ((rec?.plugins || []).length && targetNow().machine === t.machine) {
          _renderTargetSig = "";
          renderTarget();
        }
      }).catch(() => {});
    }
    const targetPlugins = standalonePluginsFor(t.machine || "");
    const mPickSub = (m) => {
      const parts = [];
      const alias = String(m.alias || "").trim();
      const raw = String(m.name || "").trim();
      if (alias && raw && raw !== alias) parts.push(raw);
      parts.push(m.local ? "hub" : (m.os || ""));
      if (m.id === targetDefault.machine) parts.push(tx("calico.defaultSuffixDot", " · 默认").replace(/^[ ·]+/, ""));
      return parts.filter(Boolean).join(" · ");
    };
    const pSig = targetPlugins.map((p) => `${p.id}:${p.label}:${p.installed ? 1 : 0}`).join(",");
    const sig = `${t.machine}|${t.kind}|${t.model ?? ""}|${t.effort ?? ""}|${targetDefault.machine}|${targetDefault.kind}|${targetDefault.model}|${targetDefault.effort}|${state.ok}|${pSig}|${ms.map((m) => `${m.id}:${m.name}:${m.alias || ""}:${m.online}:${(m.agents || []).join(",")}`).join(";")}`;
    if (!fresh && sig === _renderTargetSig) {
      updateDispatchBar();
      return;
    }
    _renderTargetSig = sig;
    const fill = (sel, html) => { if (sel._html !== html) { sel._html = html; sel.innerHTML = html; } };
    fill(mSel, ms.map((m) => `<option value="${esc(m.id)}" data-dot="${m.local || m.online ? "online" : "offline"}"
      data-sub="${esc(mPickSub(m))}" ${m.id === t.machine ? "selected" : ""}>${esc(machineDisplay(m))}</option>`).join(""));
    const have = ms.find((m) => m.id === t.machine)?.agents;
    const builtinOpts = [["claude", "Claude"], ["codex", "Codex"], ["windows-codex", "Windows Codex"], ["agy", "Antigravity"], ["doubao", "Doubao"], ["cursor", "Cursor"], ["pi", "Pi"], ["omp", "Oh My Pi"]].map(([k, l]) => {
      const missing = Array.isArray(have) && !have.includes(k);
      const sub = [missing ? tx("calico.notInstalledHere", "这台电脑没装") : "", k === targetDefault.kind ? tx("common.default", "默认") : ""].filter(Boolean).join(" · ");
      return `<option value="${k}" data-glyph="${k}" data-short="${KIND_LABEL[k]}" ${sub ? `data-sub="${sub}"` : ""} ${missing && k !== t.kind ? "disabled" : ""} ${k === t.kind ? "selected" : ""}>${l}</option>`;
    });
    const pluginOpts = targetPlugins.map((p) => {
      const missing = !p.installed;
      const sub = [missing ? tx("calico.notInstalledHere", "这台电脑没装") : String(p.protocol || "acp").toUpperCase(), p.id === targetDefault.kind ? tx("common.default", "默认") : ""].filter(Boolean).join(" · ");
      return `<option value="${esc(p.id)}" data-glyph="${esc(pluginGlyphKey(p))}" data-short="${esc(p.label || p.id)}" ${sub ? `data-sub="${esc(sub)}"` : ""} ${missing && p.id !== t.kind ? "disabled" : ""} ${p.id === t.kind ? "selected" : ""}>${esc(p.label || p.id)}</option>`;
    });
    fill(kSel, builtinOpts.concat(pluginOpts).join(""));
    mSel.value = t.machine; kSel.value = t.kind;
    mSel.hidden = ms.length < 2;
    syncPick(mSel); syncPick(kSel);
    mSel._pick?.classList.toggle("changed", t.machine !== targetDefault.machine);
    kSel._pick?.classList.toggle("changed", t.kind !== targetDefault.kind);
    lastTargetEffState.machineName = machineDisplay(ms.find((m) => m.id === t.machine)) || (t.machine || tx("common.localMachine", "本机"));
    lastTargetEffState.manyMachines = ms.length > 1;
    updateDispatchBar();
    renderModelChips();
  }
  const modelDefaults = (t) => targetDefault && t.kind === targetDefault.kind ? { model: targetDefault.model, effort: targetDefault.effort } : { model: "", effort: "" };
  const modelNow = (t) => { const d = modelDefaults(t); return { model: t.model ?? d.model, effort: t.effort ?? d.effort, d }; };
  let chipSeq = 0;
  async function renderModelChips() {
    const mSel = $("#t-model"), eSel = $("#t-effort");
    if (!mSel || !eSel) return;
    const seq = ++chipSeq, t = targetNow(), { model, effort, d } = modelNow(t);
    const info = await modelsFor(t.kind, t.machine);
    if (seq !== chipSeq) return;
    const list = [...(info.models || [])];
    if (model && !list.some((m) => m.id === model)) list.unshift({ id: model });
    const dispOf = catalogModelName;
    const mark = (v, dv) => (v === dv ? tx("calico.defaultSuffixDot", " · 默认") : "");
    const defName = defaultModelName(info);
    let html = d.model ? "" : `<option value="" data-short="${esc(defName ? tx("calico.defaultModelShort", "默认 · {name}", { name: defName }) : tx("common.defaultModel", "默认模型"))}" data-sub="${esc(defName ? tx("calico.nowModelDefault", "现在是 {name} · 默认", { name: defName }) : tx("calico.agentOwnSettingDot", "agent 自己的设置 · 默认"))}">${esc(tx("common.default", "默认"))}</option>`;
    html += list.map((m) => {
      const disp = dispOf(m);
      return `<option value="${esc(m.id)}" data-short="${esc(disp)}" data-sub="${esc((disp !== m.id ? m.id : "") + mark(m.id, d.model))}" ${m.id === model ? "selected" : ""}>${esc(disp)}</option>`;
    }).join("");
    if (mSel._html !== html) { mSel._html = html; mSel.innerHTML = html; }
    mSel.value = model;
    const effs = effortsFor(info, t.kind, model);
    const eff = effs.includes(effort) ? effort : "";
    const defOwn = effs.includes(d.effort) ? d.effort : "";
    const defE = defOwn || (effs.includes(info.default_effort) ? info.default_effort : "") || "";
    let ehtml = `<option value="" data-short="${esc(defE || tx("effort.defaultShort", "默认强度"))}" data-sub="${esc(defOwn ? tx("calico.dispatchDefSub", "派活默认") : tx("calico.agentOwnSettingShort", "agent 自己的设置"))}">${esc(tx("calico.defaultWithVal", "默认（{val}）", { val: defE || tx("effort.agentOwn", "agent 自己定") }))}</option>`;
    ehtml += effs.map((e) => `<option value="${esc(e)}" ${e === eff ? "selected" : ""}>${esc(e)}</option>`).join("");
    if (eSel._html !== ehtml) { eSel._html = ehtml; eSel.innerHTML = ehtml; }
    eSel.value = eff && eff !== defOwn ? eff : "";
    const hideEff = effs.length === 0;
    eSel.hidden = hideEff;
    eSel.disabled = hideEff;
    if (hideEff && pickOpen === eSel) closePick();
    syncPick(mSel); syncPick(eSel);
    mSel._pick?.classList.toggle("changed", model !== d.model);
    eSel._pick?.classList.toggle("changed", !hideEff && eff !== defOwn && eff !== "");
    const pickedModelObj = list.find((m) => m.id === model);
    lastTargetEffState.hideEff = hideEff;
    lastTargetEffState.eff = eff;
    lastTargetEffState.defOwn = defOwn;
    lastTargetEffState.modelLabel = model ? dispOf(pickedModelObj || { id: model }) : "";
    updateDispatchBar();
  }
  const pick = (o) => { target = { ...(target || {}), ...o }; };
  $("#t-toggle")?.addEventListener("click", () => {
    if (!composerDispatchBarEnabled()) return;
    targetExpanded = !targetExpanded;
    if (!targetExpanded) closePick();
    updateDispatchBar();
  });
  $("#t-reset")?.addEventListener("click", () => {
    if (!composerDispatchBarEnabled()) return;
    resetTargetOverride();
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && targetExpanded && !pickOpen && !document.querySelector("dialog[open]")) {
      ev.preventDefault();
      targetExpanded = false;
      updateDispatchBar();
    }
  });
  $("#t-machine")?.addEventListener("change", (e) => { if (!composerDispatchBarEnabled()) return; pick({ machine: e.target.value }); renderTarget(); });
  $("#t-kind")?.addEventListener("change", (e) => { if (!composerDispatchBarEnabled()) return; pick({ kind: e.target.value, model: undefined, effort: undefined }); renderTarget(); });
  $("#t-model")?.addEventListener("change", (e) => { if (!composerDispatchBarEnabled()) return; pick({ model: e.target.value, effort: undefined }); renderModelChips(); });
  $("#t-effort")?.addEventListener("change", (e) => { if (!composerDispatchBarEnabled()) return; pick({ effort: e.target.value || undefined }); renderModelChips(); });
  {
    const initBar = $("#t-bar");
    if (initBar) initBar.hidden = !composerDispatchBarEnabled();
  }
  const targetNow = () => {
    const d = targetDefault || { machine: "", kind: "claude", model: "", effort: "" };
    const t = { ...d };
    for (const [k, v] of Object.entries(target || {})) if (v !== undefined) t[k] = v;
    if (target && "kind" in target && t.kind !== d.kind) { t.model = target.model; t.effort = target.effort; }
    return t;
  };

  let replyTo = null;
  let replyToSetLatestId = "";
  let replyToHadPick = false;
  const isSuperComposerEmpty = () => {
    const inp = superInputEl();
    const form = $("#super-composer");
    return !(inp?.value || "").trim() && !form?._files?.length && !form?._notes?.().length;
  };
  function findOpenMainInlineBox(box = $("#super-thread")) {
    if (!box) return null;
    const forms = typeof box.querySelectorAll === "function"
      ? box.querySelectorAll("form.reply-inline[data-inline-box]")
      : (typeof box.querySelector === "function" ? [box.querySelector("form.reply-inline[data-inline-box]")].filter(Boolean) : []);
    for (const form of forms) {
      if (form && !form.hidden && form.isConnected !== false) {
        return form;
      }
    }
    return null;
  }
  function hasActiveFeedSelection(box = $("#super-thread")) {
    if (!box || typeof window === "undefined" || typeof window.getSelection !== "function") return false;
    let sel = null;
    try { sel = window.getSelection(); } catch { return false; }
    if (!sel || sel.isCollapsed) return false;
    const text = typeof sel.toString === "function" ? String(sel.toString() || "").trim() : "";
    if (!text) return false;
    const inBox = (node) => {
      if (!node) return false;
      if (node === box) return true;
      const el = node.nodeType === 1 ? node : (node.parentElement || node.parentNode);
      if (!el) return false;
      if (typeof box.contains === "function") return box.contains(el);
      let cur = el;
      while (cur) {
        if (cur === box) return true;
        cur = cur.parentElement || cur.parentNode;
      }
      return false;
    };
    if (inBox(sel.anchorNode) || inBox(sel.focusNode)) return true;
    if (typeof sel.rangeCount === "number" && sel.rangeCount > 0 && typeof sel.getRangeAt === "function") {
      try {
        const range = sel.getRangeAt(0);
        if (range && (inBox(range.startContainer) || inBox(range.endContainer) || inBox(range.commonAncestorContainer))) return true;
      } catch {}
    }
    return false;
  }
  function getCalicoScrollLock(box = $("#super-thread")) {
    const af = getActiveInlineFocus();
    if (af) {
      return { reason: "inline", entryId: af.entryId || openInlineDecisionId || "", boxEl: af.inp?.closest?.("[data-inline-box]") || null };
    } else {
      const focusedBox = findVisibleMainInlineBox(document.activeElement);
      if (focusedBox) {
        return { reason: "inline", entryId: focusedBox.dataset?.inlineBox || openInlineDecisionId || "", boxEl: focusedBox };
      }
      const openBox = findOpenMainInlineBox(box);
      if (openBox) {
        return { reason: "inline", entryId: openBox.dataset?.inlineBox || openInlineDecisionId || "", boxEl: openBox };
      }
      if (openInlineDecisionId && chatEntries().some((e) => e?.id === openInlineDecisionId)) {
        return { reason: "inline", entryId: openInlineDecisionId, boxEl: null };
      }
      if (replyTo?.mode === "supplement" && replyTo.entry) {
        return { reason: "inline", entryId: replyTo.entry, boxEl: null };
      }
    }
    if (hasActiveFeedSelection(box)) {
      return { reason: "selection", entryId: "", boxEl: null };
    }
    if (replyTo?.entry) {
      return { reason: "typing", entryId: replyTo.entry, boxEl: null };
    }
    if (inputHasFocus(superInputEl()) && (superComposing || !isSuperComposerEmpty())) {
      return { reason: "typing", entryId: "", boxEl: null };
    }
    return null;
  }
  function isCalicoAutoScrollLocked(box = $("#super-thread")) {
    return !!getCalicoScrollLock(box);
  }
  function resolveQuoteEntryTopic(entry) {
    if (!entry) return "";
    const direct = typeof cleanTopicText === "function" ? cleanTopicText(entry.topic) : String(entry.topic || "").trim();
    if (direct) return direct;
    if (entry.id && typeof computeReplyThreads === "function" && typeof allKnownEntries === "function") {
      const info = computeReplyThreads(allKnownEntries());
      const rootId = info?.allMsgToRoot?.get(entry.id) || "";
      const th = rootId ? info.allThreads?.get(rootId) : null;
      const thTopic = typeof cleanTopicText === "function" ? cleanTopicText(th?.topic) : String(th?.topic || "").trim();
      if (thTopic) return thTopic;
    }
    return "";
  }
  const setReply = (e, opts = {}) => {
    const mode = opts.mode === "supplement" ? "supplement" : "quote";
    const rawExcerpt = typeof opts.excerptText === "string"
      ? opts.excerptText
      : (opts.excerpt && typeof opts.text === "string" ? opts.text : "");
    const excerptText = rawExcerpt ? cleanSelectionQuoteText(rawExcerpt) : "";
    const resolvedTopic = e
      ? (typeof cleanTopicText === "function"
        ? cleanTopicText(opts.topic || resolveQuoteEntryTopic(e))
        : String(opts.topic || "").trim())
      : "";
    replyTo = e ? {
      entry: e.id,
      who: e.role === "user" ? tx("common.you", "你") : "Calico",
      text: excerptText || e.text,
      ...(excerptText ? { excerpt: true } : {}),
      ...(resolvedTopic ? { topic: resolvedTopic } : {}),
      mode,
    } : null;
    replyToSetLatestId = e ? latestPersistedEntryId() : "";
    replyToHadPick = !!(e && e.pick);
    if (e && view === "calico") {
      ScrollController.cancelInitialAnchor();
      ScrollController.releaseBottomStick({ cancelRAF: true });
    }
    const box = $("#re-draft");
    if (!box) return;
    box.hidden = !e;
    box.classList?.toggle?.("is-excerpt", !!(replyTo && replyTo.excerpt));
    const topicEl = $(".re-topic", box);
    if (topicEl) {
      topicEl.textContent = resolvedTopic;
      topicEl.hidden = !resolvedTopic;
    }
    if (e) {
      const whoEl = $(".re-who", box);
      if (whoEl) whoEl.textContent = mode === "supplement" ? tx("calico.replyPrefix", "回复 ·") : quoteWhoLabel(replyTo.who);
      const reTEl = $(".re-t", box);
      if (reTEl) {
        if (replyTo.excerpt) {
          reTEl.textContent = formatExcerptQuotes(excerptText);
          reTEl.title = excerptText;
        } else {
          reTEl.title = "";
          if (e.role === "user" && typeof formatQuoteSnippet === "function") {
            reTEl.innerHTML = formatQuoteSnippet(e.text, e).html;
          } else {
            reTEl.textContent = reLine(e.text);
          }
        }
      }
      if (opts.focus !== false) superInputEl()?.focus?.({ preventScroll: true });
    } else if (sg.pend && !sg.items.find((x) => x.entryId === sg.pend)?.isTail) {
      sg.pend = "";
    }
    syncComposerSuggest({ ui: 1 });
  };
  function syncReplyDraftWho() {
    const box = $("#re-draft");
    if (!replyTo || replyTo.mode === "supplement" || !box || box.hidden) return;
    const whoEl = $(".re-who", box);
    if (whoEl) whoEl.textContent = quoteWhoLabel(replyTo.who);
  }
  function syncReplyDraftTopic(nextSup = sup) {
    if (!replyTo?.entry) return;
    const targetId = replyTo.entry;
    let nextTopic = "";
    const entries = Array.isArray(nextSup?.entries) ? nextSup.entries : [];
    const hitEntry = entries.find((x) => x && x.id === targetId);
    if (hitEntry && hitEntry.topic) {
      nextTopic = cleanTopicText(hitEntry.topic);
    }
    if (!nextTopic) {
      for (const grp of [...(nextSup?.topics || []), ...(nextSup?.threads || [])]) {
        if (!grp) continue;
        if (grp.root_id === targetId || (Array.isArray(grp.entry_ids) && grp.entry_ids.includes(targetId))) {
          nextTopic = cleanTopicText(grp.topic || "");
          break;
        }
      }
    }
    if (nextTopic) replyTo.topic = nextTopic;
    else delete replyTo.topic;
    const box = $("#re-draft");
    if (!box || box.hidden) return;
    const topicEl = $(".re-topic", box);
    if (topicEl) {
      topicEl.textContent = nextTopic;
      topicEl.hidden = !nextTopic;
    }
  }
  function cancelComposerReplyTarget() {
    if (!replyTo) return;
    const prev = replyTo;
    const inp = superInputEl();
    if (prev.mode === "supplement" && inp) {
      setInlineDraft(prev.entry, inp.value);
      inp.value = "";
      grow(inp);
    }
    const sc = view === "calico" ? viewScroller("calico") : null;
    const keepSnap = prev.mode === "supplement" && sc && !isCalicoNearBottom(sc)
      ? (captureEntryAnchor(sc, prev.entry) || captureCalicoPos(sc))
      : null;
    if (keepSnap) keepSnap.atBottom = false;
    setReply(null);
    if (prev.mode === "supplement" && view === "calico") {
      renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
    }
  }
  function reconcileStaleReplyTo(allEntries) {
    if (!replyTo?.entry) return;
    const targetId = replyTo.entry;
    if (sup.dismissed?.[targetId] || dismissedLocal.has(targetId)) {
      setReply(null);
      return;
    }
    if (replyTo.mode !== "supplement") return;
    const baseNum = entryIdNum(replyToSetLatestId);
    for (let i = (allEntries?.length || 0) - 1; i >= 0; i--) {
      const e = allEntries[i];
      if (!e) continue;
      if (e.id === targetId && !replyToHadPick && e.pick && e.pick.state !== "receded") {
        setReply(null);
        return;
      }
      if (e.role === "user" && e.id && e.re?.entry === targetId) {
        const n = entryIdNum(e.id);
        if (n > 0 && n > baseNum) {
          setReply(null);
          return;
        }
      }
    }
  }
  const reLine = (t) => plainLine(t);
  $("#re-draft button").addEventListener("click", () => cancelComposerReplyTarget());
  // The main composer edits in CodeMirror where it can (composerEditor), Calico's message cites shown as pills too.
  superInput = composerEditor($("#super-input"));
  bindCompositionGuard(superInput);
  superInput?.addEventListener("keydown", (ev) => {
    if (ev.defaultPrevented) return;
    if (ev.key === "Escape" && replyTo && !ev.isComposing && ev.keyCode !== 229) {
      if (typeof isSuperCiteSuggestOpen === "function" && isSuperCiteSuggestOpen()) return;
      ev.preventDefault();
      cancelComposerReplyTarget();
    }
  });
  function collapseOpenSilentAcks(exceptBtn = null) {
    const keepSlot = exceptBtn?.closest?.(".silent-ack-slot") || null;
    for (const openAck of document.querySelectorAll?.("button.silent-ack.is-revealed") || []) {
      if (openAck === exceptBtn) continue;
      openAck.classList.remove("is-revealed");
      openAck.setAttribute?.("aria-expanded", "false");
      const slot = openAck.closest?.(".silent-ack-slot");
      if (slot && slot !== keepSlot) {
        slot.classList.remove("is-revealed");
        const askBtn = slot.querySelector?.(".ack-ask-btn");
        if (askBtn) askBtn.setAttribute?.("tabindex", "-1");
      }
    }
  }
  function rerenderMsgStateViews() {
    if (view === "calico") renderSuper({ noEnterAnim: true });
  }
  async function handleResendEntry(entryId) {
    const id = String(entryId || "").trim();
    const key = "resend:" + id;
    if (!id || msgActionInFlight.has(key)) return;
    msgActionInFlight.add(key);
    rerenderMsgStateViews();
    try {
      const res = await api("/api/super/resend", { body: { entry_id: id } });
      if (!sup.msg_states || typeof sup.msg_states !== "object") sup.msg_states = {};
      if (res?.state === "queued" || res?.state === "processing") {
        sup.msg_states[id] = {
          state: res.state,
          reason: res.state === "queued" && sup.paused ? "paused" : "",
          since: new Date().toISOString(),
        };
      } else {
        sup.msg_states[id] = {
          state: "queued",
          reason: sup.paused ? "paused" : "",
          since: new Date().toISOString(),
        };
      }
      syncMsgStateTracking(sup, true);
      if (!res?.already_active) {
        toast(tx("calico.msgState.resentToast", "已重新送入队列"));
      }
    } catch (err) {
      toast(err?.message || tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
    } finally {
      msgActionInFlight.delete(key);
      rerenderMsgStateViews();
    }
  }
  async function handleAskReplyEntry(entryId) {
    const id = String(entryId || "").trim();
    const key = "ask:" + id;
    if (!id || msgActionInFlight.has(key)) return;
    msgActionInFlight.add(key);
    rerenderMsgStateViews();
    try {
      const res = await api("/api/super/ask-reply", { body: { entry_id: id } });
      const asked = (sup.entries || []).find((e) => e?.id === id);
      if (asked) guessSuperRow("entries", asked, { silent_ack: false });
      if (!sup.msg_states || typeof sup.msg_states !== "object") sup.msg_states = {};
      sup.msg_states[id] = {
        state: res?.state === "processing" ? "processing" : "queued",
        reason: sup.paused ? "paused" : "",
        since: new Date().toISOString(),
      };
      syncMsgStateTracking(sup, true);
      if (!res?.already_active) {
        toast(tx("calico.silentAck.askReplyToast", "已提醒 Calico 回复这条消息"));
      }
    } catch (err) {
      toast(err?.message || tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
    } finally {
      msgActionInFlight.delete(key);
      rerenderMsgStateViews();
    }
  }
  async function handleResumeDelivery() {
    if (msgResumeInFlight) return;
    msgResumeInFlight = true;
    rerenderMsgStateViews();
    try {
      const fetched = typeof fetchSettingsCached === "function"
        ? await fetchSettingsCached().catch(() => null)
        : null;
      const cur = (fetched && fetched.settings) || {};
      const res = await api("/api/super/settings", { body: { settings: { ...cur, paused: false } } });
      if (typeof cacheSettingsData === "function") cacheSettingsData(res, true);
      sup.paused = false;
      if (sup.msg_states && typeof sup.msg_states === "object") {
        for (const st of Object.values(sup.msg_states)) {
          if (st && st.state === "queued" && st.reason === "paused") st.reason = "";
        }
      }
      syncMsgStateTracking(sup, true);
      toast(tx("calico.resumedToast", "已恢复投递"));
    } catch (err) {
      toast(err?.message || tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
    } finally {
      msgResumeInFlight = false;
      rerenderMsgStateViews();
    }
  }
  document.addEventListener("click", (ev) => {
    const resendBtn = ev.target?.closest?.("button[data-msg-resend]");
    if (resendBtn) {
      ev.preventDefault();
      ev.stopPropagation();
      collapseOpenSilentAcks();
      const targetId = resendBtn.dataset?.msgResend || resendBtn.getAttribute?.("data-msg-resend") || "";
      if (targetId) handleResendEntry(targetId);
      return;
    }
    const resumeBtn = ev.target?.closest?.("button[data-msg-resume]");
    if (resumeBtn) {
      ev.preventDefault();
      ev.stopPropagation();
      collapseOpenSilentAcks();
      handleResumeDelivery();
      return;
    }
    const askBtn = ev.target?.closest?.("button[data-msg-ask-reply]");
    if (askBtn) {
      ev.preventDefault();
      ev.stopPropagation();
      collapseOpenSilentAcks();
      const targetId = askBtn.dataset?.msgAskReply || askBtn.getAttribute?.("data-msg-ask-reply") || "";
      if (targetId) handleAskReplyEntry(targetId);
      return;
    }
    const ackBtn = ev.target?.closest?.("button.silent-ack");
    if (ackBtn) {
      ev.preventDefault();
      ev.stopPropagation();
      const on = ackBtn.classList.toggle("is-revealed");
      ackBtn.setAttribute?.("aria-expanded", on ? "true" : "false");
      const slot = ackBtn.closest?.(".silent-ack-slot");
      if (slot) {
        slot.classList.remove("is-dismissed-focus");
        slot.classList.toggle("is-dismissed-hover", !on);
        slot.classList.toggle("is-revealed", on);
        const slotAsk = slot.querySelector?.(".ack-ask-btn");
        if (slotAsk) slotAsk.setAttribute?.("tabindex", on ? "0" : "-1");
        if (on) alignMineAckPop(slot);
      }
      collapseOpenSilentAcks(ackBtn);
      return;
    }
    if (ev.target?.closest?.(".mine-ack-pop")) {
      return;
    }
    collapseOpenSilentAcks();
    const citeBtn = ev.target?.closest?.(".cite-act-btn[data-cite]");
    if (citeBtn) {
      ev.preventDefault();
      ev.stopPropagation();
      const targetEntry = findChatEntryById(citeBtn.dataset.cite);
      if (targetEntry && targetEntry.id && typeof insertEntryCiteIntoSuperInput === "function") {
        if (insertEntryCiteIntoSuperInput(targetEntry)) flashQuotedPassage({ entryId: targetEntry.id });
      }
      return;
    }
    const b = ev.target?.closest?.(".re-btn[data-re]");
    if (!b) return;
    const threadBox = $("#super-thread");
    if (threadBox && typeof threadBox.contains === "function" && !threadBox.contains(b) && !b.closest?.("#super-thread")) return;
    ev.preventDefault();
    ev.stopPropagation();
    const e = findChatEntryById(b.dataset.re);
    if (e) {
      if (canOpenInlineComment(e, b)) {
        toggleInlineComment(e.id, b);
        return;
      }
      if (openInlineDecisionId && (openInlineDecisionId === e.id || narrow())) {
        openInlineDecisionId = null;
        lastInlineFocusMeta = null;
        clearCalicoInlineFocusHold();
        syncCalicoInlineFocus({ forceClear: true });
      }
      if (replyTo?.mode === "supplement" && replyTo.entry !== e.id) {
        const inp = superInputEl();
        if (inp) {
          setInlineDraft(replyTo.entry, inp.value);
          inp.value = "";
          grow(inp);
        }
      }
      flashQuotedPassage({ entryId: e.id });
      setReply(e, { mode: "quote" });
    }
  });
  document.addEventListener("pointerdown", (ev) => {
    if (ev.target?.closest?.("button.silent-ack, .ack-ask-btn")) return;
    const openAcks = document.querySelectorAll?.("button.silent-ack.is-revealed") || [];
    if (openAcks.length) collapseOpenSilentAcks();
  });
  document.addEventListener("pointerover", (ev) => {
    const btn = ev.target?.closest?.("button.silent-ack");
    if (!btn) return;
    const slot = btn.closest?.(".silent-ack-slot.is-corner-paw.has-ask-reply, .silent-ack-slot.is-corner-paw.has-reaction, .silent-ack-slot.is-receipt-react.has-reaction");
    if (!slot) return;
    if (!ev.relatedTarget || typeof btn.contains !== "function" || !btn.contains(ev.relatedTarget)) {
      slot.classList?.remove?.("is-dismissed-hover");
    }
    alignMineAckPop(slot);
  });
  document.addEventListener("pointerout", (ev) => {
    const btn = ev.target?.closest?.("button.silent-ack");
    if (!btn) return;
    const slot = btn.closest?.(".silent-ack-slot.is-dismissed-hover");
    if (!slot) return;
    if (ev.relatedTarget && typeof btn.contains === "function" && btn.contains(ev.relatedTarget)) return;
    slot.classList?.remove?.("is-dismissed-hover");
  });
  document.addEventListener("focusin", (ev) => {
    const btn = ev.target?.closest?.("button.silent-ack, .ack-ask-btn");
    if (!btn) return;
    const slot = btn.closest?.(".silent-ack-slot.is-corner-paw.has-ask-reply, .silent-ack-slot.is-corner-paw.has-reaction, .silent-ack-slot.is-receipt-react.has-reaction");
    if (!slot) return;
    slot.classList?.remove?.("is-dismissed-focus");
    alignMineAckPop(slot);
  });
  document.addEventListener("focusout", (ev) => {
    const slot = ev.target?.closest?.(".silent-ack-slot.is-dismissed-focus");
    if (!slot) return;
    if (ev.relatedTarget && typeof slot.contains === "function" && slot.contains(ev.relatedTarget)) return;
    slot.classList?.remove?.("is-dismissed-focus");
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape" || ev.isComposing || ev.keyCode === 229) return;
    const openAcks = document.querySelectorAll?.("button.silent-ack.is-revealed") || [];
    if (openAcks.length) { ev.preventDefault(); collapseOpenSilentAcks(); }
    for (const hovered of document.querySelectorAll?.(".silent-ack-slot.is-corner-paw:hover, .silent-ack-slot.is-receipt-react:hover") || []) {
      hovered.classList?.add?.("is-dismissed-hover");
    }
    const focusedSlot = document.activeElement?.closest?.(".silent-ack-slot.is-corner-paw, .silent-ack-slot.is-receipt-react");
    if (focusedSlot) focusedSlot.classList?.add?.("is-dismissed-focus");
  });

  const newClientMsgID = () => (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function")
    ? crypto.randomUUID()
    : `c-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;

  let lastWebSayAt = 0;
  let superTypingSentActive = false;
  let superTypingLastPingAt = 0;
  let superTypingIdleTimer = 0;
  let superTypingUploadTimer = 0;
  function hasActiveSuperUpload() {
    const f = $("#super-composer");
    if ((f?._files || []).some((x) => x && !x.removed && (x.uploading || (!x.path && !x.err)))) return true;
    for (const list of inlineDecisionFiles.values()) {
      if ((list || []).some((x) => x && !x.removed && (x.uploading || (!x.path && !x.err)))) return true;
    }
    return false;
  }
  function withinWebCoalesceWindow(now = Date.now()) {
    if (lastWebSayAt > 0 && now - lastWebSayAt <= 8500) return true;
    const list = sup.entries;
    if (!list?.length) return false;
    const last = list[list.length - 1];
    if (!last || last.role !== "user" || last.channel || !last.at) return false;
    const ts = Date.parse(last.at);
    return Number.isFinite(ts) && now - ts >= 0 && now - ts <= 8500;
  }
  function postSuperTyping(active, uploading = false) {
    if (isLoginVisible() || !booted || cachePreAuth) return;
    superTypingSentActive = active;
    if (active) superTypingLastPingAt = Date.now();
    api("/api/super/typing", {
      body: uploading ? { active: true, uploading: true } : { active },
      priority: "low",
      keepalive: !active,
      timeout: 3000,
    }).catch(() => {});
  }
  function clearSuperTyping(sendStop = false) {
    if (superTypingIdleTimer) { clearTimeout(superTypingIdleTimer); superTypingIdleTimer = 0; }
    if (superTypingUploadTimer) { clearTimeout(superTypingUploadTimer); superTypingUploadTimer = 0; }
    if (sendStop && superTypingSentActive) postSuperTyping(false);
    else superTypingSentActive = false;
  }
  function pulseSuperTyping(opts = {}) {
    const uploading = !!opts.uploading || hasActiveSuperUpload();
    const hasDraft = !!opts.hasDraft;
    const now = Date.now();
    if (!withinWebCoalesceWindow(now) || (!hasDraft && !uploading)) {
      if (superTypingSentActive) clearSuperTyping(true);
      return;
    }
    if (!superTypingSentActive || now - superTypingLastPingAt >= 1100) {
      postSuperTyping(true, uploading);
    }
    if (superTypingIdleTimer) { clearTimeout(superTypingIdleTimer); superTypingIdleTimer = 0; }
    if (superTypingUploadTimer) { clearTimeout(superTypingUploadTimer); superTypingUploadTimer = 0; }
    if (uploading) {
      superTypingUploadTimer = setTimeout(() => {
        superTypingUploadTimer = 0;
        pulseSuperTyping({ hasDraft: !!superInputEl()?.value?.trim(), uploading: hasActiveSuperUpload() });
      }, 1150);
    } else {
      superTypingIdleTimer = setTimeout(() => {
        superTypingIdleTimer = 0;
        if (!hasActiveSuperUpload()) clearSuperTyping(true);
      }, 1050);
    }
  }

  async function sendSuper(text, re, restoreRe, clientMsgID = newClientMsgID(), opts = {}) {
    const isPick = !!opts.pick, fromToday = todayOpen && !isPick;
    if (fromToday) closeToday(); // what is said there goes to the main chat
    if (!isPick) lastWebSayAt = Date.now();
    clearSuperTyping(false);
    const excerptText = re?.excerpt ? cleanSelectionQuoteText(re.text || "") : "";
    const normRe = re?.entry
      ? {
        entry: String(re.entry),
        who: re.who || "Calico",
        text: excerptText || re.text || "",
        ...(excerptText ? { excerpt: true } : {}),
      }
      : null;
    const effTopic = typeof cleanTopicText === "function"
      ? cleanTopicText(opts.topic || re?.topic || "")
      : String(opts.topic || re?.topic || "").trim();
    const isInPlace = !isPick && !!opts.inPlace && !!normRe?.entry;
    const scrollBottom = (isPick || isInPlace) ? !!opts.scrollBottom : opts.scrollBottom !== false;
    const scBefore = scrollBottom && view === "calico" ? viewScroller("calico") : null;
    const inTopic = !!activeThreadRoot; // where the main chat's unread stay as they are
    const unreadBefore = !inTopic && (scrollBottom || !!skippedUnreadReturn)
      ? computeUnreadInfo(liveChatEntries(), readCursorId)
      : { firstUnreadId: "", lastUnreadId: "", count: 0 };
    const lastUnreadVisibleBefore = !fromToday && scrollBottom && view === "calico" && !anchorWin && unreadBefore.count > 0
      && isLastUnreadBottomVisible(scBefore, unreadBefore);
    const wasOffBottomWithUnread = scrollBottom && view === "calico" && unreadBefore.count > 0 && !lastUnreadVisibleBefore && (
      fromToday || !!anchorWin || (!!scBefore && scBefore.clientHeight > 0 && !isCalicoNearBottom(scBefore))
    );
    const hasActiveSkipped = !!(skippedUnreadReturn && unreadBefore.count > 0);
    const preserveSkippedUnread = scrollBottom && (hasActiveSkipped || wasOffBottomWithUnread);
    const shouldCommitRead = !inTopic && !preserveSkippedUnread && !hasActiveSkipped && (scrollBottom || !!opts.commitRead); // a topic says nothing of the rest of the chat
    const keepRestore = !scrollBottom && opts.restore && !opts.restore.atBottom ? opts.restore : null;
    if (wasOffBottomWithUnread && !skippedUnreadReturn) {
      const fromAnchorWin = !!anchorWin;
      const cap = scBefore ? captureCalicoAnchor(scBefore) : null;
      const firstN = entryIdNum(unreadBefore.firstUnreadId);
      const curReadN = entryIdNum(readCursorId);
      const capN = entryIdNum(cap?.anchorId);
      const capInUnread = !!(cap?.anchorId && (
        (firstN > 0 && capN >= firstN)
        || (fromAnchorWin && curReadN > 0 && capN > curReadN)
      ));
      const anchorId = capInUnread ? cap.anchorId : unreadBefore.firstUnreadId;
      const anchorOffset = capInUnread && typeof cap.anchorOffset === "number" && Number.isFinite(cap.anchorOffset)
        ? cap.anchorOffset
        : UNREAD_TOP_PAD;
      const unreadFirstId = (capInUnread && firstN > 0 && capN < firstN)
        ? cap.anchorId
        : unreadBefore.firstUnreadId;
      if (anchorId) {
        skippedUnreadReturn = {
          anchorId,
          anchorOffset,
          unreadFirstId: unreadFirstId || anchorId,
          fromAnchorWin,
          returning: false,
        };
      }
    }
    const t = targetNow(), ov = targetOverrideFlags(), p = ov.any ? (target || {}) : {};
    const { model, effort } = modelNow(t);
    let mine = null;
    if (!isPick) {
      mine = {
        id: "",
        _localId: "_p" + (++pendingSaySeq),
        client_msg_id: clientMsgID,
        _afterNum: entryIdNum(latestPersistedEntryId()),
        role: "user",
        text,
        at: new Date().toISOString(),
        pending: true,
        ...(isInPlace ? { in_place: true } : {}),
        ...(effTopic ? { topic: effTopic } : {}),
        re: normRe,
      };
      pendingSays.push(mine);
      if (isInPlace) markInPlaceJustSent(mine._localId);
    }
    noteUserActive();
    const localTopic = effTopic || (normRe?.entry ? cleanTopicText(findChatEntryById(normRe.entry)?.topic || "") : "");
    const prevRecentRoot = typeof getLastUnpinnedTopicRoot === "function" ? getLastUnpinnedTopicRoot() : "";
    const prevRecentMeta = typeof getLastUnpinnedTopicMeta === "function" ? getLastUnpinnedTopicMeta() : null;
    let recentUpdatedBySend = false;
    if ((activeThreadRoot || localTopic) && typeof rememberRecentUnpinnedTopic === "function") {
      recentUpdatedBySend = !!rememberRecentUnpinnedTopic({
        rootId: activeThreadRoot || "",
        topic: localTopic,
        reEntry: normRe?.entry || "",
      });
    }
    const localSendTok = beginSuperLocalSend({
      isPick,
      topic: localTopic,
      rootId: activeThreadRoot || "",
      reEntry: normRe?.entry || "",
    });
    if (scrollBottom) {
      clearCalicoDeferredNew();
      if (anchorWin) exitAnchorWindowToTail();
      else if (inTopic) showTopicTail();
      if (isKbFlipActive()) clearKbFlip({ flushVH: true });
      pendingUnreadAnchorOnVisible = false;
      pendingResumeAnchor = false;
      clearScrollReadTimer();
      if (skippedUnreadReturn?.returning) {
        skippedUnreadReturn.returning = false;
      }
      if (preserveSkippedUnread && pendingReadDeferCursor) cancelPendingChatRead();
      ScrollController.cancelUnreadAnchor({ clearAllRestore: true });
      unreadAnchorApplied = true;
      clearUpdateReloadPassiveReadPause();
      if (inTopic) {
        // skippedUnreadReturn and the divider wait for the main chat.
      } else if (!preserveSkippedUnread) {
        sessionUnreadMarkerId = "";
        preservedUpdateUnreadMarkerId = "";
        skippedUnreadReturn = null;
      } else if (!sessionUnreadMarkerId && shouldDockUnread(unreadBefore)) {
        sessionUnreadMarkerId = unreadBefore.firstUnreadId;
      }
    } else if (keepRestore) {
      ScrollController.releaseBottomStick();
    }
    if (shouldCommitRead) {
      const latestBeforeSend = latestPersistedEntryId();
      if (latestBeforeSend) commitChatRead(latestBeforeSend, { immediate: false, timelineOnly: true });
    }
    const deferMobileSide = narrow() && view === "calico" && !!document.body?.classList?.contains("show-main");
    syncAnimPowerState();
    renderSuper({ scrollBottom, ...(keepRestore ? { restore: keepRestore } : {}) });
    if (scrollBottom && skippedUnreadReturn && view === "calico" && !inTopic) {
      const scAfter = viewScroller("calico");
      const boxAfter = $("#super-thread");
      const firstEl = (scAfter && boxAfter) ? findUnreadRowEl(boxAfter, skippedUnreadReturn.unreadFirstId) : null;
      if (firstEl && typeof scAfter.getBoundingClientRect === "function" && typeof firstEl.getBoundingClientRect === "function") {
        const sr = scAfter.getBoundingClientRect();
        const er = firstEl.getBoundingClientRect();
        const maxTop = Math.max(0, scAfter.scrollHeight - scAfter.clientHeight);
        const effST = Math.min(scAfter.scrollTop, maxTop);
        const visTop = scAfter.scrollTop + (er.top - sr.top) - effST;
        if (sr.bottom > sr.top && er.bottom > er.top && visTop >= 0) {
          skippedUnreadReturn = null;
          updateSuperJump();
          maybeScheduleReadAtBottom({ fromUserAction: true });
        }
      }
    }
    if (deferMobileSide) scheduleLiveUpdates(LIVE_SIDE);
    else renderSide();
    let r;
    try {
      const needEffort = ("effort" in p || "kind" in p) && !!effort;
      const info = needEffort ? await modelsFor(t.kind, t.machine) : null;
      const sendEffort = needEffort ? (effortsFor(info, t.kind, model).includes(effort) ? effort : "") : "";
      const payload = {
        text,
        re: normRe?.entry || "",
        ...(opts.replyTo ? { reply_to: String(opts.replyTo) } : {}),
        ...(normRe?.excerpt && normRe.text ? { quote_text: normRe.text } : {}),
        ...(effTopic ? { topic: effTopic } : {}),
        client_msg_id: clientMsgID,
        machine: "machine" in p ? (t.machine || "local") : "",
        kind: "kind" in p ? t.kind : "",
        model: "model" in p || "kind" in p ? model : "",
        effort: "effort" in p || "kind" in p ? sendEffort : "",
      };
      if (isPick) payload.pick = true;
      if (isInPlace) payload.in_place = true;
      r = await api("/api/super/say", { body: payload, local: isPick });
      if (!isPick && hasActiveSuperUpload()) pulseSuperTyping({ uploading: true });
    } catch (err) {
      if (recentUpdatedBySend && typeof restoreLastUnpinnedTopicRoot === "function") restoreLastUnpinnedTopicRoot(prevRecentRoot, prevRecentMeta);
      cancelSuperLocalSend(localSendTok);
      if (mine) {
        clearPendingSayTimer(mine._localId);
        if (isInPlace) clearInPlaceJustSent(mine._localId);
        const idx = pendingSays.indexOf(mine);
        if (idx >= 0) pendingSays.splice(idx, 1);
      }
      if (restoreRe && normRe && !replyTo) {
        setReply(findChatEntryById(normRe.entry), {
          focus: false,
          mode: re?.mode,
          ...(normRe.excerpt ? { excerptText: normRe.text } : {}),
          ...(effTopic ? { topic: effTopic } : {}),
        });
      }
      opts.onRollback?.();
      const errSc = !scrollBottom && view === "calico" ? viewScroller("calico") : null;
      const errRestore = errSc && !isCalicoNearBottom(errSc)
        ? (captureEntryAnchor(errSc, normRe?.entry || "") || captureCalicoPos(errSc))
        : null;
      if (errRestore) errRestore.atBottom = false;
      syncAnimPowerState();
      renderSide();
      renderSuper(errRestore ? { restore: errRestore } : undefined);
      throw err;
    }
    if (r?.switched && !r?.requeued) cancelSuperLocalSend(localSendTok);
    else ackSuperLocalSend(localSendTok, r?.entry || "");
    if (r?.entry && (activeThreadRoot || localTopic) && typeof rememberRecentUnpinnedTopic === "function") {
      rememberRecentUnpinnedTopic({ rootId: activeThreadRoot || "", topic: localTopic, reEntry: normRe?.entry || r.entry });
    }
    if (mine) {
      mine.id = r?.entry || mine.id || "";
      if (mine.id) rememberPromotedPending(mine.id, mine._localId);
      const idx = pendingSays.indexOf(mine);
      const inSup = !mine.id || sup.entries.some((e) => e.id === mine.id);
      if (idx >= 0 && inSup) {
        mine.pending = false;
        clearPendingSayTimer(mine._localId);
        if (mine.id && shouldCommitRead) commitChatRead(mine.id, { immediate: true, timelineOnly: true });
        pendingSays.splice(idx, 1);
        renderSuper();
        if (narrow() && view === "calico" && !!document.body?.classList?.contains("show-main")) {
          scheduleLiveUpdates(LIVE_SIDE);
        } else {
          renderSide();
        }
      } else if (isInPlace) {
        // Keep mine.pending active across the brief HTTP->SSE handoff so the
        // breathing green paw transitions seamlessly into is-processing / is-queued
        // without an intermediate blink; clear automatically if SSE lags.
        if (mine.id && shouldCommitRead) commitChatRead(mine.id, { immediate: true, timelineOnly: true });
        clearPendingSayTimer(mine._localId);
        const lk = mine._localId;
        if (lk) {
          pendingSayTimers.set(lk, setTimeout(() => {
            pendingSayTimers.delete(lk);
            if (mine.pending && pendingSays.includes(mine)) {
              mine.pending = false;
              renderSuper({ force: true });
            }
          }, 1500));
        }
        renderSuper();
      } else {
        mine.pending = false;
        if (mine.id && shouldCommitRead) commitChatRead(mine.id, { immediate: true, timelineOnly: true });
      }
    } else if (r?.entry && shouldCommitRead) {
      commitChatRead(r.entry, { immediate: true, timelineOnly: true });
    }
    if (!sup.router?.alive && (view !== "calico" || anchorWin)) {
      toast(tx("calico.waking", "正在唤醒 Calico…"));
    }
  }

  function resolveVisibleScrollerBounds(sc) {
    const sr = sc.getBoundingClientRect();
    let visTop = sr.top, visBottom = sr.bottom;
    const vv = typeof window !== "undefined" ? window.visualViewport : null;
    if (vv && typeof vv.height === "number" && vv.height > 0 && !(typeof vv.scale === "number" && vv.scale > 1.02)) {
      const vvTop = Math.max(0, Number(vv.offsetTop) || 0);
      const vvBottom = vvTop + vv.height;
      if (vvTop > visTop) visTop = vvTop;
      if (vvBottom < visBottom) {
        const foot = $("#super-composer");
        const footH = (foot && !foot.hidden && typeof foot.getBoundingClientRect === "function")
          ? Math.max(0, foot.getBoundingClientRect().height || 0) : 0;
        visBottom = Math.max(visTop + 40, vvBottom - footH);
      }
    }
    return { sr, visTop, visBottom };
  }
  function ensureReplyTargetVisible(sc, entryId, opts = {}) {
    if (!sc || !entryId || sc.clientHeight <= 0) return;
    const escId = typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(entryId) : entryId;
    const msg = $("#super-thread")?.querySelector?.(`.msg[data-id="${escId}"]`);
    if (!msg || typeof msg.getBoundingClientRect !== "function" || typeof sc.getBoundingClientRect !== "function") return;
    const { sr, visTop, visBottom } = resolveVisibleScrollerBounds(sc);
    if (sr.height <= 0 || visBottom <= visTop) return;
    const cr = msg.getBoundingClientRect();
    const bottomPad = narrow() ? 16 : 18;
    let delta = 0;
    if (cr.bottom > visBottom - bottomPad) {
      const dec = msg.querySelector?.(":scope > .decision-wrap");
      const anchorRect = (cr.height > visBottom - visTop - bottomPad - 12 && dec && typeof dec.getBoundingClientRect === "function")
        ? dec.getBoundingClientRect()
        : cr;
      delta = anchorRect.bottom - (visBottom - bottomPad);
    } else if (cr.top < visTop) {
      delta = cr.top - (visTop + 12);
    }
    if (Math.abs(delta) < 2) return;
    const maxTop = Math.max(0, sc.scrollHeight - sc.clientHeight);
    const want = Math.max(0, Math.min(maxTop, sc.scrollTop + delta));
    if (Math.abs(want - sc.scrollTop) < 2) return;
    ScrollController.cancelSuperRAF();
    ScrollController.releaseBottomStick();
    if (opts.instant) {
      ScrollController.writeTop(sc, want, { markMs: 240 });
      updateSuperJump();
    } else {
      smartScrollCalico(sc, want, { markMs: 280 });
    }
  }
  function ensureInlineCardVisible(sc, entryId, opts = {}) {
    if (!sc || !entryId || sc.clientHeight <= 0) return;
    const escId = CSS.escape(entryId);
    const scope = inlineScope();
    const boxes = [...(scope?.querySelectorAll?.(`[data-inline-box="${escId}"]`) || [])];
    const card = boxes.find((b) => b && !b.hidden) || scope?.querySelector?.(`[data-inline-box="${escId}"]`);
    if (!card || card.hidden || typeof card.getBoundingClientRect !== "function" || typeof sc.getBoundingClientRect !== "function") return;
    const { sr, visTop, visBottom } = resolveVisibleScrollerBounds(sc);
    const cr = card.getBoundingClientRect();
    if (sr.height <= 0 || visBottom <= visTop) return;
    let bottomPad = narrow() ? 24 : 18;
    const jump = $("#super-jump");
    const jumpHiddenByInline = $("#v-calico")?.classList?.contains?.("is-inline-focus") && !jump?.classList?.contains?.("has-lock-new");
    if (jump && !jump.hidden && !jumpHiddenByInline && typeof jump.getBoundingClientRect === "function") {
      const jr = jump.getBoundingClientRect();
      if (jr.height > 0 && jr.top >= visTop && jr.top < visBottom) {
        bottomPad = Math.max(bottomPad, Math.min(Math.ceil(visBottom - jr.top) + 12, Math.max(24, Math.floor((visBottom - visTop) * 0.4))));
      }
    }
    const delta = cr.bottom > visBottom - bottomPad ? cr.bottom - (visBottom - bottomPad) : cr.top < visTop + 14 ? cr.top - (visTop + 14) : 0;
    if (Math.abs(delta) < 2) return;
    const maxTop = Math.max(0, sc.scrollHeight - sc.clientHeight);
    const want = Math.max(0, Math.min(maxTop, sc.scrollTop + delta));
    if (Math.abs(want - sc.scrollTop) < 2) return;
    ScrollController.cancelSuperRAF();
    ScrollController.releaseBottomStick();
    if (opts.instant) { ScrollController.writeTop(sc, want, { markMs: 240 }); updateSuperJump(); }
    else smartScrollCalico(sc, want, { markMs: 280 });
  }
  function closeInlineDecision(id, opts = {}) {
    if (!id || openInlineDecisionId !== id) return;
    const sc = view === "calico" ? viewScroller("calico") : null;
    const isComment = !!$("#super-thread")?.querySelector?.(`form.reply-inline.is-comment[data-inline-box="${CSS.escape(id)}"]`);
    const wasNearBottom = !!(sc && !anchorWin && isCalicoNearBottom(sc));
    const keepSnap = sc && !wasNearBottom && (isComment || !isCalicoNearBottom(sc))
      ? (captureEntryAnchor(sc, id) || captureCalicoPos(sc))
      : null;
    if (keepSnap) keepSnap.atBottom = false;
    if (!getInlineDraft(id).trim() && !getInlineFiles(id).length) clearInlineCommentQuote(id);
    clearCalicoInlineFocusHold();
    openInlineDecisionId = null;
    lastInlineFocusMeta = null;
    if (isInlineInputEl(document.activeElement)) document.activeElement.blur?.();
    renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
    syncCalicoInlineFocus({ forceClear: true });
    if (wasNearBottom && sc && !anchorWin && isCalicoNearBottom(sc)) {
      ScrollController.armBottomStick({ clearRestore: true });
    }
    updateSuperJump();
    if (opts.restoreFocus) {
      const scope = $("#super-thread");
      (scope?.querySelector?.(`[data-toggle-inline="${CSS.escape(id)}"]`)
        || scope?.querySelector?.(`.re-btn[data-re="${CSS.escape(id)}"]`))?.focus?.({ preventScroll: true });
    }
  }
  // The latest bottom-most visible row sits right above the main composer: an
  // extra in-place input there would stack two inputs, so it keeps the
  // composer quote flow instead.
  const shownFeedEntries = () => (activeThreadRoot ? resolveFilteredSuperEntries(allKnownEntries(), null, { full: true }).entries : chatEntries());
  function isBottomMostFeedEntry(id) {
    if (!id || (activeThreadRoot && activeThreadTopic()?.has_newer)) return false;
    const list = activeThreadRoot ? shownFeedEntries() : liveChatEntries();
    for (let i = list.length - 1; i >= 0; i--) {
      const x = list[i];
      if (!x) continue;
      if (x.role === "event" && x.tone === "spawn") continue;
      if (isHiddenSuperEntry(x)) continue;
      return x.id === id;
    }
    return false;
  }
  function canOpenInlineComment(e, btn) {
    if (narrow()) return false;
    if (!e?.id || e.role !== "calico") return false;
    if (!btn?.closest?.("#super-thread")) return false;
    if (btn.closest?.(".msg.assistant")?.querySelector?.(":scope > .decision-wrap")) return false;
    if (openInlineDecisionId === e.id) return true;
    // A stale row whose entry already slid out of the rendered window cannot
    // host an input after the next render: keep the composer quote flow.
    if (!shownFeedEntries().some((x) => x?.id === e.id)) return false;
    return !isBottomMostFeedEntry(e.id);
  }
  function canOpenInlineQuoteComment(e) {
    if (narrow()) return false;
    if (!e?.id || (e.role !== "calico" && e.role !== "user")) return false;
    if (!shownFeedEntries().some((x) => x?.id === e.id)) return false;
    return !isBottomMostFeedEntry(e.id);
  }
  function openInlineQuoteComment(entry, excerpt, opts = {}) {
    const id = entry?.id || "";
    const cleanQuote = typeof cleanSelectionQuoteText === "function" ? cleanSelectionQuoteText(excerpt) : String(excerpt || "").trim();
    if (!id || !cleanQuote || !canOpenInlineQuoteComment(entry)) return false;
    const sc = view === "calico" ? viewScroller("calico") : null;
    if (replyTo?.mode === "supplement") {
      const inp = superInputEl();
      if (inp) {
        setInlineDraft(replyTo.entry, inp.value);
        inp.value = "";
        grow(inp);
      }
      setReply(null);
    }
    const keepSnap = sc ? (captureEntryAnchor(sc, id, { pinScreen: true }) || captureCalicoPos(sc)) : null;
    if (keepSnap) keepSnap.atBottom = false;
    ScrollController.cancelInitialAnchor();
    ScrollController.releaseBottomStick({ cancelRAF: true });
    setInlineCommentQuote(id, cleanQuote);
    openInlineDecisionId = id;
    lastInlineFocusMeta = null;
    renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
    focusInlineDecisionInput(id);
    const post = () => {
      if (openInlineDecisionId !== id) return;
      if (!isInlineInputEl(document.activeElement) && isVoidInlineFocus(document.activeElement, sc)) focusInlineDecisionInput(id);
      if (sc) ensureInlineCardVisible(sc, id);
    };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(post);
    else post();
    return true;
  }
  function toggleInlineComment(id, btn = null) {
    if (!id) return;
    if (narrow()) {
      const target = findChatEntryById(id);
      if (!target) return;
      if (openInlineDecisionId) {
        openInlineDecisionId = null;
        lastInlineFocusMeta = null;
        clearCalicoInlineFocusHold();
        syncCalicoInlineFocus({ forceClear: true });
      }
      if (replyTo?.mode === "supplement" && replyTo.entry !== target.id) {
        const inp = superInputEl();
        if (inp) {
          setInlineDraft(replyTo.entry, inp.value);
          inp.value = "";
          grow(inp);
        }
      }
      setReply(target, { mode: "quote" });
      return;
    }
    const sc = view === "calico" ? viewScroller("calico") : null;
    if (replyTo?.mode === "supplement") {
      const inp = superInputEl();
      if (inp) {
        setInlineDraft(replyTo.entry, inp.value);
        inp.value = "";
        grow(inp);
      }
      setReply(null);
    }
    const opening = openInlineDecisionId !== id;
    const wasNearBottom = !opening && !!(sc && !anchorWin && isCalicoNearBottom(sc));
    // Lock the reading position on the card itself: opening or closing the
    // input never chases the bottom and never moves the comment button.
    const keepSnap = sc && (opening || !wasNearBottom) ? (captureEntryAnchor(sc, id, { pinScreen: true }) || captureCalicoPos(sc)) : null;
    if (keepSnap) keepSnap.atBottom = false;
    if (opening) {
      ScrollController.cancelInitialAnchor();
      ScrollController.releaseBottomStick({ cancelRAF: true });
    }
    if (!opening && !getInlineDraft(id).trim() && !getInlineFiles(id).length) clearInlineCommentQuote(id);
    if (!opening) clearCalicoInlineFocusHold();
    openInlineDecisionId = opening ? id : null;
    lastInlineFocusMeta = null;
    if (!opening && isInlineInputEl(document.activeElement)) document.activeElement.blur?.();
    renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
    if (!opening) {
      syncCalicoInlineFocus({ forceClear: true });
      if (wasNearBottom && sc && !anchorWin && isCalicoNearBottom(sc)) {
        ScrollController.armBottomStick({ clearRestore: true });
      }
      updateSuperJump();
      btn?.focus?.({ preventScroll: true });
      return;
    }
    const focusedInp = focusInlineDecisionInput(id);
    if (focusedInp && focusedInp.value) {
      syncInlineInputState(focusedInp, { saveDraft: false, skipTyping: true });
    }
    const post = () => {
      if (openInlineDecisionId !== id) return;
      if (!isInlineInputEl(document.activeElement) && isVoidInlineFocus(document.activeElement, sc)) {
        const focusedInp = focusInlineDecisionInput(id);
    if (focusedInp && focusedInp.value) {
      syncInlineInputState(focusedInp, { saveDraft: false, skipTyping: true });
    }
      }
      if (sc) ensureInlineCardVisible(sc, id);
    };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(post);
    else post();
  }
  function commentDropForm(ev) {
    const row = ev?.target?.closest?.("#super-thread .say, #super-thread .mine");
    const form = row?.querySelector?.("form.reply-inline.is-comment[data-inline-box]");
    return form && form.closest?.(".say, .mine") === row ? form : null;
  }
  document.addEventListener("dragover", (ev) => {
    if (![...(ev.dataTransfer?.types || [])].includes("Files")) return;
    const form = commentDropForm(ev);
    if (!form) return;
    ev.preventDefault();
    form.classList?.add?.("is-drop");
  });
  document.addEventListener("dragleave", (ev) => {
    const form = commentDropForm(ev);
    if (!form) return;
    const row = form.closest?.(".say, .mine");
    if (!ev.relatedTarget || !row?.contains?.(ev.relatedTarget)) form.classList?.remove?.("is-drop");
  });
  document.addEventListener("drop", (ev) => {
    const form = commentDropForm(ev);
    if (!form) return;
    form.classList?.remove?.("is-drop");
    const dt = ev.dataTransfer;
    const rawFiles = collectTransferFiles(dt);
    const htmlImgs = extractHtmlDataImages(dt?.getData?.("text/html") || "");
    if (!rawFiles.length && !htmlImgs.length) return;
    ev.preventDefault();
    const id = form.dataset?.inlineBox || "";
    if (id) addInlineFileEntries(id, buildTransferEntries(rawFiles, htmlImgs, "drop"), "drop");
  });

  const busyReplyOpts = new Set();
  async function submitInlineDecision(id, rawText, opts = {}) {
    const rawTrim = String(rawText || "").trim();
    const curFiles = getInlineFiles(id);
    if (!id || (!rawTrim && !curFiles.length) || busyReplyOpts.has(id)) return;
    if (curFiles.some((f) => f.err)) {
      toast(fileErrHint(curFiles), "attn");
      return;
    }
    if (!rawTrim && curFiles.some((f) => f.uploading || (!f.path && !f.err))) {
      toast(tx("up.waitUploading", "附件还在上传中，请稍候完成再发送"), "attn");
      return;
    }
    busyReplyOpts.add(id);
    const isComment = !!$("#super-thread")?.querySelector?.(`form.reply-inline.is-comment[data-inline-box="${CSS.escape(id)}"]`);
    const takenFiles = curFiles.slice();
    inlineDecisionFiles.delete(id);
    let text = rawTrim;
    if (takenFiles.length) {
      try {
        text = takenFiles.every((f) => f.path && !f.uploading && !f.err)
          ? formatWithFiles(takenFiles, rawTrim)
          : await withFiles(takenFiles, rawTrim);
        seedUploadedThumbs(takenFiles);
      } catch (err) {
        inlineDecisionFiles.set(id, takenFiles);
        syncInlineFilesDom(id);
        busyReplyOpts.delete(id);
        toast(err.message, "attn");
        return;
      }
    }
    const prevDraft = getInlineDraft(id);
    const prevQuote = getInlineCommentQuote(id);
    clearInlineDraft(id);
    clearInlineCommentQuote(id);
    clearCalicoInlineFocusHold();
    if (openInlineDecisionId === id) openInlineDecisionId = null;
    if (lastInlineFocusMeta?.id === id) lastInlineFocusMeta = null;
    syncCalicoInlineFocus({ forceClear: true });
    if (replyTo?.mode === "supplement" && (replyTo.entry === id || isSuperComposerEmpty())) setReply(null);
    const e = findChatEntryById(id);
    const sc = viewScroller("calico");
    const nearBot = !anchorWin && isCalicoNearBottom(sc);
    // An in-place comment always stays on its card (never dragged to the
    // bottom); the bottom .super-jump pill announces Calico's reply.
    const isInPlace = isComment || !nearBot;
    const shouldCommitRead = nearBot;
    const keepSnap = (isComment || !nearBot) ? ScrollController.captureInPlaceSnap(sc, id) : null;
    if (!isComment) {
      pickedReplyOpts.set(id, { state: "custom", text, at: new Date().toISOString(), sending: true, inPlace: isInPlace });
      markDecisionJustSettled(id);
    }
    markTopicReadByEntryId(id, allKnownEntries(), { skipRender: true, skipWatermarkAdvance: !shouldCommitRead });
    // Wire value, not the nickname: the hub matches re.who === "Calico".
    const reWho = e?.role === "user" ? tx("common.you", "你") : "Calico";
    const reObj = prevQuote
      ? { entry: e ? e.id : id, who: reWho, text: prevQuote, excerpt: true }
      : (e ? { entry: e.id, who: reWho, text: e.text } : { entry: id, who: reWho, text: "" });
    try {
      await sendSuper(
        text,
        reObj,
        false,
        undefined,
        {
          inPlace: isInPlace,
          scrollBottom: !isComment && nearBot,
          commitRead: shouldCommitRead,
          restore: keepSnap,
          onRollback: () => {
            pickedReplyOpts.delete(id);
            justSettledDecisions.delete(id);
            receiptAnimSeen.delete(id);
            setInlineDraft(id, prevDraft || rawTrim);
            if (prevQuote) setInlineCommentQuote(id, prevQuote);
            if (takenFiles.length) inlineDecisionFiles.set(id, takenFiles);
          },
        },
      );
      takenFiles.forEach((f) => { if (f.thumb) { try { URL.revokeObjectURL(f.thumb); } catch {} f.thumb = ""; } f.blob = null; });
      const picked = pickedReplyOpts.get(id);
      if (picked) {
        picked.sending = false;
      }
    } catch (err) {
      pickedReplyOpts.delete(id);
      receiptAnimSeen.delete(id);
      justSettledDecisions.delete(id);
      setInlineDraft(id, prevDraft || rawTrim);
      if (prevQuote) setInlineCommentQuote(id, prevQuote);
      if (takenFiles.length) {
        inlineDecisionFiles.set(id, takenFiles);
        syncInlineFilesDom(id);
      }
      toast(err.message, "attn");
    } finally {
      busyReplyOpts.delete(id);
    }
  }
  async function handleQuickOptionClick(ev, opts = {}) {
    const gotoNew = ev.target.closest("[data-superseded-goto]");
    if (gotoNew) {
      ev.preventDefault();
      const targetId = gotoNew.dataset.supersededGoto;
      if (targetId) await jumpToEntry(targetId);
      return true;
    }
    const openFileBtn = ev.target.closest("[data-open-file]");
    const ipMore = ev.target.closest("button.ip-more[data-ip-more]");
    if (ipMore) {
      ev.preventDefault();
      toggleInPlaceFold(ipMore);
      return true;
    }
    if (openFileBtn) {
      ev.preventDefault();
      openFile(openFileBtn.dataset.openFile);
      return true;
    }
    const dis = ev.target.closest("[data-dismiss]");
    if (dis) { ev.preventDefault(); dismissPending(dis.dataset.dismiss); return true; }
    const ack = ev.target.closest(".reply-ack[data-ack], .reply-ack-inline[data-ack]");
    if (ack) { ev.preventDefault(); dismissPending(ack.dataset.ack); return true; }
    const tog = ev.target.closest("[data-toggle-inline]");
    if (tog) {
      ev.preventDefault();
      const id = tog.dataset.toggleInline;
      const sc = view === "calico" ? viewScroller("calico") : null;
      const openingInline = openInlineDecisionId !== id;
      const keepSnap = sc && (openingInline || !isCalicoNearBottom(sc))
        ? (captureEntryAnchor(sc, id, { pinScreen: true }) || captureCalicoPos(sc))
        : null;
      if (keepSnap) keepSnap.atBottom = false;
      if (openingInline) {
        ScrollController.cancelInitialAnchor();
        ScrollController.releaseBottomStick({ cancelRAF: true });
      }

      if (narrow()) {
        const inp = superInputEl();
        if (replyTo?.entry === id && replyTo?.mode === "supplement") {
          if (inp) {
            setInlineDraft(id, inp.value);
            inp.value = "";
            grow(inp);
          }
          setReply(null);
          renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
          return true;
        }
        if (replyTo?.mode === "supplement" && replyTo.entry && inp) {
          setInlineDraft(replyTo.entry, inp.value);
        }
        const hadSupplement = replyTo?.mode === "supplement";
        openInlineDecisionId = null;
        lastInlineFocusMeta = null;
        const target = findChatEntryById(id);
        if (target) {
          setReply(target, { mode: "supplement", focus: false });
          if (inp && (hadSupplement || !inp.value.trim())) {
            inp.value = getInlineDraft(id);
            grow(inp);
          }
          renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
          if (inp) {
            inp.focus({ preventScroll: true });
            const end = inp.value.length;
            inp.setSelectionRange?.(end, end);
          }
        }
        return true;
      }

      if (replyTo?.mode === "supplement") {
        const inp = superInputEl();
        if (inp) {
          setInlineDraft(replyTo.entry, inp.value);
          inp.value = "";
          grow(inp);
        }
        setReply(null);
      }
      clearInlineCommentQuote(id);
      openInlineDecisionId = openInlineDecisionId === id ? null : id;
      if (!openInlineDecisionId) lastInlineFocusMeta = null;
      renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
      if (openInlineDecisionId) {
        const targetId = openInlineDecisionId, targetSc = inlineScroller();
        focusInlineDecisionInput(targetId);
        const post = () => {
          if (openInlineDecisionId !== targetId) return;
          if (!isInlineInputEl(document.activeElement) && isVoidInlineFocus(document.activeElement, targetSc)) focusInlineDecisionInput(targetId);
          if (targetSc) ensureInlineCardVisible(targetSc, targetId);
        };
        if (typeof requestAnimationFrame === "function") requestAnimationFrame(post);
        else post();
      }
      return true;
    }
    const clearQuoteBtn = ev.target.closest("[data-inline-quote-clear]");
    if (clearQuoteBtn) {
      ev.preventDefault();
      const entryId = clearQuoteBtn.dataset.inlineQuoteClear || clearQuoteBtn.closest?.("[data-inline-box]")?.dataset?.inlineBox || "";
      if (entryId) {
        clearInlineCommentQuote(entryId);
        const hasBody = !!(getInlineDraft(entryId).trim() || getInlineFiles(entryId).length);
        if (!hasBody) {
          closeInlineDecision(entryId, { restoreFocus: false });
        } else {
          const sc = view === "calico" ? viewScroller("calico") : null;
          const keepSnap = sc ? (captureEntryAnchor(sc, entryId) || captureCalicoPos(sc)) : null;
          if (keepSnap) keepSnap.atBottom = false;
          renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
          focusInlineDecisionInput(entryId);
        }
      }
      return true;
    }
    const draftImg = ev.target.closest("[data-draft-img]");
    if (draftImg) {
      ev.preventDefault();
      openDraftImages(getInlineFiles(draftImg.closest("[data-inline-box]")?.dataset?.inlineBox || ""), draftImg);
      return true;
    }
    const rmFileBtn = ev.target.closest("[data-inline-file-rm]");
    if (rmFileBtn) {
      ev.preventDefault();
      const entryId = rmFileBtn.dataset.inlineFileEntry || rmFileBtn.closest?.("[data-inline-box]")?.dataset?.inlineBox || "";
      const idx = +rmFileBtn.dataset.inlineFileRm;
      const list = getInlineFiles(entryId);
      if (entryId && idx >= 0 && idx < list.length) {
        const [f] = list.splice(idx, 1);
        if (f) {
          f.removed = true;
          try { f.abort?.abort(); } catch {}
          if (f.thumb) { try { URL.revokeObjectURL(f.thumb); } catch {} f.thumb = ""; }
          f.blob = null;
        }
        if (!list.length) inlineDecisionFiles.delete(entryId);
        syncInlineFilesDom(entryId);
        if (isCalicoInlineFocusHeld() && !isMainInlineFocused()) focusInlineDecisionInput(entryId);
        clearCalicoInlineFocusHold();
        syncCalicoInlineFocus();
      }
      return true;
    }
    const attachBtn = ev.target.closest("[data-inline-attach]");
    if (attachBtn) {
      ev.preventDefault();
      const entryId = attachBtn.dataset.inlineAttach;
      if (entryId) openInlineFilePicker(entryId);
      return true;
    }
    const sendBtn = ev.target.closest("[data-inline-send]");
    if (sendBtn) {
      ev.preventDefault();
      const id = sendBtn.dataset.inlineSend;
      const box = sendBtn.closest("[data-inline-box]");
      const inp = box?.querySelector?.("[data-inline-input]");
      if (inp?.value?.trim() || getInlineFiles(id).length) await submitInlineDecision(id, inp?.value || "");
      else { clearCalicoInlineFocusHold(); syncCalicoInlineFocus(); }
      return true;
    }
    // An option as the card offers it, or as the receipt of a card answered in words still does.
    const open = ev.target.closest(".reply-opt[data-opt]"), b = open || ev.target.closest(".rr-orig-opt[data-opt]");
    if (!b) return false;
    const grp = b.closest(open ? ".reply-opts[data-entry]" : ".reply-receipt[data-entry]");
    const id = grp?.dataset.entry;
    if (!grp || !id || grp.dataset.busy || busyReplyOpts.has(id)) return true;
    busyReplyOpts.add(id);
    grp.dataset.busy = "1";
    grp.querySelectorAll("button").forEach((x) => { x.disabled = true; });
    const text = b.dataset.opt;
    if (!opts.fromQueue) {
      clearInlineDraft(id);
      if (openInlineDecisionId === id) openInlineDecisionId = null;
      if (lastInlineFocusMeta?.id === id) lastInlineFocusMeta = null;
      if (replyTo?.mode === "supplement" && (replyTo.entry === id || isSuperComposerEmpty())) setReply(null);
    }
    const canPlayOptSettle = !opts.fromQueue && open && !prefersReducedMotion() && !document.hidden
      && typeof grp.getAnimations === "function" && !!grp.classList && !!b.classList;
    if (canPlayOptSettle) {
      b.classList.add("is-chosen");
      grp.classList.add("is-settling");
      await new Promise((r) => setTimeout(r, 80));
    }
    const e = findChatEntryById(id);
    const sc = viewScroller("calico");
    const nearBot = !opts.fromQueue && !activeThreadRoot && !anchorWin && isCalicoNearBottom(sc);
    const shouldCommitRead = nearBot;
    const keepSnap = !nearBot ? ScrollController.captureInPlaceSnap(sc, id) : null;
    pickedReplyOpts.set(id, { state: "picked", text, at: new Date().toISOString(), sending: true });
    markDecisionJustSettled(id);
    markTopicReadByEntryId(id, allKnownEntries(), { skipRender: true, skipWatermarkAdvance: !shouldCommitRead });
    const switchIdxRaw = b.dataset.switchOptIdx;
    if (switchIdxRaw !== undefined && switchIdxRaw !== "") {
      const switchIdx = Number(switchIdxRaw);
      renderSuper({ force: true });
      try {
        const res = await api("/api/super/router/recover", {
          method: "POST",
          body: { entry_id: id, option_index: switchIdx },
        });
        const picked = pickedReplyOpts.get(id);
        if (picked) picked.sending = false;
        chpEnginesLoaded = false;
        chpModelsInfo = null;
        chpModelsKind = "";
        chpPopSig = "";
        if (res && res.settings && typeof res.settings === "object") {
          chpSyncSettingsBase(res.settings, sup.router);
        }
        if (sup.router && res && res.kind) {
          sup.router.kind = chpKindKey(res.kind);
          sup.router.quota_kind = "";
          sup.router.model = res.model || "";
          sup.router.fallback_active = false;
          sup.router.error = null;
        }
        renderCalicoHead();
        renderCalicoHeadPop();
        renderRouterPendingBars();
        syncQuotaContext();
        const targetDisp = (res && res.target) || (curLang() === "en" ? locEv(text) : text);
        toast(tx("calico.quotaSwitchOk", "已切至 {target}，正在继续处理刚才的消息", { target: targetDisp }));
        api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
      } catch (err) {
        pickedReplyOpts.delete(id);
        justSettledDecisions.delete(id);
        receiptAnimSeen.delete(id);
        b.classList?.remove("is-chosen");
        grp.classList?.remove("is-settling");
        delete grp.dataset.busy;
        grp.querySelectorAll("button").forEach((x) => { x.disabled = false; });
        toast(err?.message || tx("calico.quotaSwitchFailed", "切换失败，请稍后重试"), "attn");
      } finally {
        busyReplyOpts.delete(id);
      }
      return true;
    }
    try {
      await sendSuper(
        text,
        e ? { entry: e.id, who: "Calico", text: e.text } : { entry: id, who: "Calico", text: "" },
        false,
        undefined,
        {
          pick: true,
          scrollBottom: nearBot,
          commitRead: shouldCommitRead,
          restore: keepSnap,
          onRollback: () => {
            pickedReplyOpts.delete(id);
            justSettledDecisions.delete(id);
            receiptAnimSeen.delete(id);
          },
        },
      );
      const picked = pickedReplyOpts.get(id);
      if (picked) {
        picked.sending = false;
      }
    } catch (err) {
      pickedReplyOpts.delete(id);
      justSettledDecisions.delete(id);
      receiptAnimSeen.delete(id);
      b.classList?.remove("is-chosen");
      grp.classList?.remove("is-settling");
      delete grp.dataset.busy;
      grp.querySelectorAll("button").forEach((x) => { x.disabled = false; });
      if (opts.fromQueue) throw err;
      toast(err.message, "attn");
    } finally {
      busyReplyOpts.delete(id);
    }
    return true;
  }
  $("#super-thread").addEventListener("click", (ev) => { handleQuickOptionClick(ev); });
  let inlineFilePickerEl = null;
  let inlineFilePickerTargetId = "";
  function openInlineFilePicker(entryId) {
    if (!entryId || typeof document.createElement !== "function") return;
    inlineFilePickerTargetId = entryId;
    if (!inlineFilePickerEl) {
      inlineFilePickerEl = document.createElement("input");
      inlineFilePickerEl.type = "file";
      inlineFilePickerEl.multiple = true;
      inlineFilePickerEl.className = "file-picker-input";
      inlineFilePickerEl.tabIndex = -1;
      inlineFilePickerEl.addEventListener("change", () => {
        const tid = inlineFilePickerTargetId;
        const picked = [...(inlineFilePickerEl.files || [])];
        inlineFilePickerEl.value = "";
        if (document.activeElement === inlineFilePickerEl) inlineFilePickerEl.blur?.();
        if (tid && picked.length) addInlineFileEntries(tid, picked.map((file) => ({ candidates: [{ file }] })), "pick");
        clearCalicoInlineFocusHold();
        syncCalicoInlineFocus();
        reconcileMobileViewportAfterReturn({ afterExternalReturn: true });
      });
      inlineFilePickerEl.addEventListener("cancel", () => {
        if (document.activeElement === inlineFilePickerEl) inlineFilePickerEl.blur?.();
        clearCalicoInlineFocusHold();
        syncCalicoInlineFocus();
        reconcileMobileViewportAfterReturn({ afterExternalReturn: true });
      });
      document.body?.appendChild?.(inlineFilePickerEl);
    }
    try { inlineFilePickerEl.value = ""; } catch {}
    if (typeof inlineFilePickerEl.showPicker === "function") {
      try { inlineFilePickerEl.showPicker(); return; } catch {}
    }
    inlineFilePickerEl.click?.();
  }
  function addInlineFileEntries(entryId, entries, source = "paste") {
    if (!entryId || !entries?.length) return;
    let list = inlineDecisionFiles.get(entryId);
    if (!list) { list = []; inlineDecisionFiles.set(entryId, list); }
    let pasteClipReadUsed = false;
    let offlineFallbackNotified = false;
    for (const entry of entries) {
      const cands = entry.candidates || [];
      if (!cands.length) continue;
      const attempts = cands.map((c) => startReadCandidate(c, source));
      const primary = cands.find((c) => c.file && !isSyntheticClipImg(c.file))?.file || cands[0].file || cands[0].prebuilt;
      const primaryMime = guessMime(primary) || String(primary?._itemType || "").toLowerCase();
      const f = {
        id: "fi" + (++fileChipSeq),
        name: primary?.name || (isImageFile(primary) || primaryMime.startsWith("image/") ? tx("up.pastedImgPng", "粘贴的图片.png") : tx("up.file", "文件")),
        size: primary?.size || 0,
        isImage: isImageFile(primary) || primaryMime.startsWith("image/"),
        thumb: "", thumbFailed: false, blob: null, mime: primaryMime, machine: "", path: "",
        err: "", errTag: "", retryable: false, uploading: true, phase: "preparing",
        progress: 0, pct: 0, determinate: false, removed: false, abort: null,
      };
      f.done = (async () => {
        const results = await Promise.all(attempts);
        if (f.removed) return;
        const goodFile = results.filter((r) => r.ok && !r.fromHtml);
        let winner = goodFile.find((r) => !r.synthetic && r.sniffed)
          || goodFile.find((r) => r.sniffed)
          || goodFile.find((r) => !r.synthetic && !isUnpreviewableImage(r.type))
          || goodFile[0];
        const tooBig = !winner && results.some((r) => r.reason === "too-large");
        if (!winner && !tooBig && source === "paste" && f.isImage && !pasteClipReadUsed) {
          pasteClipReadUsed = true;
          winner = await readClipboardBitmapFallback(f.name);
          if (f.removed) return;
        }
        if (!winner && !tooBig) winner = results.find((r) => r.ok && r.fromHtml) || null;
        if (!winner) {
          const info = tooBig
            ? { msg: tx("up.tooBig", "文件太大了（最多 25 MB）"), tag: tx("up.tooBigTag", "过大") }
            : readFailInfo(source, f.isImage);
          f.err = info.msg; f.errTag = info.tag; f.uploading = false;
          toast(`${shortFileName(f.name)}：${f.err}`, "attn");
          syncInlineFilesDom(entryId);
          return;
        }
        f.blob = winner.blob; f.size = winner.size; f.mime = winner.type;
        f.isImage = (winner.type || "").startsWith("image/") || f.isImage;
        if (winner.synthetic && results.length > 1) f.name = swapExtForMime(f.name, winner.type);
        else if (winner.name) f.name = winner.name;
        if (f.isImage && !f.thumbFailed && !isUnpreviewableImage(f.mime)) {
          try { f.thumb = URL.createObjectURL(f.blob); } catch { f.thumb = ""; }
        }
        syncInlineFilesDom(entryId);
        let m = targetNow().machine || "";
        let fellBackFrom = "";
        if (m && !isMachineOnline(m)) {
          fellBackFrom = m;
          m = "";
        }
        const doUp = async (targetMach) => {
          f.machine = targetMach || "";
          const up = routeReq(`/api/uploads?name=${encodeURIComponent(f.name)}${targetMach ? "&machine=" + encodeURIComponent(targetMach) : ""}`);
          return {
            up,
            res: await authUpload(up, f.blob, {
              setAbort: (h) => { f.abort = h; },
              isAborted: () => !!f.removed,
              onProgress: (ev) => {
                if (f.removed) return;
                const total = ev?.lengthComputable && ev.total > 0 ? Number(ev.total) : f.size;
                if (total > 0) { f.pct = Math.min(99, Math.max(0, Math.round((Number(ev?.loaded) || 0) * 100 / total))); syncInlineFilesDom(entryId); }
              },
            }),
          };
        };
        try {
          let { up, res } = await doUp(m);
          if (f.removed) return;
          if (m && !res.ok && isOfflineMachineUploadResp(res)) {
            fellBackFrom = m;
            m = "";
            ({ up, res } = await doUp(""));
            if (f.removed) return;
          }
          const d = res.data || {};
          if (!res.ok) {
            const info = friendlyUploadError(null, res.status, d.error || res.statusText, up.hub, d);
            f.err = info.msg; f.errTag = info.tag;
            toast(`${shortFileName(f.name)}：${f.err}`, "attn");
          } else {
            f.path = d.path; f.pct = 100; f.phase = "done";
            if (f.isImage && f.path && f.blob && !thumbs.get(f.path)) {
              try { thumbs.set(f.path, URL.createObjectURL(f.blob)); } catch {}
            }
            if (fellBackFrom && !offlineFallbackNotified) {
              offlineFallbackNotified = true;
              toast(tx("up.offlineFallbackHub", "{machine} 当前离线，附件已暂存到 Hub 本机", { machine: machineOfflineLabel(fellBackFrom) }));
            }
          }
        } catch (err) {
          if (!f.removed && !err?.aborted) {
            const info = friendlyUploadError(err, 0, "", false);
            f.err = info.msg; f.errTag = info.tag;
            toast(`${shortFileName(f.name)}：${f.err}`, "attn");
          }
        } finally {
          f.abort = null; f.uploading = false;
          if (!f.removed) syncInlineFilesDom(entryId);
          pulseSuperTyping({ uploading: hasActiveSuperUpload() });
        }
      })();
      list.push(f);
    }
    syncInlineFilesDom(entryId);
    pulseSuperTyping({ uploading: true });
  }
  function syncInlineInputState(inp, opts = {}) {
    if (!inp) return;
    const id = inp.dataset?.inlineInput;
    if (!id) return;
    if (opts.saveDraft !== false) setInlineDraft(id, inp.value);
    if (!window.CSS?.supports?.("field-sizing", "content") && inp.parentElement?.dataset) {
      inp.parentElement.dataset.replicatedValue = inp.value;
    }
    const box = inp.closest?.("[data-inline-box]");
    if (box) {
      const prevH = typeof box._riLastH === "number" ? box._riLastH : 0;
      const curH = (typeof inp.offsetHeight === "number" && inp.offsetHeight > 0) ? inp.offsetHeight : (inp.scrollHeight || 0);
      const pill = inlinePillLayout(inp.value);
      const canSoftWrap = inp.value.length > 10 || (typeof inp.clientWidth === "number" && inp.clientWidth > 0 && inp.clientWidth < 180);
      const isMulti = pill.multi || (canSoftWrap && curH > 34);
      if (box.classList?.contains?.("is-multiline") !== isMulti) {
        box.classList?.toggle?.("is-multiline", isMulti);
      }
      if (curH > 0) box._riLastH = curH;
      const grew = (prevH > 0 && curH > prevH + 1) || (prevH === 0 && isMulti);
      if ((isMulti && grew) || opts.scrollIntoView) {
        const sc = view === "calico" ? viewScroller("calico") : null;
        if (sc) ensureInlineCardVisible(sc, id, { instant: true });
      }
    }
    const btn = box?.querySelector?.("[data-inline-send]");
    if (btn) btn.disabled = !String(inp.value || "").trim() && !getInlineFiles(id).length;
    if (!opts.skipTyping) pulseSuperTyping({ hasDraft: !!String(inp.value || "").trim() });
  }
  document.addEventListener("paste", (ev) => {
    const inp = ev.target?.closest?.("[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput;
    if (!id) return;
    const dt = ev.clipboardData;
    const rawFiles = collectTransferFiles(dt);
    const html = dt?.getData?.("text/html") || "";
    const plain = dt?.getData?.("text/plain") || "";
    const htmlImgs = extractHtmlDataImages(html);
    if (rawFiles.length) {
      ev.preventDefault();
      addInlineFileEntries(id, buildTransferEntries(rawFiles, htmlImgs, "paste"), "paste");
      return;
    }
    if (!plain.trim() && htmlImgs.length) {
      ev.preventDefault();
      addInlineFileEntries(id, buildTransferEntries([], htmlImgs, "paste"), "paste");
      return;
    }
    if (!plain.trim() && /<img\b[^>]*\bsrc\s*=/i.test(html)) {
      ev.preventDefault();
      readClipboardBitmapFallback(tx("up.pastedImgPng", "粘贴的图片.png")).then((rec) => {
        if (rec?.ok) addInlineFileEntries(id, [{ candidates: [{ prebuilt: rec }] }], "paste");
        else toast(tx("up.pasteStaleToast", "剪贴板里的图片已失效或受限，请重新复制或直接拖入/选择文件"), "attn");
      });
      return;
    }
    const richText = extractPastedRichLinks(html, plain);
    if (richText !== null && insertPastedText(inp, richText)) {
      ev.preventDefault();
      syncInlineInputState(inp);
      return;
    }
    if (plain.trim()) {
      Promise.resolve().then(() => { if (inp.isConnected) syncInlineInputState(inp); });
    }
  });
  document.addEventListener("submit", (ev) => {
    const form = ev.target?.closest?.("form.reply-inline[data-inline-box]");
    if (!form) return;
    ev.preventDefault();
    const id = form.dataset.inlineBox;
    const inp = form.querySelector?.("[data-inline-input]");
    if (inp?.value?.trim() || getInlineFiles(id).length) submitInlineDecision(id, inp?.value || "");
  });
  document.addEventListener("input", (ev) => {
    const inp = ev.target?.closest?.("[data-inline-input]");
    if (!inp) return;
    syncInlineInputState(inp);
  });
  document.addEventListener("compositionstart", (ev) => {
    const inp = ev.target?.closest?.("[data-inline-input]");
    if (!inp) return;
    bindCompositionGuard(inp);
    noteIMECompositionStart(inp);
  });
  document.addEventListener("compositionupdate", (ev) => {
    const inp = ev.target?.closest?.("[data-inline-input]");
    if (!inp) return;
    bindCompositionGuard(inp);
    noteIMECompositionUpdate(inp);
  });
  document.addEventListener("compositionend", (ev) => {
    const inp = ev.target?.closest?.("[data-inline-input]");
    if (!inp) return;
    noteIMECompositionEnd(inp, ev);
    syncInlineInputState(inp);
  });
  document.addEventListener("focusin", (ev) => {
    const t = ev.target;
    if (isInlineInputEl(t)) {
      trackIME(t);
      bindCompositionGuard(t);
      bindInlineCiteSuggest(t);
      const box = t.closest?.("[data-inline-box]");
      if (box && !box._riLastH && typeof t.offsetHeight === "number" && t.offsetHeight > 0) box._riLastH = t.offsetHeight;
      lastInlineFocusMeta = { id: t.dataset.inlineInput, at: performance.now() };
      clearCalicoInlineFocusHold();
    } else if (lastInlineFocusMeta && !isVoidInlineFocus(t, viewScroller("calico"))) {
      lastInlineFocusMeta = null;
    }
    if (!findVisibleMainInlineBox(t)) clearCalicoInlineFocusHold();
    syncCalicoInlineFocus({ targetEl: t });
  }, true);
  document.addEventListener("focusout", (ev) => {
    if (_inRenderSuper) return;
    const t = ev.target;
    if (!t?.closest?.("form.reply-inline[data-inline-box]") && !$("#v-calico")?.classList?.contains?.("is-inline-focus")) return;
    const next = ev.relatedTarget || null;
    if (findVisibleMainInlineBox(next)) {
      syncCalicoInlineFocus({ targetEl: next });
      return;
    }
    if (isCalicoInlineFocusHeld()) return;
    syncCalicoInlineFocus({ targetEl: next, ignoreHold: true });
  }, true);
  document.addEventListener("pointerdown", (ev) => {
    const inlineBox = findVisibleMainInlineBox(ev.target);
    const hitDeferredJump = !!ev.target?.closest?.("#super-jump.has-lock-new");
    if (inlineBox || hitDeferredJump) {
      if ($("#v-calico")?.classList?.contains?.("is-inline-focus") || isMainInlineFocused()) {
        calicoInlinePointerDown = true;
        holdCalicoInlineFocus(INLINE_POINTER_HOLD_MAX_MS);
      }
    } else {
      clearCalicoInlineFocusHold();
    }
    if (lastInlineFocusMeta && !ev.target?.closest?.("[data-inline-box], [data-toggle-inline], #cite-suggest")) lastInlineFocusMeta = null;
  }, { capture: true, passive: true });
  document.addEventListener("pointerup", () => {
    if (calicoInlinePointerDown) {
      calicoInlinePointerDown = false;
      holdCalicoInlineFocus(INLINE_FOCUS_HOLD_MS);
    }
  }, { capture: true, passive: true });
  document.addEventListener("pointercancel", () => {
    if (calicoInlinePointerDown || calicoInlineFocusHoldUntil) {
      clearCalicoInlineFocusHold();
      syncCalicoInlineFocus();
    }
  }, { capture: true, passive: true });
  document.addEventListener("mousedown", (ev) => {
    const box = ev.target?.closest?.("form.reply-inline[data-inline-box]");
    if (!box) {
      clearCalicoInlineFocusHold();
      if (lastInlineFocusMeta && !ev.target?.closest?.("[data-toggle-inline], #cite-suggest")) lastInlineFocusMeta = null;
      return;
    }
    const inlineBtn = ev.target.closest?.("button[data-inline-send], button[data-inline-attach], button[data-inline-quote-clear], button[data-inline-file-rm], button[data-draft-img]");
    if (inlineBtn) {
      if (findVisibleMainInlineBox(box) && ($("#v-calico")?.classList?.contains?.("is-inline-focus") || isMainInlineFocused())) {
        holdCalicoInlineFocus();
      }
      // Keep inline textarea focus intact across mousedown -> click so inline buttons never blur/shift before click fires.
      ev.preventDefault();
      return;
    }
    if (ev.target.closest?.("textarea, button")) return;
    const inp = box.querySelector?.("[data-inline-input]");
    if (!inp) return;
    ev.preventDefault();
    if (document.activeElement !== inp) focusInlineDecisionInput(inp.dataset.inlineInput);
  });
  document.addEventListener("keydown", (ev) => {
    const inp = ev.target?.closest?.("[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput;
    const ime = trackIME(inp);
    if (handleSuperCiteSuggestKeydown(ev, ime, inp)) return;
    if (ev.key === "Enter" && !ev.shiftKey) {
      if (isIMEComposing(ev, ime)) return;
      if (isPostCompositionSafariEnter(ev, ime)) {
        ev.preventDefault();
        return;
      }
      const mod = ev.metaKey || ev.ctrlKey;
      if (prefs.sendKey() === "mod" ? mod : !mod) {
        ev.preventDefault();
        if (ev.repeat) return;
        if (String(inp.value || "").trim() || getInlineFiles(id).length) {
          const form = inp.closest?.("form.reply-inline");
          if (form?.requestSubmit) form.requestSubmit();
          else submitInlineDecision(id, inp.value);
        }
      }
    } else if (ev.key === "Escape" && !isIMEComposing(ev, ime)) {
      ev.preventDefault();
      closeInlineDecision(id, { restoreFocus: true });
    }
  });
  // Clicking outside an open inline comment or decision-card inline box collapses
  // it cleanly and unlocks auto-scroll (drafts & files remain persisted with the draft dot).
  document.addEventListener("click", (ev) => {
    if (!openInlineDecisionId || ev.defaultPrevented) return;
    if (window.getSelection?.()?.toString?.().trim()) return;
    const t = ev.target;
    if (t?.tagName === "INPUT" && t.type === "file") return;
    if (t?.closest?.("form.reply-inline[data-inline-box], #cite-suggest, [data-toggle-inline], .reply-opt, .re-btn[data-re], .sel-quote-pop, .sel-quote-bar, #super-jump.has-lock-new, #lightbox")) return; // a preview of its images too
    const escId = typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(openInlineDecisionId) : openInlineDecisionId;
    const sel = `form.reply-inline[data-inline-box="${escId}"]`;
    const boxes = [...($("#super-thread")?.querySelectorAll?.(sel) || [])];
    const openBox = boxes.find((b) => b && !b.hidden);
    if (!openBox) return;
    const inp = openBox.querySelector?.("[data-inline-input]");
    if (inp && String(inp.value || "").trim()) setInlineDraft(openInlineDecisionId, inp.value);
    closeInlineDecision(openInlineDecisionId, { restoreFocus: false });
  });

  const sg = { a: null, items: [], sup: new Set(), pend: "", list: [], known: null, onb: false, dom: 0, desc: "", before: "" };
  const SG_POPS = ["#quota-popover", "#hub-switch-pop", "#side-plugins-pop", "#pending-more-menu"];

  const sgText = (v) => String(v || "").replace(/[\0-\x1f\x7f\s]+/g, " ").trim();

  function hasSuggestBlock() {
    return !!(isLoginVisible() || isMainOverlayBlocked() || superSearchOpen || ($("#super-search") && !$("#super-search").hidden)
      || pickOpen || dirCtx || calicoMenuOpen || chpOpen || openInlineDecisionId || drawerShell()?.sidebarOverlayOpen
      || $("#lightbox")?.open || document.querySelector?.("dialog[open]")
      || SG_POPS.some((s) => { const el = $(s); return el && !el.hidden && (isPopoverOpen(el) || el.classList?.contains?.("is-open")); }));
  }

  function isSuggestVisible(it) {
    const el = it?.el || it?.msg, sc = $("#super-thread")?.parentElement;
    if (!el || !sc || typeof el.getBoundingClientRect !== "function" || typeof sc.getBoundingClientRect !== "function") return true;
    if (el.isConnected === false || el.closest?.(".is-layout-parked")) return false;
    const sr = sc.getBoundingClientRect(), br = el.getBoundingClientRect();
    return !sr || !br || sr.bottom <= sr.top || br.bottom <= br.top || (br.bottom > sr.top + 4 && br.top < sr.bottom - 4);
  }

  function resolveTabSuggest() {
    const it = sg.items[sg.items.length - 1] || null, inp = superInputEl();
    return it && view === "calico" && !cachePreAuth && !sg.onb && inp && !inp.disabled && inp.dataset?.onbGated !== "1" && inp.value === "" && !superComposing && isSuperComposerEmpty() && !replyTo && $("#cite-suggest")?.hidden !== false && !$("#pending-wrap")?.classList?.contains?.("open") && !hasSuggestBlock() && isSuggestVisible(it) ? it : null;
  }

  function paintSgBtn(b, it, isTab, pk, lang) {
    const key = `${it.text}\0${+it.isLatest}\0${+isTab}\0${lang}`;
    if (b._sgK !== key) {
      b.className = `msg-suggest${it.isLatest ? " is-latest" : ""}${isTab ? " is-tab" : ""}${pk ? " is-picked" : ""}`;
      b.dataset.msgSuggest = it.entryId;
      b.title = it.text;
      b.setAttribute("aria-label", `${tx("calico.suggestFillAria", "填入建议")}：${it.text}`);
      b.innerHTML = `<svg class="ms-arrow" viewBox="0 0 16 16" aria-hidden="true"><path d="M3.5 3.5v4.5a2 2 0 0 0 2 2h6.5M9.5 7.5L12 10l-2.5 2.5"/></svg><span class="ms-text">${esc(it.text)}</span>${isTab ? '<kbd class="ms-kbd" aria-hidden="true">Tab</kbd>' : ""}`;
      b._sgK = key;
    } else b.classList.toggle("is-picked", pk);
  }

  function syncComposerSuggest(ctx = null) {
    const inp = superInputEl(), box = $("#super-thread");
    let changed = false;
    if (ctx?.ui) {
      sg.a = resolveTabSuggest();
      const tabId = sg.a?.entryId || "";
      if (sg.dom) {
        const lang = curLang();
        for (const it of sg.items) if (it.el) paintSgBtn(it.el, it, it.entryId === tabId, sg.pend === it.entryId, lang);
      }
    } else {
      if (ctx) {
        if (ctx.entries) sg.list = ctx.entries;
        if (ctx.knownEntries) sg.known = ctx.knownEntries;
        if (typeof ctx.onbActiveNow === "boolean") sg.onb = ctx.onbActiveNow;
      }
      const out = [];
      if (!cachePreAuth && !sg.onb && !anchorWin) {
        const alive = (e) => e && (e.id || e._localId) && !(e.id && isPendingChatDelete(e.id));
        const talk = sg.list.filter((e) => alive(e) && (e.role === "calico" || e.role === "user") && !isHiddenSuperEntry(e));
        const lo = Math.max(0, talk.length - 12);
        if (talk.some((e, i) => i >= lo && e.suggest)) {
          const srcK = sg.known?.length ? sg.known : allKnownEntries(), known = (srcK?.length ? srcK : talk).filter(alive);
          for (const e of pendingSays) if (alive(e) && !known.includes(e)) known.push(e);
          const ti = computeReplyThreads(known), rootOf = (id) => ti.allMsgToRoot?.get(id) || id, topOf = (e) => effectiveEntryTopic(e, known);
          const pend = typeof activePending === "function" ? activePending().filter((p) => p && pendingKindOf(p) !== "ask") : [];
          const seenT = new Set(), tail = talk[talk.length - 1];
          // Suggestions sent as they were, each message counting for the nearest one before it: sg.sup forgets them on a reload.
          const used = new Set(), offer = new Map();
          for (const x of known) {
            if (x.role === "calico" && x.suggest) offer.set(sgText(x.suggest), x.id);
            else if (offer.size && x.role === "user" && !x.re?.entry && String(x.text || "").length < 400) {
              const t = sgText(x.text);
              if (offer.has(t)) { used.add(offer.get(t)); offer.delete(t); }
            }
          }
          outer: for (let i = talk.length - 1; i >= lo; i--) {
            const e = talk[i];
            if (e.role !== "calico" || !e.id) continue;
            const tTop = topOf(e);
            if (tTop && seenT.has(tTop)) continue;
            const isCard = !!(e.check || entryConfirmOptions(e).length), text = isCard ? "" : sgText(e.suggest);
            if (!text && !isCard) continue; // a plain reply leaves its topic's last suggestion up
            if (tTop) seenT.add(tTop);
            if (!text || sg.sup.has(e.id) || used.has(e.id)) continue;
            const tRoot = rootOf(e.id);
            if (pend.some((p) => p.id === e.id || rootOf(p.id) === tRoot || (tTop && normalizeTopicKey(p.topic || ti.byId?.get(p.id)?.topic || ti.allThreads?.get(rootOf(p.id))?.topicKey || "") === tTop))) continue;
            const kIdx = known.findIndex((x) => x === e || x.id === e.id), eNum = entryIdNum(e.id);
            for (let k = 0; k < known.length; k++) {
              const u = known[k];
              if (u.role !== "user" || (kIdx >= 0 && k <= kIdx)) continue;
              const uNum = entryIdNum(u.id);
              if (eNum > 0 && uNum > 0 && uNum < eNum) continue;
              if (u.re?.entry && (u.re.entry === e.id || userReplyResolvesEntry(u, e, known, ti.byId))) continue outer;
              const uRoot = ti.allMsgToRoot?.get(entryKey(u)) || "", uTop = topOf(u);
              if ((uRoot && tRoot && uRoot === tRoot && !topicsConflict(tTop, uTop)) || (tTop && uTop === tTop)) continue outer;
              if (!u.in_place && !u.re?.entry && !uTop && !tTop) {
                for (let p = talk.findIndex((x) => x === u || (u.id && x.id === u.id)) - 1; p >= i; p--) {
                  if (talk[p].role !== "calico") continue;
                  const pt = topOf(talk[p]);
                  if (talk[p] === e || talk[p].id === e.id || !pt) continue outer;
                  break;
                }
              }
            }
            out.push({ entryId: e.id, entry: e, text, isLatest: false, isTail: e.id === tail.id });
          }
          out.reverse();
        }
      }
      const mounted = [];
      if (box) {
        for (const it of out) {
          const msg = box.querySelector?.(`.msg.assistant[data-id="${CSS.escape(it.entryId)}"]`);
          if (msg) { it.msg = msg; mounted.push([it, msg]); }
        }
      } else for (const it of out) mounted.push([it, null]);
      sg.items = mounted.map(([it]) => it);
      if (sg.items.length) sg.items[sg.items.length - 1].isLatest = true;
      if (sg.pend && !sg.items.some((x) => x.entryId === sg.pend)) sg.pend = "";
      let dom = 0;
      if (box) {
        const want = new Map(sg.items.map((it) => [it.entryId, it]));
        if (sg.dom || sg.items.length) {
          for (const r of [...(box.querySelectorAll?.(".msg-suggest-row") || [])]) {
            if (!want.has(r.firstElementChild?.dataset?.msgSuggest)) { r.remove(); changed = true; }
          }
        }
        for (const [it, msg] of mounted) {
          dom++;
          let row = msg.querySelector?.(":scope > .msg-suggest-row"), b = row?.parentNode === msg ? row.firstElementChild : null;
          if (!b) {
            row = document.createElement("div"); row.className = "msg-suggest-row";
            b = document.createElement("button"); b.type = "button"; b.className = "msg-suggest";
            row.appendChild(b);
            const foot = msg.querySelector?.(":scope > .msg-acts");
            foot?.parentNode === msg ? msg.insertBefore(row, foot) : msg.appendChild(row);
            changed = true;
          }
          it.el = b;
        }
      }
      sg.dom = dom;
      sg.a = resolveTabSuggest();
      const tabId = sg.a?.entryId || "";
      if (dom) {
        const lang = curLang();
        for (const [it] of mounted) paintSgBtn(it.el, it, it.entryId === tabId, sg.pend === it.entryId, lang);
      }
    }
    const desc = sg.a ? `${tx("calico.suggestHintSr", "按 Tab 填入建议：")}${sg.a.text}` : "";
    if (desc !== sg.desc) { sg.desc = desc; desc ? inp?.setAttribute?.("aria-description", desc) : inp?.removeAttribute?.("aria-description"); }
    return changed;
  }

  function acceptComposerSuggest(entryId = "") {
    const it = entryId ? sg.items.find((x) => x.entryId === entryId) : resolveTabSuggest(), inp = superInputEl();
    if (!it || !inp || inp.disabled || inp.dataset?.onbGated === "1") return false;
    if (replyTo?.mode === "supplement") cancelComposerReplyTarget(); // that text is a note for its card, kept there
    // The human's own draft stays, with its quote: the suggestion goes on a new line. Another suggestion is replaced.
    const cur = String(inp.value || ""), own = !!cur.trim() && !sg.items.some((x) => x.text === cur.trim());
    if (own && cur.split("\n").some((l) => l.trim() === it.text)) { inp.focus?.({ preventScroll: true }); return true; } // already in the draft
    sg.pend = it.entryId;
    sg.before = cur.trim() === it.text ? "" : cur;
    if (!own || !replyTo) {
      if (!it.isTail && it.entry) setReply(findChatEntryById(it.entryId) || it.entry, { mode: "quote", focus: false });
      else if (replyTo) setReply(null);
    }
    putInComposer(inp, it.text, own);
    return true;
  }
  // text goes into the composer, on a new line after the human's own draft, else in place of what is there.
  function putInComposer(inp, text, own) {
    const cur = String(inp.value || ""), from = own ? cur.length : 0, ins = (own && !cur.endsWith("\n") ? "\n" : "") + text;
    if (inp.replaceRange) inp.replaceRange(from, cur.length, ins); // keeps the editor's undo
    else inp.value = cur.slice(0, from) + ins;
    grow(inp);
    $("#super-composer")?._syncComposerUI?.();
    syncComposerSuggest({ ui: 1 });
    inp.focus?.({ preventScroll: true });
    try { inp.setSelectionRange?.(inp.value.length, inp.value.length); } catch {}
    if (!inp.replaceRange) inp.scrollTop = inp.scrollHeight; // a long draft: show the line just added
  }

  function handleSuperSuggestKeydown(e, ime) {
    const a = resolveTabSuggest(), inp = superInputEl();
    if (!a || !inp || inp.value !== "" || isIMEComposing(e, ime) || e.metaKey || e.ctrlKey || e.altKey) return false;
    if (e.key === "Tab" && !e.shiftKey) { e.preventDefault(); return acceptComposerSuggest(a.entryId); }
    if (e.key === "Escape") { e.preventDefault(); sg.sup.add(a.entryId); syncComposerSuggest(); return true; }
    return false;
  }

  // The side pane last clicked or focused in. Its text takes no focus, so focus on the body can still mean that pane.
  let sgPane = null;
  for (const type of ["pointerdown", "focusin"]) document.addEventListener(type, (e) => {
    sgPane = e.target?.closest?.("#file-view,#worker-drawer,#notes-pane") || null;
  }, true);

  function canGlobalSuggestTab(t, inp, allowPill = true) {
    if ((!t || t === document.body) && sgPane && !sgPane.hidden && !sgPane.inert) return false;
    if (!t || t === document || t === document.body || t === document.documentElement || t === $("#app") || t === $("#v-calico")) return true;
    if (t === inp || /^(INPUT|TEXTAREA|SELECT)$/i.test(t.tagName || "") || t.isContentEditable) return false;
    if (t.closest?.("input,textarea,select,dialog,[role=dialog],[role=menu],[role=listbox],#super-composer,#worker-drawer,#file-view,#notes-pane,#side-full,#pending-wrap,#super-search,#calico-head-pop,#quota-popover,#calico-menu")) return false;
    const sc = $("#super-thread")?.parentElement;
    if (t === sc || sc?.contains?.(t) || t.closest?.("#super-thread")) {
      const inter = t.closest?.("a[href],button,summary,[tabindex],video,audio");
      return !inter || !!inter.matches?.(allowPill ? ".msg-suggest,#super-thread,.viewer" : "#super-thread,.viewer");
    }
    return false;
  }

  document.addEventListener("keydown", (e) => {
    if (e.defaultPrevented || e.key !== "Tab" || e.shiftKey || e.metaKey || e.ctrlKey || e.altKey) return;
    const inp = superInputEl(), t = e.target && e.target !== document ? e.target : document.activeElement;
    if (isIMEComposing(e, trackIME(inp))) return;
    const a = resolveTabSuggest();
    if (a && canGlobalSuggestTab(t, inp, true)) { e.preventDefault(); acceptComposerSuggest(a.entryId); return; }
    if (!a && view === "calico" && !cachePreAuth && !sg.onb && inp && !inp.disabled && inp.dataset?.onbGated !== "1" && !hasSuggestBlock() && canGlobalSuggestTab(t, inp, false)) {
      e.preventDefault();
      inp.focus?.({ preventScroll: true });
    }
  });

  let sgVisRAF = 0;
  function bumpSgVis() {
    if (!sg.dom || sgVisRAF) return;
    let ran = 0;
    const id = requestAnimationFrame(() => { ran = 1; sgVisRAF = 0; if (sg.dom) syncComposerSuggest({ ui: 1 }); });
    if (!ran) sgVisRAF = id;
  }
  $("#super-thread")?.parentElement?.addEventListener?.("scroll", bumpSgVis, { passive: true });
  window.addEventListener?.("resize", bumpSgVis, { passive: true });

  superInput?.addEventListener("compositionstart", () => syncComposerSuggest({ ui: 1 }));
  superInput?.addEventListener("compositionend", () => syncComposerSuggest({ ui: 1 }));
  superInput?.addEventListener("blur", () => { if (sg.dom && !sg.a) syncComposerSuggest({ ui: 1 }); });

  superComposerCtrl = bindComposer($("#super-composer"), superInput, async (text, ctx) => {
    const re = ctx.re, quoted = ctx.quoted; // quoted: re is a message the human picked, not just the topic's last
    const isInPlace = !!(quoted && !ctx.nearBot);
    const targetEntry = quoted ? findChatEntryById(re.entry) : null;
    const canSettleOpt = !targetEntry?.pick || targetEntry.pick.state === "receded";
    const marksDecision = !!(targetEntry && targetEntry.role === "calico" && Array.isArray(targetEntry.options) && targetEntry.options.length && canSettleOpt && !pickedReplyOpts.has(targetEntry.id));
    if (marksDecision) {
      pickedReplyOpts.set(targetEntry.id, { state: "custom", text: String(text || "").trim(), at: new Date().toISOString(), sending: true, inPlace: isInPlace });
    }
    try {
      await sendSuper(text, re, false, undefined, {
        inPlace: isInPlace,
        scrollBottom: !isInPlace,
        commitRead: !isInPlace,
        ...(ctx.topic ? { topic: ctx.topic } : {}),
        ...(ctx.replyTo ? { replyTo: ctx.replyTo } : {}),
        restore: isInPlace ? ctx.restore : null,
        onRollback: () => {
          if (marksDecision) pickedReplyOpts.delete(targetEntry.id);
          if (quoted?.mode === "supplement") setInlineDraft(re.entry, text);
        },
      });
      if (marksDecision) {
        const picked = pickedReplyOpts.get(targetEntry.id);
        if (picked) {
          picked.sending = false;
        }
      }
    } catch (err) {
      if (marksDecision) pickedReplyOpts.delete(targetEntry.id);
      throw err;
    }
  }, () => targetNow().machine, {
    scope: () => superDraftKey,
    fallbackToHubOnOffline: true,
    routerTyping: true,
    keepFocusOnSend: true,
    onDraftChange: (val) => {
      if (replyTo?.mode === "supplement" && replyTo.entry) setInlineDraft(replyTo.entry, val);
      else storeSuperDraft(superDraftKey, val);
      if (!String(val || "").trim() || val === sg.before) sg.pend = ""; // cleared or undone
      syncComposerSuggest({ ui: 1 });
    },
    onParkedDraft: (key, text) => storeSuperDraft(key, text),
    onFilesChange: () => syncComposerSuggest({ ui: 1 }),
    beforeSend: () => {
      if (typeof closeSuperCiteSuggest === "function") closeSuperCiteSuggest();
      const sgId = sg.pend;
      sg.pend = "";
      if (sgId) sg.sup.add(sgId);
      const quoted = replyTo, inTopic = getActiveTopicSendContext(); // a message typed in a topic goes to that topic
      const re = quoted ? { ...(inTopic?.topic ? { topic: inTopic.topic } : {}), ...quoted } : inTopic?.re || null;
      const sc = view === "calico" ? viewScroller("calico") : null;
      const nearBot = !quoted || todayOpen || (!anchorWin && isCalicoNearBottom(sc)); // from Today it shows at the chat's end
      let keepSnap = null;
      if (quoted) {
        clearInlineDraft(quoted.entry);
        if (!nearBot && sc) {
          keepSnap = ScrollController.captureInPlaceSnap(sc, quoted.entry);
        }
      }
      setReply(null);
      syncComposerSuggest();
      return { re, quoted, topic: re?.topic || inTopic?.topic || "", replyTo: quoted ? "" : inTopic?.replyTo || "", nearBot, restore: keepSnap, sgId };
    },
    onError: (ctx, key) => {
      if (ctx.sgId) sg.sup.delete(ctx.sgId);
      if (key !== superDraftKey) { // sent from a view left since: its quote is there again with its draft
        keepSuperReply(key, ctx.quoted);
        return;
      }
      if (ctx.sgId) sg.pend = ctx.sgId;
      const re = ctx.quoted;
      if (re && !replyTo) {
        setReply(findChatEntryById(re.entry), {
          focus: false,
          mode: re.mode,
          ...(re.excerpt ? { excerptText: re.text } : {}),
          ...(re.topic ? { topic: re.topic } : {}),
        });
      }
      syncComposerSuggest();
    },
  });

