  // ───────────────────────────── local plugins panel & modals (lazy app-panels.js)
  let plgBatchChecking = false;
  let plgAutoUpdateSaving = false;
  let plgBatchPreviewCache = null; // { resp, at }
  let plgPanelAnim = null;
  let plgTabResizeObserver = null;
  let plgTabInkRAF = 0;
  function stopPluginModalResources() {
    if (plgPanelAnim) {
      try { plgPanelAnim.cancel(); } catch {}
      plgPanelAnim = null;
    }
    if (plgTabResizeObserver) {
      try { plgTabResizeObserver.disconnect(); } catch {}
      plgTabResizeObserver = null;
    }
    if (plgTabInkRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(plgTabInkRAF);
      plgTabInkRAF = 0;
    }
  }
  function pluginUpdateBadgeInfo(p) {
    if (!p || p.readonly || !p.update_available) return null;
    const curVer = plgVer(p.version);
    const latVer = p.latest_version ? plgVer(p.latest_version) : "";
    if (latVer && latVer !== curVer) {
      return {
        text: tx("plg.updateBadgeVer", "{ver} 可更新", { ver: latVer }),
        title: tx("plg.updateBadgeTitle", "发现新版本 {latest}（当前 {cur}）", { latest: latVer, cur: curVer || "-" }),
      };
    }
    return {
      text: tx("plg.updateBadgeShort", "可更新"),
      title: tx("plg.updateBadgeCommitTitle", "上游来源有新提交可更新"),
    };
  }
  function pluginUpdateCounts(plg = __S.pluginsPayload) {
    const list = Array.isArray(plg?.plugins) ? plg.plugins : [];
    const total = plg ? list.length : (Number(__S.sup.plugins_summary?.total) || 0);
    const updatable = list.filter((x) => x && !x.readonly && x.capabilities?.update).length;
    const available = plg
      ? list.filter((x) => x && !x.readonly && x.update_available).length
      : (Number(__S.sup.plugins_summary?.update_available) || 0);
    return { total, updatable, available };
  }
  function pluginTopBarActionsHTML(plg = __S.pluginsPayload, loading = false) {
    const counts = pluginUpdateCounts(plg);
    const hasPlugins = counts.total > 0;
    const chkDisabled = plgBatchChecking || !hasPlugins || (loading && !plg);
    const hasUpdates = counts.available > 0;
    const updReady = hasUpdates && !plgBatchChecking;
    const checkBtn = hasPlugins
      ? `<button type="button" class="btn ghost small" id="btn-plugin-check-updates" data-plugin-check-updates ${chkDisabled ? "disabled" : ""}>${INT_ICONS.refresh}<span>${esc(tx(plgBatchChecking ? "plg.checkingUpdate" : "plg.checkUpdatesBtn", plgBatchChecking ? "检查中…" : "检查更新"))}</span></button>`
      : "";
    const updateAllBtn = hasPlugins
      ? `<button type="button" class="btn ${updReady ? "primary" : "ghost"} small plg-batch-upd-btn${updReady ? " is-ready" : ""}" id="btn-plugin-update-all" data-plugin-update-all ${updReady ? "" : `aria-disabled="true" title="${esc(tx("plg.updateAllNoneHint", "暂无可更新插件，可先点击检查更新"))}"`}>${INT_ICONS.arrowUp}<span>${esc(hasUpdates ? tx("plg.updateAllBtnN", "一键更新 ({n})", { n: counts.available }) : tx("plg.updateAllBtn", "一键更新"))}</span></button>`
      : "";
    return `${checkBtn}${updateAllBtn}<button type="button" class="btn small" id="btn-open-plugin-install" data-plugin-install-open>${INT_ICONS.plus}${esc(tx("plg.installBtn"))}</button>`;
  }
  function formatPluginVersionDelta(curVer, latestVer, curCommit, latestCommit) {
    const cv = plgVer(curVer) || "-";
    const lv = plgVer(latestVer) || cv;
    let out = cv === lv ? cv : `${cv} → ${lv}`;
    const cc = String(curCommit || "").trim();
    const lc = String(latestCommit || "").trim();
    if (lc && cc && cc !== lc && lc !== "local directory") {
      out += ` (${cc} → ${lc})`;
    }
    return out;
  }
  function pluginDiffListHTML(diff) {
    const changes = Array.isArray(diff?.changes) ? diff.changes : [];
    if (!diff?.has_changes || !changes.length) return "";
    const rows = changes.map((ch) => {
      const sev = ch.severity === "high" ? "high" : ch.severity === "medium" ? "medium" : "info";
      const sevLbl = tx("plg.diffSev." + sev, sev === "high" ? "高风险" : sev === "medium" ? "中风险" : "变更");
      const beforeArr = Array.isArray(ch.before) ? ch.before.filter(Boolean) : [];
      const afterArr = Array.isArray(ch.after) ? ch.after.filter(Boolean) : [];
      const vals = (beforeArr.length || afterArr.length)
        ? `<div class="plg-diff-vals">${beforeArr.length ? `<div class="plg-diff-val is-del"><span class="plg-diff-val-lbl">${esc(tx("plg.diffBefore", "变更前"))}</span><code>${esc(beforeArr.join(" "))}</code></div>` : ""}${afterArr.length ? `<div class="plg-diff-val is-add"><span class="plg-diff-val-lbl">${esc(tx("plg.diffAfter", "变更后"))}</span><code>${esc(afterArr.join(" "))}</code></div>` : ""}</div>`
        : "";
      return `<div class="plg-diff-row"><div class="plg-diff-head"><span class="plg-diff-sev is-${esc(sev)}">${esc(sevLbl)}</span><code class="plg-diff-field">${esc(ch.field || ch.category || "")}</code></div>${ch.summary ? `<div class="plg-diff-summary">${esc(ch.summary)}</div>` : ""}${vals}</div>`;
    }).join("");
    return `<div class="plg-diff-list" aria-label="${esc(tx("plg.diffAria", "清单安全差异"))}">${rows}</div>`;
  }
  function pluginSafeAutoUpdateEnabled(plg = __S.pluginsPayload) {
    if (typeof plg?.safe_auto_update === "boolean") return plg.safe_auto_update;
    if (typeof autoCache?.settings?.data?.settings?.plugin_safe_auto_update === "boolean") {
      return autoCache.settings.data.settings.plugin_safe_auto_update;
    }
    if (typeof __S.sup?.plugins_summary?.safe_auto_update === "boolean") {
      return __S.sup.plugins_summary.safe_auto_update;
    }
    return false;
  }
  function localPluginsSectionHTML(plg = __S.pluginsPayload, loading = false) {
    const pluginList = Array.isArray(plg?.plugins) ? plg.plugins : [];
    const pluginErrors = Array.isArray(plg?.errors) ? plg.errors : [];
    const countLabel = plg ? pluginList.length : (loading ? (__S.sup.plugins_summary?.total ?? "…") : 0);
    const autoOn = pluginSafeAutoUpdateEnabled(plg);
    const autoTip = tx("plg.safeAutoUpdateTip", "仅在兼容、无命令或权限变更且无在跑任务时后台静默更新；含权限或命令变更仍需手动确认");
    const pluginCards = pluginList.length ? pluginList.map((p) => {
      const st = p.state || "unconfigured", ver = p.readonly ? "" : plgVer(p.version);
      const updBadgeInfo = pluginUpdateBadgeInfo(p);
      const updBadge = updBadgeInfo
        ? `<span class="plg-upd-pill" title="${esc(updBadgeInfo.title)}"><span class="plg-upd-arrow" aria-hidden="true">↑</span><span>${esc(updBadgeInfo.text)}</span></span>`
        : "";
      const stateLbl = pluginStateLabel(p);
      const sum = pluginCleanSummary(stateLbl, p.summary || p.legacy_source || "");
      const webHref = pluginOpenWebHref(p);
      const canOpenWeb = !!webHref && pluginCanOpenWeb(p);
      const rightCtrl = (p.readonly || !p.capabilities?.toggle)
        ? `<span class="int-coming-pill">${esc(tx("plg.readonlyPill"))}</span>`
        : `<div class="int-switch-wrap"><button type="button" class="switch" role="switch" aria-checked="${p.enabled ? "true" : "false"}" ${st === "connecting" ? "disabled" : ""} aria-label="${esc(tx(p.kind === "service" ? "plg.cardToggleServiceAria" : "plg.cardToggleAria", "", { name: p.name }))}" data-plugin-toggle="${esc(p.id)}"></button></div>`;
      const manageAct = `<span class="int-act" aria-hidden="true">${esc(tx(st === "error" ? "common.fixChev" : "common.manage"))}</span>`;
      const footAct = canOpenWeb
        ? `<span class="int-foot-acts"><a class="int-web-link" href="${esc(webHref)}" target="_blank" rel="noopener noreferrer" title="${esc(webHref)}" aria-label="${esc(tx("plg.openWebAria", "打开 {name} 页面", { name: p.name }))}">${esc(tx("plg.openWeb", "打开 ↗"))}</a>${manageAct}</span>`
        : manageAct;
      return `<article class="int-card${st === "error" ? " is-error" : ""}" data-plugin-card="${esc(p.id)}"><div class="int-card-top"><span class="int-logo" aria-hidden="true">${pluginIconSVG(p)}</span><div class="int-head"><h3 class="int-title"><button type="button" class="int-card-hit" data-plugin-open="${esc(p.id)}" aria-label="${esc(tx("plg.cardOpenAria", "", { name: p.name }))}">${esc(p.name)}</button></h3><p class="int-sub is-plugin-sub"><span class="int-kind-tag">${esc(pluginKindLabel(p.kind))}</span>${ver ? `<span class="int-sub-txt mono">${esc(ver)}</span>` : ""}${updBadge}</p></div>${rightCtrl}</div><p class="int-desc is-clamp-2">${esc(p.description || "")}</p><div class="int-foot"><span class="int-status is-${esc(st)}"><span class="sdot ${esc(st)}" aria-hidden="true"></span><span class="int-status-txt"><span class="int-state-lbl">${esc(stateLbl)}</span>${sum ? ` · ${esc(sum)}` : ""}</span></span>${footAct}</div></article>`;
    }).join("") : (loading && !plg
      ? `<article class="int-card is-empty-install" data-plugins-loading aria-busy="true"><span class="int-status is-connecting"><span class="sdot connecting" aria-hidden="true"></span>${esc(tx("common.loading", "加载中…"))}</span></article>`
      : `<article class="int-card is-empty-install"><div><h3 class="int-title" style="margin-bottom:4px">${esc(tx("plg.emptyTitle"))}</h3><p class="int-desc" style="margin:0">${esc(tx("plg.emptyDesc"))}</p></div><button type="button" class="btn small" data-plugin-install-open>${INT_ICONS.plus}${esc(tx("plg.installFirstBtn"))}</button></article>`);
    const loadErrHTML = pluginErrors.length ? `<div class="int-modal-alert plg-load-errs" role="alert"><span class="sdot error" aria-hidden="true"></span><div><strong>${esc(tx("plg.loadErrTitle"))}</strong><ul>${pluginErrors.map((e) => `<li><code class="mono">${esc(e.path || e.id || "")}</code> — ${esc(e.error || "")}</li>`).join("")}</ul></div></div>` : "";
    return `<div class="int-sec-bar">
        <div class="int-sec-head-left">
          <h2 class="int-sec-heading">${esc(tx("plg.secLocal"))} <span class="int-sec-count">${esc(String(countLabel))}</span></h2>
          <span class="int-sec-path">~/.calico/plugins/</span>
        </div>
        <div class="plg-auto-upd" title="${esc(autoTip)}">
          <label class="plg-auto-upd-lbl" id="plg-auto-upd-lbl" for="btn-plugin-safe-auto-update">${esc(tx("plg.safeAutoUpdateLabel", "安全补丁自动更新"))}</label>
          <button type="button" class="switch plg-auto-upd-sw" id="btn-plugin-safe-auto-update" role="switch" aria-checked="${autoOn ? "true" : "false"}" aria-labelledby="plg-auto-upd-lbl" aria-description="${esc(autoTip)}" data-plugin-safe-auto-update${plgAutoUpdateSaving ? " disabled" : ""}></button>
        </div>
      </div>
      ${loadErrHTML}
      <section class="int-grid" aria-label="${esc(tx("plg.secLocalAria"))}">${pluginCards}</section>`;
  }
  function patchLocalPluginsSection(body, plg, loading = false) {
    if (!body || __S.view !== "auto" || __S.autoTab !== "integrations" || body._renderedTab !== "integrations" || !body._tabRendered) return false;
    const pSig = plgSig(plg, loading);
    if (pSig === body._pluginsSig) return false;
    const sec = body.querySelector?.("#int-plugins-sec");
    if (!sec) {
      if (__S.intPayload) repaintIntegrationsGrid(true);
      return true;
    }
    sec.innerHTML = localPluginsSectionHTML(plg, loading);
    const acts = body.querySelector?.("#int-intro-acts");
    if (acts) acts.innerHTML = pluginTopBarActionsHTML(plg, loading);
    const stat = body.querySelector?.(".int-summary-stat");
    if (stat && __S.intPayload) stat.textContent = integrationsSummaryText(__S.intPayload, plg, loading);
    body._pluginsSig = pSig;
    return true;
  }
  // local plugins modals
  function findLocalPlugin(id) { return (__S.pluginsPayload?.plugins || []).find((x) => x.id === id) || null; }
  function plgVer(v) { return v ? `v${String(v).replace(/^v/i, "")}` : ""; }
  function plgPath(p) { return p.readonly ? (p.legacy_source || p.install_dir) : p.install_dir; }
  function isPlgModal(k, d) { return !!(intModal?.open && __S.intModalKind === k && __S.intModalDraft === d); }
  function plgAlert(msg, prefix = "", role = "alert") {
    return msg ? `<div class="int-modal-alert" role="${role}"><span class="sdot error" aria-hidden="true"></span><div>${prefix ? `<strong>${esc(prefix)}</strong>` : ""}${esc(msg)}</div></div>` : "";
  }
  function repaintIntegrationsGrid(sig = false) {
    if (__S.view !== "auto" || __S.autoTab !== "integrations" || !__S.intPayload) return;
    const body = $("#auto-body");
    if (!body) return;
    const advOpen = (!sig || body._renderedTab === "integrations") && !!body.querySelector("#int-adv-fold[open]");
    if (sig) {
      body._intSig = JSON.stringify(__S.intPayload);
      body._pluginsSig = plgSig(__S.pluginsPayload, false);
    }
    gmKeyed(body, ".int-card", () => {
      body.innerHTML = integrationsHTML(__S.intPayload, __S.pluginsPayload);
      if (advOpen) { const f = body.querySelector("#int-adv-fold"); if (f) f.open = true; }
    }, body._renderedTab === "integrations" && !!body._tabRendered, ".int-foot");
  }
  async function refreshPluginsData(force = true) {
    const gen = ++__S.pluginsFetchGen;
    const r = await api(force ? "/api/super/plugins?refresh=1" : "/api/super/plugins");
    if (gen !== __S.pluginsFetchGen) return __S.pluginsPayload || r;
    __S.pluginsPayload = r;
    if (autoCache.integrations) autoCache.integrations = { ...autoCache.integrations, pluginsData: r };
    renderSidePluginPages();
    repaintIntegrationsGrid(true);
    return r;
  }
  async function togglePluginCard(id, btn) {
    const p = findLocalPlugin(id);
    if (!p || p.readonly || p.state === "connecting") return;
    const on = !p.enabled, act = on ? "start" : "stop", s = p.kind === "service";
    const card = btn?.closest?.(".int-card");
    gmSw(btn, on, 1);
    const prev = [p.state, p.summary, p.enabled];
    p.state = "connecting"; p.enabled = on;
    p.summary = tx(on ? (s ? "plg.togglingStart" : "plg.togglingEnable") : (s ? "plg.togglingStop" : "plg.togglingDisable"));
    if (card) {
      const sd = card.querySelector?.(".sdot"), st = card.querySelector?.(".int-status-txt");
      if (sd) sd.className = "sdot connecting";
      if (st) st.textContent = p.summary;
    } else repaintIntegrationsGrid(false);
    try {
      const res = await api(`/api/super/plugins/${encodeURIComponent(id)}/action`, { body: { action: act } });
      if (res?.plugin && __S.pluginsPayload?.plugins) {
        const i = __S.pluginsPayload.plugins.findIndex((x) => x.id === id);
        if (i >= 0) __S.pluginsPayload.plugins[i] = res.plugin;
        renderSidePluginPages();
      }
      toast(tx(on ? (s ? "plg.startedToast" : "plg.enabledToast") : (s ? "plg.stoppedToast" : "plg.disabledToast"), "", { name: p.name }));
      await refreshPluginsData(false);
    } catch (err) {
      [p.state, p.summary, p.enabled] = prev;
      toast(err.message || tx("common.loadFailed"), "attn");
      await refreshPluginsData(false).catch(() => {});
    }
  }

  const PLG_TAB_ORDER = ["overview", "config", "logs"];
  function syncPluginTabInk({ animate = false } = {}) {
    const d = __S.intModalDraft;
    if (!d || __S.intModalKind !== "plugin" || !intModal || !intModal.open) return;
    const tabsEl = $("#int-modal-tabs");
    const inkEl = $("#plg-tab-ink");
    const activeBtn = $(`#plg-tab-${d.tab}`);
    if (!tabsEl || tabsEl.hidden || !inkEl || !activeBtn) return;
    const x = activeBtn.offsetLeft || 0;
    const w = activeBtn.offsetWidth || 0;
    if (!w) return;
    d._tabInkSyncedSeq = d._tabInkReqSeq || 0;
    if (!animate || prefersReducedMotion()) {
      tabsEl.classList?.remove("is-ink-anim");
      inkEl.style.transform = `translate3d(${x}px, 0, 0) scaleX(${w})`;
      tabsEl.classList?.add("has-ink");
      requestAnimationFrame(() => requestAnimationFrame(() => {
        if (tabsEl.classList?.contains("has-ink")) {
          tabsEl.classList.add("is-ink-anim");
        }
      }));
      return;
    }
    tabsEl.classList?.add("has-ink", "is-ink-anim");
    inkEl.style.transform = `translate3d(${x}px, 0, 0) scaleX(${w})`;
  }
  function schedulePluginTabInk({ animate = false, preferObserver = false } = {}) {
    const d = __S.intModalDraft;
    if (!d || __S.intModalKind !== "plugin" || !intModal || !intModal.open) return;
    const req = (d._tabInkReqSeq = (d._tabInkReqSeq || 0) + 1);
    if (plgTabInkRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(plgTabInkRAF);
      plgTabInkRAF = 0;
    }
    const commit = () => {
      plgTabInkRAF = 0;
      if (!intModal?.open || __S.intModalKind !== "plugin" || __S.intModalDraft !== d) return;
      if (d._tabInkSyncedSeq === req) return;
      syncPluginTabInk({ animate });
    };
    if (typeof requestAnimationFrame !== "function") {
      commit();
      return;
    }
    if (preferObserver) {
      plgTabInkRAF = requestAnimationFrame(() => {
        plgTabInkRAF = 0;
        if (!intModal?.open || __S.intModalKind !== "plugin" || __S.intModalDraft !== d) return;
        if (d._tabInkSyncedSeq === req) return;
        syncPluginTabInk({ animate });
      });
      return;
    }
    plgTabInkRAF = requestAnimationFrame(commit);
  }
  function switchPluginTab(next, { focusTab = false } = {}) {
    const d = __S.intModalDraft;
    if (!d || __S.intModalKind !== "plugin" || !next || d.tab === next) return;
    const prevIdx = PLG_TAB_ORDER.indexOf(d.tab);
    const nextIdx = PLG_TAB_ORDER.indexOf(next);
    const dir = nextIdx >= prevIdx ? 1 : -1;
    if (plgPanelAnim) {
      try { plgPanelAnim.cancel(); } catch {}
      plgPanelAnim = null;
    }
    d.tab = next;
    const bodyEl = $("#int-modal-body");
    if (bodyEl) bodyEl.scrollTop = 0;
    if (next === "config" && !d.cfgDone && !d.cfgLoad) {
      loadPluginConfig(d, { tabSwitched: true, dir });
    } else if (next === "logs" && !d.logDone && !d.logLoad) {
      loadPluginLogs(d, false, { tabSwitched: true, dir });
    } else {
      renderPluginModal({ tabSwitched: true, dir });
    }
    syncPluginTabInk({ animate: true });
    if (focusTab) {
      try { $(`#plg-tab-${next}`)?.focus?.({ preventScroll: true }); } catch {}
    }
  }
  function openPluginModal(id, tab = "overview") {
    const p = findLocalPlugin(id);
    if (!p || !intModal) return;
    resetIntModalChrome();
    intModal.setAttribute("data-modal-kind", "plugin");
    __S.intModalKind = "plugin";
    __S.intModalDraft = {
      id: p.id, p, tab,
      _tabsSig: "",
      cfgLoad: tab === "config",
      logLoad: tab === "logs",
      schema: Array.isArray(p.config_schema) ? p.config_schema : [],
      val: {}, secSet: {}, sec: {}, clr: new Set(), rev: new Set(), ferr: {},
      cfgPath: p.config_path || "", lines: [], src: p.log_source || "", limit: 120, wrap: true, keep: true,
    };
    renderPluginModal();
    if (!intModal.open) intModal.showModal();
    $("#int-modal-body").scrollTop = 0;
    schedulePluginTabInk({ animate: false, preferObserver: true });
    if (tab === "config") loadPluginConfig(__S.intModalDraft, { skipInitialRender: true });
    if (tab === "logs") loadPluginLogs(__S.intModalDraft, false, { skipInitialRender: true });
  }

  async function loadPluginConfig(d, { skipInitialRender = false, tabSwitched = false, dir = 1 } = {}) {
    if (!d || (d.cfgLoad && !skipInitialRender)) return;
    d.cfgLoad = true; d.cfgErr = "";
    if (!skipInitialRender) renderPluginModal({ tabSwitched, dir });
    try {
      const r = await api(`/api/super/plugins/${encodeURIComponent(d.id)}/config`);
      if (!isPlgModal("plugin", d)) return;
      d.schema = Array.isArray(r.schema) ? r.schema : [];
      d.val = r.values && typeof r.values === "object" ? JSON.parse(JSON.stringify(r.values)) : {};
      d.secSet = r.secret_set && typeof r.secret_set === "object" ? { ...r.secret_set } : {};
      d.cfgPath = r.config_path || d.cfgPath;
      d.cfgDone = true;
    } catch (err) { if (isPlgModal("plugin", d)) d.cfgErr = err.message || tx("common.loadFailed"); }
    finally { d.cfgLoad = false; if (isPlgModal("plugin", d)) renderPluginModal(); }
  }

  async function loadPluginLogs(d, silent = false, { skipInitialRender = false, tabSwitched = false, dir = 1 } = {}) {
    if (!d || (d.logLoad && !skipInitialRender)) return;
    d.logLoad = true; d.logErr = "";
    if (!silent && !skipInitialRender) renderPluginModal({ tabSwitched, dir });
    try {
      const r = await api(`/api/super/plugins/${encodeURIComponent(d.id)}/logs?lines=${encodeURIComponent(d.limit)}`);
      if (!isPlgModal("plugin", d)) return;
      d.lines = Array.isArray(r.lines) ? r.lines : [];
      d.src = r.source || d.src;
      d.trunc = !!r.truncated;
      d.logDone = true;
    } catch (err) { if (isPlgModal("plugin", d)) d.logErr = err.message || tx("common.loadFailed"); }
    finally { d.logLoad = false; if (isPlgModal("plugin", d)) renderPluginModal(); }
  }

  function normalizePluginStringListItem(raw, preserveTrailingSpace) {
    const s = String(raw ?? "");
    if (preserveTrailingSpace) {
      return s.replace(/^\s+/, "").replace(/[^\S ]+$/, "");
    }
    return s.trim();
  }

  function normalizePluginStringListValue(raw, preserveTrailingSpace) {
    const src = Array.isArray(raw)
      ? raw
      : (typeof raw === "string" ? raw.replace(/\r\n/g, "\n").split(/[\n,]/) : []);
    const out = [];
    for (const item of src) {
      const v = normalizePluginStringListItem(item, preserveTrailingSpace);
      if (v && !out.includes(v)) out.push(v);
    }
    return out;
  }

  function validatePluginField(f, d) {
    if (!f || f.type === "secret" || f.type === "boolean") return "";
    const raw = d.val[f.key], v = { label: f.label };
    if (f.type === "number") {
      const s = String(raw ?? "").trim();
      if (!s) return f.required ? tx("plg.cfgRequiredErr", "", v) : "";
      const n = Number(s);
      if (!Number.isFinite(n)) return tx("plg.cfgNumErr", "", v);
      if (f.min != null && n < f.min) return tx("plg.cfgMinErr", "", { ...v, min: f.min });
      if (f.max != null && n > f.max) return tx("plg.cfgMaxErr", "", { ...v, max: f.max });
      return "";
    }
    if (f.type === "string_list") {
      const arr = normalizePluginStringListValue(raw, Boolean(f.preserve_trailing_space));
      return f.required && !arr.length ? tx("plg.cfgRequiredErr", "", v) : "";
    }
    return f.required && !String(raw ?? "").trim() ? tx("plg.cfgRequiredErr", "", v) : "";
  }

  function renderPluginModal({ tabSwitched = false, dir = 1 } = {}) {
    if (!intModal || !__S.intModalDraft || __S.intModalKind !== "plugin") return;
    const d = __S.intModalDraft, p = findLocalPlugin(d.id) || d.p;
    if (!p) return;
    d.p = p;
    const st = d.busy ? "connecting" : (p.state || "unconfigured");
    $("#int-modal-icon").innerHTML = pluginIconSVG(p);
    $("#int-modal-title").textContent = p.name;
    $("#int-modal-state").innerHTML = `<span class="sdot ${esc(st)}" aria-hidden="true"></span><span>${esc(d.busy ? tx("plg.st.connecting") : pluginStateLabel(p))}</span>`;
    $("#int-modal-sub").textContent = `${pluginKindLabel(p.kind)} · ${p.readonly ? tx("plg.readonlyPill") : plgVer(p.version)} · ${plgPath(p)}`;

    const tabs = [["overview", "plg.tabOverview"]];
    if (!p.readonly) tabs.push(["config", "plg.tabConfig"]);
    if (p.capabilities?.logs) tabs.push(["logs", "plg.tabLogs"]);
    if (!tabs.some(([id]) => id === d.tab)) d.tab = "overview";
    const tabsEl = $("#int-modal-tabs");
    if (tabsEl) {
      tabsEl.hidden = tabs.length <= 1;
      tabsEl.setAttribute("role", "tablist");
      tabsEl.setAttribute("aria-label", tx("plg.tabsAria"));
      const tabSig = `${curLang()}|${tabs.map(([id]) => id).join(",")}`;
      if (d._tabsSig !== tabSig) {
        d._tabsSig = tabSig;
        tabsEl.classList?.remove("has-ink", "is-ink-anim");
        tabsEl.innerHTML = tabs.map(([id, k]) => `<button type="button" role="tab" id="plg-tab-${id}" tabindex="${d.tab === id ? "0" : "-1"}" aria-selected="${d.tab === id ? "true" : "false"}" data-plg-tab="${id}">${esc(tx(k))}</button>`).join("")
          + `<span class="int-tab-ink" id="plg-tab-ink" aria-hidden="true"></span>`;
        if (plgTabResizeObserver) {
          try { plgTabResizeObserver.disconnect(); } catch {}
          plgTabResizeObserver = null;
        }
        if (typeof ResizeObserver === "function" && tabs.length > 1) {
          plgTabResizeObserver = new ResizeObserver(() => syncPluginTabInk({ animate: false }));
          try { plgTabResizeObserver.observe(tabsEl); } catch {}
        }
        tabsEl.onclick = (ev) => {
          const next = ev.target.closest("[data-plg-tab]")?.dataset.plgTab;
          if (!next || d.tab === next) return;
          switchPluginTab(next);
        };
        tabsEl.onkeydown = (ev) => {
          const keys = ["ArrowLeft", "ArrowRight", "Home", "End"];
          if (!keys.includes(ev.key) || tabs.length <= 1) return;
          const ids = tabs.map(([id]) => id);
          const idx = Math.max(0, ids.indexOf(d.tab));
          let nextIdx = idx;
          if (ev.key === "ArrowLeft") nextIdx = (idx - 1 + ids.length) % ids.length;
          else if (ev.key === "ArrowRight") nextIdx = (idx + 1) % ids.length;
          else if (ev.key === "Home") nextIdx = 0;
          else if (ev.key === "End") nextIdx = ids.length - 1;
          ev.preventDefault();
          switchPluginTab(ids[nextIdx], { focusTab: true });
        };
      } else {
        for (const [id] of tabs) {
          const btn = $(`#plg-tab-${id}`);
          if (!btn) continue;
          const on = d.tab === id;
          btn.setAttribute("aria-selected", on ? "true" : "false");
          btn.tabIndex = on ? 0 : -1;
        }
      }
    }
    const body = $("#int-modal-body");
    const keepScroll = !tabSwitched && intModal.open ? body.scrollTop : 0;
    if (d.tab === "overview") renderPluginOverviewTab(d, p);
    else if (d.tab === "config") renderPluginConfigTab(d, p);
    else renderPluginLogsTab(d, p);
    body.scrollTop = keepScroll;
    const panelEl = body?.querySelector?.(".plg-panel");
    if (tabSwitched && panelEl && !prefersReducedMotion() && typeof panelEl.animate === "function") {
      if (plgPanelAnim) {
        try { plgPanelAnim.cancel(); } catch {}
      }
      plgPanelAnim = panelEl.animate(
        [
          { opacity: 0, transform: `translate3d(${dir * 4}px, 0, 0)` },
          { opacity: 1, transform: "translate3d(0, 0, 0)" },
        ],
        { duration: 145, easing: "cubic-bezier(0.22, 1, 0.36, 1)" }
      );
      plgPanelAnim.onfinish = () => { plgPanelAnim = null; };
      plgPanelAnim.oncancel = () => { plgPanelAnim = null; };
    }
  }

  function renderPluginOverviewTab(d, p) {
    const run = p.state === "connected", dis = (d.busy || p.state === "connecting") ? "disabled" : "", caps = p.capabilities || {};
    const btns = [];
    if (!p.readonly) {
      if (caps.start && !run) btns.push(`<button type="button" class="btn primary small" data-plg-act="start" ${dis}>${esc(tx("plg.actStart"))}</button>`);
      else if (!caps.start && p.kind !== "service" && !p.enabled) btns.push(`<button type="button" class="btn primary small" data-plg-act="start" ${dis}>${esc(tx("plg.actEnable"))}</button>`);
      if (caps.stop && run) btns.push(`<button type="button" class="btn small" data-plg-act="stop" ${dis}>${esc(tx("plg.actStop"))}</button>`);
      else if (!caps.stop && p.kind !== "service" && p.enabled) btns.push(`<button type="button" class="btn small" data-plg-act="stop" ${dis}>${esc(tx("plg.actDisable"))}</button>`);
      if (caps.restart) btns.push(`<button type="button" class="btn small" data-plg-act="restart" ${dis}>${esc(tx("plg.actRestart"))}</button>`);
    }
    if (caps.check) btns.push(`<button type="button" class="btn small" data-plg-act="check" ${dis}>${esc(tx("plg.actCheck"))}</button>`);
    const webHref = pluginOpenWebHref(p);
    if (webHref && (!d.busy || d.busy === "check") && pluginCanOpenWeb(p)) btns.push(`<a class="btn small plg-web-btn" href="${esc(webHref)}" target="_blank" rel="noopener noreferrer" title="${esc(webHref)}" aria-label="${esc(tx("plg.openWebAria", "打开 {name} 页面", { name: p.name }))}">${esc(tx("plg.openWeb", "打开 ↗"))}</a>`);
    if (p.registered_forge && (__S.intPayload?.integrations || []).some((x) => x.kind === p.id)) btns.push(`<button type="button" class="btn small" data-plg-open-forge>${esc(tx("plg.openForgeConfig"))}</button>`);

    const updDiff = d.upd?.diff || d.upd?.manifest?.diff || null;
    const updDiffHTML = d.upd?.has_update ? pluginDiffListHTML(updDiff) : "";
    const updRisk = !!(d.upd?.has_update && updDiff?.requires_confirmation);
    const upd = d.upd
      ? `<div class="plg-update-box${updDiffHTML || updRisk ? " has-diff" : ""}" role="status"><div class="plg-update-box-head"><div>${esc(d.upd.has_update ? tx("plg.updateFound", "", { latest: d.upd.latest_version, cur: d.upd.current_version }) : tx("plg.updateUpToDate", "", { cur: d.upd.current_version }))}</div>${d.upd.has_update && d.upd.preview_token ? `<button type="button" class="btn primary plg-xs" id="plg-apply-upd" ${d.updApply ? "disabled" : ""}>${esc(tx(d.updApply ? "plg.updating" : (updRisk ? "plg.applyRiskUpdate" : "plg.applyUpdate")))}</button>` : ""}</div>${updRisk ? `<div class="plg-diff-warn-banner"><span class="plg-diff-warn-icon" aria-hidden="true">!</span><span>${esc(tx("plg.diffReviewWarn", "本次更新修改了命令、权限或外部链接，请核对后再确认。"))}</span></div>` : ""}${updDiffHTML}</div>`
      : (p.update_check_error ? `<p class="plg-upd-quiet-note">${esc(tx("plg.updateErrHint", "上次版本检查失败：{err}", { err: p.update_check_error }))}</p>` : "");
    const delDis = d.delBusy ? "disabled" : "";
    const delBox = d.askDel ? `<div class="plg-inline-confirm"><p>${esc(tx("plg.uninstallPrompt", "", { name: p.name, dir: p.install_dir }))}</p><label><input type="checkbox" id="plg-keep-cfg" ${d.keep ? "checked" : ""}> ${esc(tx("plg.keepConfigLabel"))}</label><div class="plg-ctrl-row"><button type="button" class="btn plg-danger-ghost small" id="plg-confirm-del" ${delDis}>${esc(tx(d.delBusy ? "plg.uninstalling" : "plg.confirmUninstall"))}</button><button type="button" class="btn ghost small" id="plg-cancel-del" ${delDis}>${esc(tx("common.cancel"))}</button></div></div>` : "";
    const maint = p.readonly
      ? `<section class="int-sec"><p class="int-field-help">${esc(tx("plg.readonlyNote"))} <code>${esc(plgPath(p))}</code></p></section>`
      : `<section class="int-sec"><h3 class="int-sec-title">${esc(tx("plg.secMaint"))}</h3><div class="plg-ctrl-row">${caps.update ? `<button type="button" class="btn ${p.update_available && !d.upd ? "primary " : ""}small" id="plg-check-upd" ${d.updChk ? "disabled" : ""}>${esc(tx(d.updChk ? "plg.checkingUpdate" : "plg.checkUpdate"))}</button>` : ""}<button type="button" class="btn plg-danger-ghost small" id="plg-ask-del" ${delDis}>${esc(tx("plg.uninstall"))}</button></div>${upd}${delBox}</section>`;
    const metaUpdInfo = pluginUpdateBadgeInfo(p);
    const metaVerHtml = `${esc(p.readonly ? tx("plg.readonlyPill") : plgVer(p.version))}${metaUpdInfo ? ` <span class="plg-upd-pill" title="${esc(metaUpdInfo.title)}"><span class="plg-upd-arrow" aria-hidden="true">↑</span><span>${esc(metaUpdInfo.text)}</span></span>` : ""}`;
    const meta = [
      ["plg.metaKind", `${esc(pluginKindLabel(p.kind))} (<code class="mono">${esc(p.kind)}</code>)`, 0],
      ["plg.metaVersion", metaVerHtml, 1],
      ["plg.metaDir", esc(plgPath(p)), 1],
      ["plg.metaSource", esc(p.source || p.install_dir), 1],
      ["plg.metaManager", esc(p.manager || "-"), 1],
    ].map(([k, v, m]) => `<div class="plg-meta-row"><dt>${esc(tx(k))}</dt><dd${m ? ' class="mono"' : ""}>${v}</dd></div>`).join("");

    const autoStartCtrl = (!p.readonly && p.kind === "service" && caps.start)
      ? `<label class="plg-autostart-toggle"><input type="checkbox" id="plg-autostart-chk" ${p.auto_start ? "checked" : ""} ${d.busy ? "disabled" : ""}> <span>${esc(tx("plg.autoStartLabel", "随 Hub 启动自动拉起服务"))}</span></label>`
      : "";
    const body = $("#int-modal-body"), idEnc = encodeURIComponent(p.id);
    body.innerHTML = `<div class="plg-panel" role="tabpanel" aria-labelledby="plg-tab-overview">${plgAlert(p.state === "error" ? (p.error || p.summary) : "", tx("plg.errBanner"))}${plgAlert(p.duplicate_warning, tx("plg.dupBanner"), "status")}<section class="int-sec"><h3 class="int-sec-title">${esc(tx("plg.secControl"))}</h3><div class="plg-ctrl-row">${btns.join("")}</div>${autoStartCtrl}${p.summary ? `<p class="int-field-help">${esc(tx("plg.curSummary", "", { summary: p.summary }))}</p>` : ""}</section><section class="int-sec"><h3 class="int-sec-title">${esc(tx("plg.secInfo"))}</h3><dl class="plg-meta-list">${meta}</dl></section>${maint}</div>`;
    $("#int-modal-foot").innerHTML = `<span class="int-field-help mono">${esc(p.id)}</span><div class="int-sheet-foot-right"><button type="button" class="btn small" id="plg-done-btn">${esc(tx("plg.done"))}</button></div>`;
    $("#plg-done-btn").onclick = () => closeIntModal("cancel");
    body.onchange = async (ev) => {
      if (ev.target.id === "plg-keep-cfg") {
        d.keep = !!ev.target.checked;
        return;
      }
      if (ev.target.id === "plg-autostart-chk") {
        const nextVal = !!ev.target.checked;
        d.busy = "autostart";
        renderPluginModal();
        try {
          const res = await api(`/api/super/plugins/${idEnc}/autostart`, { body: { auto_start: nextVal } });
          if (res?.plugin) {
            d.p = res.plugin;
            if (__S.pluginsPayload?.plugins) {
              const i = __S.pluginsPayload.plugins.findIndex((x) => x.id === p.id);
              if (i >= 0) __S.pluginsPayload.plugins[i] = res.plugin;
              renderSidePluginPages();
            }
          }
          toast(tx(nextVal ? "plg.autoStartOnToast" : "plg.autoStartOffToast", "", { name: p.name }));
        } catch (err) {
          toast(err.message || tx("common.loadFailed"), "attn");
        } finally {
          d.busy = "";
          if (isPlgModal("plugin", d)) renderPluginModal();
        }
      }
    };
    body.onclick = async (ev) => {
      const b = ev.target.closest("button");
      if (!b || b.disabled) return;
      if (b.dataset.plgAct) {
        const act = b.dataset.plgAct, s = p.kind === "service";
        d.busy = act; renderPluginModal();
        try {
          const res = await api(`/api/super/plugins/${idEnc}/action`, { body: { action: act } });
          if (res?.plugin) {
            d.p = res.plugin;
            if (__S.pluginsPayload?.plugins) {
              const i = __S.pluginsPayload.plugins.findIndex((x) => x.id === p.id);
              if (i >= 0) __S.pluginsPayload.plugins[i] = res.plugin;
              renderSidePluginPages();
            }
          }
          const tk = { start: s ? "plg.startedToast" : "plg.enabledToast", stop: s ? "plg.stoppedToast" : "plg.disabledToast", restart: "plg.restartedToast", check: "plg.checkedToast" }[act];
          toast(tk ? tx(tk, "", { name: p.name }) : tx("plg.done"));
          await refreshPluginsData(false).catch(() => { if (res?.plugin) repaintIntegrationsGrid(false); });
        } catch (err) { toast(err.message || tx("common.loadFailed"), "attn"); }
        finally { d.busy = ""; if (isPlgModal("plugin", d)) renderPluginModal(); }
      } else if (b.hasAttribute("data-plg-open-forge")) openIntModal(p.id);
      else if (b.id === "plg-ask-del") { d.askDel = true; renderPluginModal(); }
      else if (b.id === "plg-cancel-del") { d.askDel = false; renderPluginModal(); }
      else if (b.id === "plg-check-upd") {
        d.updChk = true; d.upd = null; renderPluginModal();
        try { const res = await api(`/api/super/plugins/${idEnc}/update`, { body: { dry_run: true } }); if (isPlgModal("plugin", d)) d.upd = res; }
        catch (err) { toast(err.message || tx("common.loadFailed"), "attn"); }
        finally { d.updChk = false; if (isPlgModal("plugin", d)) renderPluginModal(); }
      } else if (b.id === "plg-apply-upd" && d.upd?.preview_token) {
        d.updApply = true; renderPluginModal();
        try {
          const res = await api(`/api/super/plugins/${idEnc}/update`, { body: { preview_token: d.upd.preview_token } });
          if (!isPlgModal("plugin", d)) return;
          plgBatchPreviewCache = null;
          d.upd = null; if (res?.plugin) d.p = res.plugin;
          toast(tx("plg.updatedToast", "", { name: p.name, ver: res?.plugin?.version || res?.latest_version || p.version }));
          await refreshPluginsData(true);
        } catch (err) { toast(err.message || tx("common.loadFailed"), "attn"); }
        finally { d.updApply = false; if (isPlgModal("plugin", d)) renderPluginModal(); }
      } else if (b.id === "plg-confirm-del") {
        d.delBusy = true; renderPluginModal();
        try {
          await api(`/api/super/plugins/${idEnc}?keep_config=${d.keep ? "1" : "0"}`, { method: "DELETE" });
          toast(tx(d.keep ? "plg.uninstalledKeepToast" : "plg.uninstalledPurgeToast", "", { name: p.name }));
          await closeIntModal("done");
          await refreshPluginsData(true);
        } catch (err) { d.delBusy = false; toast(err.message || tx("common.loadFailed"), "attn"); if (isPlgModal("plugin", d)) renderPluginModal(); }
      }
    };
  }

  function renderPluginConfigTab(d, p) {
    const body = $("#int-modal-body"), noAuto = 'autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false"';
    body.onclick = null; body.onchange = null;
    if (d.cfgLoad && !d.cfgDone) {
      body.innerHTML = `<div class="plg-panel" role="tabpanel" aria-labelledby="plg-tab-config"><div class="int-modal-loading" role="status"><span class="int-spinner" aria-hidden="true"></span><span>${esc(tx("plg.cfgLoading"))}</span></div></div>`;
      $("#int-modal-foot").innerHTML = `<div class="int-sheet-foot-right"><button type="button" class="btn small" id="plg-cfg-cancel">${esc(tx("common.close"))}</button></div>`;
      $("#plg-cfg-cancel").onclick = () => closeIntModal("cancel");
      return;
    }
    const schema = d.schema || [];
    const fields = schema.map((f) => {
      const fid = "plg-cfg-" + String(f.key).replace(/[^A-Za-z0-9_-]/g, "_"), errId = fid + "-err", helpId = fid + "-help";
      const fe = d.ferr[f.key] || "", descBy = [f.help ? helpId : "", fe ? errId : ""].filter(Boolean).join(" ");
      const req = f.required ? ' <span aria-hidden="true">*</span>' : "";
      const eh = `${fe ? `<p class="plg-field-err" id="${esc(errId)}" role="alert">${esc(fe)}</p>` : ""}${f.help ? `<p class="int-field-help" id="${esc(helpId)}">${esc(f.help)}</p>` : ""}`;
      const a11y = `${f.required ? "required" : ""} ${fe ? 'aria-invalid="true"' : ""} ${descBy ? `aria-describedby="${esc(descBy)}"` : ""}`;
      const wrap = (r, c, h = eh) => `<div class="int-field"><label class="int-field-label" for="${esc(fid)}"><span>${esc(f.label)}${req}</span>${r || ""}</label>${c}${h}</div>`;

      if (f.type === "boolean") return `<div class="int-toggle-row"><div class="tl"><b>${esc(f.label)}</b>${f.help ? `<small id="${esc(helpId)}">${esc(f.help)}</small>` : ""}</div><button type="button" class="switch" role="switch" aria-checked="${d.val[f.key] ? "true" : "false"}" aria-label="${esc(f.label)}" data-plg-bool="${esc(f.key)}"></button></div>`;
      if (f.type === "select") {
        const cur = d.val[f.key] ?? "";
        return wrap("", `<select class="plg-sel-in" id="${esc(fid)}" name="${esc(f.key)}" data-plg-val="${esc(f.key)}" ${a11y}>${(f.options || []).map((o) => `<option value="${esc(o.value)}" ${String(cur) === String(o.value) ? "selected" : ""}>${esc(o.label)}</option>`).join("")}</select>`);
      }
      if (f.type === "number") return wrap(f.min != null && f.max != null ? `<span class="opt tnum">${f.min}–${f.max}</span>` : "", `<input class="tnum" id="${esc(fid)}" name="${esc(f.key)}" type="number" inputmode="decimal" ${f.min != null ? `min="${f.min}"` : ""} ${f.max != null ? `max="${f.max}"` : ""} value="${esc(d.val[f.key] ?? "")}" data-plg-val="${esc(f.key)}" ${a11y}>`);
      if (f.type === "string_list") {
        const preserve = Boolean(f.preserve_trailing_space);
        const arr = Array.isArray(d.val[f.key])
          ? d.val[f.key]
          : (typeof d.val[f.key] === "string" ? normalizePluginStringListValue(d.val[f.key], preserve) : []);
        const chipCls = preserve ? "plg-chip-item has-preserve-space" : "plg-chip-item";
        return wrap(`<span class="opt tnum">${esc(tx("plg.cfgItemsCount", "", { n: arr.length }))}</span>`, `${arr.length ? `<div class="plg-chip-list">${arr.map((item, idx) => `<span class="${chipCls}"${preserve ? ' data-preserve-trailing-space="true"' : ""}><span>${esc(item)}</span><button type="button" aria-label="${esc(tx("plg.cfgChipRmAria", "", { item }))}" data-plg-chip-rm="${esc(f.key)}" data-plg-chip-idx="${idx}">×</button></span>`).join("")}</div>` : ""}<div class="int-input-row"><input class="mono" id="${esc(fid)}" type="text" placeholder="${esc(tx("plg.cfgChipPh"))}" data-plg-chip-in="${esc(f.key)}"${preserve ? ' data-preserve-trailing-space="true"' : ""} ${noAuto} enterkeyhint="done" ${fe ? 'aria-invalid="true"' : ""} ${descBy ? `aria-describedby="${esc(descBy)}"` : ""}><button type="button" class="btn small" data-plg-chip-add="${esc(f.key)}">${esc(tx("plg.cfgChipAdd"))}</button></div>`);
      }
      if (f.type === "secret") {
        const isSet = Boolean(d.secSet[f.key]) && !d.clr.has(f.key), nv = d.sec[f.key] || "", rv = d.rev.has(f.key);
        const hl = [f.help || "", f.env ? tx("plg.cfgSecretEnvHint", "", { env: f.env }) : ""].filter(Boolean).join(" · ");
        return wrap(`<span class="plg-secret-pill${isSet ? "" : " is-empty"}">${esc(tx(isSet ? "plg.cfgSecretSet" : "plg.cfgSecretEmpty"))}</span>`, `<div class="int-input-row"><input id="${esc(fid)}" name="${esc(f.key)}" type="${rv ? "text" : "password"}" value="${esc(nv)}" placeholder="${esc(tx(isSet ? "plg.cfgSecretKeepPh" : "plg.cfgSecretNewPh"))}" data-plg-secret="${esc(f.key)}" autocomplete="new-password" autocorrect="off" autocapitalize="none" spellcheck="false" ${hl ? `aria-describedby="${esc(helpId)}"` : ""}>${nv ? `<button type="button" class="btn ghost small" aria-pressed="${rv ? "true" : "false"}" aria-label="${esc(tx(rv ? "plg.cfgSecretHide" : "plg.cfgSecretShow"))}" data-plg-secret-eye="${esc(f.key)}">${esc(tx(rv ? "plg.hide" : "plg.show"))}</button>` : ""}${isSet ? `<button type="button" class="btn ghost small" data-plg-secret-clear="${esc(f.key)}">${esc(tx("plg.cfgSecretClear"))}</button>` : ""}</div>`, hl ? `<p class="int-field-help" id="${esc(helpId)}">${esc(hl)}</p>` : "");
      }
      return wrap("", `<input class="mono" id="${esc(fid)}" name="${esc(f.key)}" type="text" value="${esc(d.val[f.key] ?? "")}" data-plg-val="${esc(f.key)}" ${noAuto} ${a11y}>`);
    }).join("");

    body.innerHTML = `<div class="plg-panel" role="tabpanel" aria-labelledby="plg-tab-config">${plgAlert(d.cfgErr)}<form class="plg-form" id="plg-config-form" novalidate><section class="int-sec">${fields || `<p class="int-field-help">${esc(tx("plg.cfgEmpty"))}</p>`}</section>${schema.length ? `<section class="int-sec"><p class="int-field-help">${tx("plg.cfgFooterNoteHtml", "", { path: esc(d.cfgPath || p.config_path || "config.json") })}</p></section>` : ""}</form></div>`;
    const willRestart = p.kind === "service" && p.state === "connected" && p.capabilities?.restart;
    $("#int-modal-foot").innerHTML = `<button type="button" class="btn ghost small" id="plg-cfg-cancel">${esc(tx("common.cancel"))}</button><div class="int-sheet-foot-right">${schema.length ? `<button type="submit" form="plg-config-form" class="btn primary small" id="plg-cfg-save" ${d.saving ? "disabled" : ""}>${esc(tx(d.saving ? "common.saving" : (willRestart ? "plg.cfgSaveRestart" : "plg.cfgSave")))}</button>` : ""}</div>`;
    $("#plg-cfg-cancel").onclick = () => closeIntModal("cancel");

    const form = $("#plg-config-form");
    const ensureList = (k) => {
      const fld = schema.find((x) => x.key === k);
      if (!Array.isArray(d.val[k])) {
        d.val[k] = typeof d.val[k] === "string" ? normalizePluginStringListValue(d.val[k], Boolean(fld?.preserve_trailing_space)) : [];
      }
      return d.val[k];
    };
    const addChip = (k) => {
      const fld = schema.find((x) => x.key === k);
      const preserve = Boolean(fld?.preserve_trailing_space);
      const inp = form?.querySelector(`[data-plg-chip-in="${CSS.escape(k)}"]`);
      const v = normalizePluginStringListItem(inp?.value || "", preserve);
      if (!v) return;
      const list = ensureList(k);
      if (!list.includes(v)) list.push(v);
      delete d.ferr[k]; renderPluginModal();
      try { $(`[data-plg-chip-in="${CSS.escape(k)}"]`, intModal)?.focus?.({ preventScroll: true }); } catch {}
    };
    form.onclick = (ev) => {
      const b = ev.target.closest("[data-plg-bool],[data-plg-chip-add],[data-plg-chip-rm],[data-plg-secret-eye],[data-plg-secret-clear]");
      if (!b) return;
      if (b.dataset.plgBool) { d.val[b.dataset.plgBool] = !d.val[b.dataset.plgBool]; renderPluginModal(); }
      else if (b.dataset.plgChipAdd) addChip(b.dataset.plgChipAdd);
      else if (b.dataset.plgChipRm) { ensureList(b.dataset.plgChipRm).splice(Number(b.dataset.plgChipIdx), 1); renderPluginModal(); }
      else if (b.dataset.plgSecretEye) { const k = b.dataset.plgSecretEye; d.rev.has(k) ? d.rev.delete(k) : d.rev.add(k); renderPluginModal(); }
      else if (b.dataset.plgSecretClear) { const k = b.dataset.plgSecretClear; d.clr.add(k); delete d.sec[k]; d.rev.delete(k); renderPluginModal(); toast(tx("plg.cfgSecretWillClear")); }
    };
    form.oninput = (ev) => {
      const inp = ev.target;
      if (inp.dataset.plgVal) {
        const k = inp.dataset.plgVal;
        d.val[k] = inp.value;
        if (d.ferr[k] && !validatePluginField(schema.find((x) => x.key === k), d)) { delete d.ferr[k]; inp.removeAttribute("aria-invalid"); $("#" + inp.id + "-err")?.remove(); }
      } else if (inp.dataset.plgSecret) {
        const k = inp.dataset.plgSecret, had = Boolean(d.sec[k]);
        d.sec[k] = inp.value;
        if (inp.value) d.clr.delete(k);
        if (had !== Boolean(inp.value)) {
          const pos = inp.selectionStart; renderPluginModal();
          const ni = $(`[data-plg-secret="${CSS.escape(k)}"]`, intModal);
          if (ni) { try { ni.focus({ preventScroll: true }); ni.setSelectionRange(pos, pos); } catch {} }
        }
      }
    };
    form.onchange = (ev) => { if (ev.target.dataset.plgVal) d.val[ev.target.dataset.plgVal] = ev.target.value; };
    form.addEventListener("focusout", (ev) => {
      const k = ev.target?.dataset?.plgVal;
      if (!k) return;
      const err = validatePluginField(schema.find((x) => x.key === k), d);
      if ((d.ferr[k] || "") !== err) { err ? (d.ferr[k] = err) : delete d.ferr[k]; renderPluginModal(); }
    });
    form.onkeydown = (ev) => {
      if (ev.target.dataset.plgChipIn && ev.key === "Enter" && !ev.isComposing && ev.keyCode !== 229) { ev.preventDefault(); addChip(ev.target.dataset.plgChipIn); }
    };
    form.onsubmit = async (ev) => {
      ev.preventDefault();
      if (d.saving) return;
      let bad = ""; d.ferr = {};
      for (const f of schema) { const err = validatePluginField(f, d); if (err) { d.ferr[f.key] = err; if (!bad) bad = f.key; } }
      if (bad) { renderPluginModal(); $("#plg-cfg-" + String(bad).replace(/[^A-Za-z0-9_-]/g, "_"))?.focus(); return; }
      const values = {}, secrets = {};
      for (const f of schema) {
        if (f.type === "secret") continue;
        if (f.type === "number") { const s = String(d.val[f.key] ?? "").trim(); if (s !== "") values[f.key] = Number(s); }
        else if (f.type === "string_list") values[f.key] = normalizePluginStringListValue(d.val[f.key], Boolean(f.preserve_trailing_space));
        else values[f.key] = d.val[f.key];
      }
      for (const [k, v] of Object.entries(d.sec)) { if (String(v || "").trim()) secrets[k] = String(v).trim(); }
      d.saving = true; d.cfgErr = ""; renderPluginModal();
      try {
        const r = await api(`/api/super/plugins/${encodeURIComponent(p.id)}/config`, { body: { values, secrets, clear_secrets: Array.from(d.clr), apply_restart: willRestart } });
        if (!isPlgModal("plugin", d)) return;
        if (Array.isArray(r.schema)) d.schema = r.schema;
        d.val = r.values || values; d.secSet = r.secret_set || d.secSet;
        d.sec = {}; d.clr = new Set(); d.rev = new Set();
        if (r.plugin) d.p = r.plugin;
        toast(tx(willRestart ? "plg.cfgSavedRestartToast" : "plg.cfgSavedToast"));
        await refreshPluginsData(false);
      } catch (err) { d.cfgErr = err.message || tx("common.loadFailed"); }
      finally { d.saving = false; if (isPlgModal("plugin", d)) renderPluginModal(); }
    };
  }

  function renderPluginLogsTab(d, p) {
    const body = $("#int-modal-body"), content = d.logLoad && !d.logDone ? tx("plg.logsLoading") : (d.lines.length ? d.lines.join("\n") : tx("plg.logsEmpty"));
    body.innerHTML = `<div class="plg-panel" role="tabpanel" aria-labelledby="plg-tab-logs">${plgAlert(d.logErr)}<div class="plg-log-bar"><div class="plg-log-bar-left"><span>${esc(tx("plg.logsRecent"))}</span><select class="plg-sel-in" id="plg-log-limit" aria-label="${esc(tx("plg.logsLinesAria"))}">${[50, 120, 300].map((n) => `<option value="${n}" ${d.limit === n ? "selected" : ""}>${esc(tx("plg.logsLinesOpt", "", { n }))}</option>`).join("")}</select></div><div class="plg-log-bar-right"><button type="button" class="btn plg-xs${d.wrap ? " is-on" : ""}" id="plg-log-wrap" aria-pressed="${d.wrap ? "true" : "false"}">${esc(tx("plg.logsWrap"))}</button><button type="button" class="btn plg-xs" id="plg-log-copy">${esc(tx("common.copy"))}</button><button type="button" class="btn plg-xs" id="plg-log-refresh" ${d.logLoad ? "disabled" : ""}>${esc(tx("plg.logsRefresh"))}</button></div></div><pre class="plg-log-box${d.wrap ? " is-wrap" : ""}" id="plg-log-pre">${esc(content)}</pre><div class="plg-log-foot"><span class="mono" style="overflow-wrap:anywhere">${esc(d.src || p.log_source || "stdout")}</span><span>${esc(tx(d.trunc ? "plg.logsTruncated" : "plg.logsRedacted"))}</span></div></div>`;
    $("#int-modal-foot").innerHTML = `<span class="int-field-help tnum">${esc(tx("plg.logsCount", "", { n: d.lines.length }))}</span><div class="int-sheet-foot-right"><button type="button" class="btn small" id="plg-log-close">${esc(tx("common.close"))}</button></div>`;
    $("#plg-log-close").onclick = () => closeIntModal("cancel");
    body.onchange = (ev) => { if (ev.target.id === "plg-log-limit") { d.limit = Number(ev.target.value) || 120; loadPluginLogs(d); } };
    body.onclick = async (ev) => {
      const id = ev.target.closest("button")?.id;
      if (id === "plg-log-wrap") { d.wrap = !d.wrap; renderPluginModal(); }
      else if (id === "plg-log-copy") { const ok = await copyText($("#plg-log-pre")?.textContent || ""); toast(tx(ok ? "plg.logsCopied" : "common.copyFailed"), ok ? "ok" : "attn"); }
      else if (id === "plg-log-refresh") { await loadPluginLogs(d); if (!d.logErr) toast(tx("plg.logsRefreshed")); }
    };
  }

  function openPluginInstallModal() {
    if (!intModal) return;
    resetIntModalChrome();
    intModal.setAttribute("data-modal-kind", "plugin-install");
    const tabsEl = $("#int-modal-tabs");
    if (tabsEl) { tabsEl.hidden = true; tabsEl.innerHTML = ""; }
    __S.intModalKind = "plugin-install";
    __S.intModalDraft = { step: 1, source: "", ref: "", sel: new Set() };
    renderPluginInstallModal();
    if (!intModal.open) intModal.showModal();
    $("#int-modal-body").scrollTop = 0;
    try { $("#plg-inst-source")?.focus?.({ preventScroll: true }); } catch {}
  }

  function renderPluginInstallModal(focusHeading = false) {
    if (!intModal || !__S.intModalDraft || __S.intModalKind !== "plugin-install") return;
    const d = __S.intModalDraft, body = $("#int-modal-body"), noAuto = 'autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false"';
    const keepScroll = !focusHeading && intModal.open ? body.scrollTop : 0;
    body.onclick = null; body.onchange = null;
    $("#int-modal-icon").innerHTML = INT_ICONS.download;
    $("#int-modal-state").innerHTML = "";
    if (d.step === 1) {
      $("#int-modal-title").textContent = tx("plg.instTitle1");
      $("#int-modal-sub").textContent = tx("plg.instSub1");
      body.innerHTML = `${plgAlert(d.perr)}<form class="plg-form" id="plg-inst-form" novalidate><div class="int-field"><label class="int-field-label" for="plg-inst-source"><span>${esc(tx("plg.instSourceLabel"))}</span><span class="opt">${esc(tx("plg.instSourceOpt"))}</span></label><input class="mono" id="plg-inst-source" name="source" type="text" required value="${esc(d.source)}" placeholder="${esc(tx("plg.instSourcePh"))}" ${noAuto} enterkeyhint="next" ${d.serr ? 'aria-invalid="true" aria-describedby="plg-inst-source-err"' : ""}>${d.serr ? `<p class="plg-field-err" id="plg-inst-source-err" role="alert">${esc(d.serr)}</p>` : ""}</div><div class="int-field"><label class="int-field-label" for="plg-inst-ref"><span>${esc(tx("plg.instRefLabel"))}</span><span class="opt">${esc(tx("common.optional"))}</span></label><input class="mono" id="plg-inst-ref" name="ref" type="text" value="${esc(d.ref)}" placeholder="${esc(tx("plg.instRefPh"))}" ${noAuto} enterkeyhint="done"></div><div class="plg-trust-banner">${tx("plg.instBoundaryHtml")}</div></form>`;
      $("#int-modal-foot").innerHTML = `<button type="button" class="btn ghost small" id="plg-inst-cancel">${esc(tx("common.cancel"))}</button><div class="int-sheet-foot-right"><button type="submit" form="plg-inst-form" class="btn primary small" id="plg-inst-preview-btn" ${d.pbusy ? "disabled" : ""}>${esc(tx(d.pbusy ? "plg.instPreviewing" : "plg.instPreviewBtn"))}</button></div>`;
      $("#plg-inst-cancel").onclick = () => closeIntModal("cancel");
      const form = $("#plg-inst-form");
      form.oninput = (ev) => {
        if (ev.target.id === "plg-inst-source") { d.source = ev.target.value; if (d.serr) { d.serr = ""; ev.target.removeAttribute("aria-invalid"); $("#plg-inst-source-err")?.remove(); } }
        else if (ev.target.id === "plg-inst-ref") d.ref = ev.target.value;
      };
      form.onsubmit = async (ev) => {
        ev.preventDefault();
        if (d.pbusy) return;
        const src = String(d.source || "").trim();
        if (!src || /^(?:http:\/\/|file:\/\/|ext::|ftp:\/\/|git:\/\/|-)/i.test(src)) {
          d.serr = tx(!src ? "plg.instSourceErr" : "plg.instSourceProtoErr");
          renderPluginInstallModal(); $("#plg-inst-source")?.focus(); return;
        }
        d.pbusy = true; d.perr = ""; d.serr = ""; renderPluginInstallModal();
        try {
          const res = await api("/api/super/plugins/install/preview", { body: { source: src, ref: String(d.ref || "").trim() } });
          if (!isPlgModal("plugin-install", d)) return;
          d.pv = res; d.sel = new Set((res.plugins || []).map((x) => x.id)); d.step = 2; d.pbusy = false;
          renderPluginInstallModal(true); body.scrollTop = 0;
        } catch (err) {
          if (!isPlgModal("plugin-install", d)) return;
          d.pbusy = false; d.perr = err.message || tx("common.loadFailed"); renderPluginInstallModal();
        }
      };
    } else {
      const pv = d.pv || { source_type: "local", commit: "", plugins: [] }, items = Array.isArray(pv.plugins) ? pv.plugins : [], multi = items.length > 1;
      $("#int-modal-title").textContent = tx("plg.instTitle2");
      $("#int-modal-sub").textContent = tx("plg.instSub2", "", {
        type: pluginSourceTypeLabel(pv.source_type),
        commit: pv.resolved_ref && pv.commit ? `${pv.resolved_ref} @ ${pv.commit}` : (pv.commit || pv.resolved_ref || "-"),
      });
      const cards = items.map((item) => {
        const ce = Object.entries(item.commands || {});
        const rows = ce.length ? ce.map(([k, argv]) => `<div class="plg-cmd-row"><span>${esc(k)}</span><code>${esc((Array.isArray(argv) ? argv : []).join(" "))}</code></div>`).join("") : `<p class="int-field-help">${esc(tx("plg.instNoCmds"))}</p>`;
        return `<div class="plg-audit-card"><div class="plg-audit-head">${multi ? `<input type="checkbox" data-plg-inst-pick="${esc(item.id)}" ${d.sel.has(item.id) ? "checked" : ""} aria-label="${esc(tx("plg.instPickAria", "", { name: item.name }))}">` : ""}<div style="min-width:0;flex:1"><div class="plg-audit-title"><span>${esc(item.name)}</span><span class="int-kind-tag">${esc(pluginKindLabel(item.kind))}</span><span class="int-sub-txt mono" style="font-weight:400">${esc(plgVer(item.version))}</span>${item.already_installed ? `<span class="int-kind-tag is-warn">${esc(tx("plg.instUpgradeBadge"))}</span>` : ""}</div><p class="plg-audit-desc">${esc(item.description || "")}</p><p class="int-field-help mono" style="margin-top:4px">${esc(tx("plg.instTargetDir", "", { dir: item.target_dir }))}</p></div></div><div class="plg-cmd-audit" aria-label="${esc(tx("plg.instCmdAuditAria"))}">${rows}</div></div>`;
      }).join("");
      body.innerHTML = `${plgAlert(d.perr)}${cards}<div class="plg-trust-banner">${tx("plg.instTrustHtml")}</div>`;
      const n = d.sel.size;
      const lbl = d.ibusy ? tx("plg.instInstalling") : (multi ? tx("plg.instConfirmBtnN", "", { n }) : tx("plg.instConfirmBtn"));
      $("#int-modal-foot").innerHTML = `<button type="button" class="btn ghost small" id="plg-inst-back" ${d.ibusy ? "disabled" : ""}>${esc(tx("plg.instBackBtn"))}</button><div class="int-sheet-foot-right"><button type="button" class="btn primary small" id="plg-inst-confirm" ${!n || d.ibusy ? "disabled" : ""}>${esc(lbl)}</button></div>`;
      $("#plg-inst-back").onclick = () => { d.step = 1; d.perr = ""; renderPluginInstallModal(true); body.scrollTop = 0; };
      body.onchange = (ev) => { const id = ev.target.dataset.plgInstPick; if (id) { ev.target.checked ? d.sel.add(id) : d.sel.delete(id); renderPluginInstallModal(); } };
      $("#plg-inst-confirm").onclick = async () => {
        if (d.ibusy || !d.sel.size || !pv.preview_token) return;
        d.ibusy = true; d.perr = ""; renderPluginInstallModal();
        try {
          const res = await api("/api/super/plugins/install", { body: { preview_token: pv.preview_token, selected_ids: Array.from(d.sel) } });
          const names = (res?.plugins || []).map((x) => x.name).join(", ") || Array.from(d.sel).join(", ");
          toast(tx("plg.instDoneToast", "", { names }));
          await closeIntModal("done");
          await refreshPluginsData(true);
        } catch (err) {
          if (!isPlgModal("plugin-install", d)) return;
          d.ibusy = false; d.perr = err.message || tx("common.loadFailed"); renderPluginInstallModal();
        }
      };
    }
    body.scrollTop = keepScroll;
    if (focusHeading) { try { $("#int-modal-title")?.focus?.({ preventScroll: true }); } catch {} }
  }

  function syncPluginTopBarActionsDOM() {
    if (__S.view !== "auto" || __S.autoTab !== "integrations") return;
    const acts = $("#auto-body")?.querySelector?.("#int-intro-acts");
    if (acts) acts.innerHTML = pluginTopBarActionsHTML(__S.pluginsPayload, !__S.pluginsPayload && !!__S.pluginsFetchPromise);
  }

  async function togglePluginSafeAutoUpdate(btn) {
    if (plgAutoUpdateSaving) return;
    const prev = pluginSafeAutoUpdateEnabled();
    const next = !prev;
    plgAutoUpdateSaving = true;
    if (btn) {
      btn.disabled = true;
      gmSw(btn, next, 1);
    }
    try {
      const res = await patchHubSettings({ plugin_safe_auto_update: next });
      const saved = res?.settings && typeof res.settings.plugin_safe_auto_update === "boolean"
        ? res.settings.plugin_safe_auto_update
        : next;
      if (res) cacheSettingsData(res, true);
      if (__S.pluginsPayload && typeof __S.pluginsPayload === "object") {
        __S.pluginsPayload = {
          ...__S.pluginsPayload,
          safe_auto_update: saved,
          summary: __S.pluginsPayload.summary ? { ...__S.pluginsPayload.summary, safe_auto_update: saved } : __S.pluginsPayload.summary,
        };
        if (autoCache.integrations) autoCache.integrations = { ...autoCache.integrations, pluginsData: __S.pluginsPayload };
      }
      if (__S.sup?.plugins_summary && typeof __S.sup.plugins_summary === "object") {
        __S.sup.plugins_summary.safe_auto_update = saved;
      }
      if (btn) btn.setAttribute("aria-checked", saved ? "true" : "false");
      toast(saved
        ? tx("plg.safeAutoUpdateOnToast", "已开启安全补丁自动更新（仅无权限或命令变更且空闲时生效）")
        : tx("plg.safeAutoUpdateOffToast", "已关闭安全补丁自动更新"));
    } catch (err) {
      if (btn) gmSw(btn, prev, 0);
      toast(err.message || tx("common.saveFailed", "保存失败"), "attn");
    } finally {
      plgAutoUpdateSaving = false;
      if (btn) btn.disabled = false;
      const body = $("#auto-body");
      if (body && __S.view === "auto" && __S.autoTab === "integrations") {
        patchLocalPluginsSection(body, __S.pluginsPayload, !__S.pluginsPayload && !!__S.pluginsFetchPromise);
      }
    }
  }

  async function checkAllPluginUpdates() {
    if (plgBatchChecking) return;
    plgBatchChecking = true;
    syncPluginTopBarActionsDOM();
    try {
      const res = await api("/api/super/plugins/update", { body: { dry_run: true } });
      plgBatchPreviewCache = { resp: res, at: Date.now() };
      await refreshPluginsData(false).catch(() => {});
      const avail = Number(res?.summary?.update_available) || 0;
      const failed = (Number(res?.summary?.failed) || 0) + (Array.isArray(res?.errors) ? res.errors.length : 0);
      if (avail > 0) {
        toast(tx("plg.checkAllFoundToast", "发现 {n} 个插件可更新", { n: avail }));
      } else if (failed > 0) {
        toast(tx("plg.checkAllPartialErrToast", "检查完成：暂无更新，{failed} 项检查失败", { failed }), "attn");
      } else {
        toast(tx("plg.checkAllUpToDateToast", "所有已托管插件均为最新版本"));
      }
    } catch (err) {
      toast(err.message || tx("common.loadFailed"), "attn");
    } finally {
      plgBatchChecking = false;
      syncPluginTopBarActionsDOM();
    }
  }

  async function fetchBatchUpdatePreview(d, forceFresh = false) {
    if (!d) return;
    const cached = !forceFresh && plgBatchPreviewCache && (Date.now() - plgBatchPreviewCache.at < 150000) ? plgBatchPreviewCache.resp : null;
    if (cached && cached.preview_token && (Number(cached.summary?.update_available) || 0) > 0) {
      d.pv = cached;
      d.sel = new Set((cached.items || []).filter((x) => x.status === "update_available").map((x) => x.id));
      d.loading = false;
      d.err = "";
      renderPluginBatchUpdateModal(true);
      return;
    }
    d.loading = true;
    d.err = "";
    d.result = null;
    renderPluginBatchUpdateModal();
    try {
      const res = await api("/api/super/plugins/update", { body: { dry_run: true } });
      plgBatchPreviewCache = { resp: res, at: Date.now() };
      if (!isPlgModal("plugin-update-all", d)) return;
      d.pv = res;
      d.sel = new Set((res.items || []).filter((x) => x.status === "update_available").map((x) => x.id));
      d.loading = false;
      renderPluginBatchUpdateModal(true);
      refreshPluginsData(false).catch(() => {});
    } catch (err) {
      if (!isPlgModal("plugin-update-all", d)) return;
      d.loading = false;
      d.err = err.message || tx("common.loadFailed");
      renderPluginBatchUpdateModal();
    }
  }

  function openPluginBatchUpdateModal() {
    if (!intModal) return;
    resetIntModalChrome();
    intModal.setAttribute("data-modal-kind", "plugin-update-all");
    const tabsEl = $("#int-modal-tabs");
    if (tabsEl) { tabsEl.hidden = true; tabsEl.innerHTML = ""; }
    __S.intModalKind = "plugin-update-all";
    __S.intModalDraft = { loading: true, applying: false, pv: null, result: null, err: "", sel: new Set() };
    renderPluginBatchUpdateModal();
    if (!intModal.open) intModal.showModal();
    $("#int-modal-body").scrollTop = 0;
    fetchBatchUpdatePreview(__S.intModalDraft, false);
  }

  function renderPluginBatchUpdateModal(focusHeading = false) {
    if (!intModal || !__S.intModalDraft || __S.intModalKind !== "plugin-update-all") return;
    const d = __S.intModalDraft, body = $("#int-modal-body");
    const keepScroll = !focusHeading && intModal.open ? body.scrollTop : 0;
    body.onclick = null; body.onchange = null;
    $("#int-modal-icon").innerHTML = INT_ICONS.arrowUp;
    $("#int-modal-state").innerHTML = "";
    $("#int-modal-title").textContent = tx("plg.batchTitle", "更新本地插件");

    if (d.loading) {
      $("#int-modal-sub").textContent = tx("plg.batchSubLoading", "只读预检上游清单与差异，不执行任何脚本…");
      body.innerHTML = `<div class="int-modal-loading" aria-busy="true"><span class="int-spinner" aria-hidden="true"></span><span>${esc(tx("plg.batchLoading", "正在只读预检各插件更新与权限差异…"))}</span></div>`;
      $("#int-modal-foot").innerHTML = `<button type="button" class="btn ghost small" id="plg-upd-cancel">${esc(tx("common.cancel"))}</button>`;
      $("#plg-upd-cancel").onclick = () => closeIntModal("cancel");
      return;
    }

    if (d.result) {
      const r = d.result;
      const rItems = Array.isArray(r.items) ? r.items : [];
      const updatedItems = rItems.filter((x) => x.status === "updated");
      const failedItems = rItems.filter((x) => x.status === "failed");
      $("#int-modal-sub").textContent = tx("plg.batchSubDone", "已更新 {updated} 项 · {failed} 项失败", { updated: updatedItems.length, failed: failedItems.length });
      const cards = [...updatedItems, ...failedItems].map((it) => {
        const ok = it.status === "updated";
        return `<div class="plg-audit-card"><div class="plg-audit-head"><div style="min-width:0;flex:1"><div class="plg-audit-title"><span>${esc(it.name || it.id)}</span><span class="plg-upd-result-badge ${ok ? "is-ok" : "is-err"}">${esc(tx(ok ? "plg.batchUpdatedBadge" : "plg.batchFailedBadge", ok ? "已更新" : "失败"))}</span><span class="plg-upd-ver-delta">${esc(formatPluginVersionDelta(it.current_version, it.latest_version, it.current_commit, it.latest_commit))}</span></div>${!ok && it.error ? `<p class="plg-field-err" role="alert">${esc(it.error)}</p>` : ""}</div></div></div>`;
      }).join("");
      const warn = failedItems.length
        ? `<div class="int-modal-alert" role="alert"><span class="sdot error" aria-hidden="true"></span><div><strong>${esc(tx("plg.batchResultFailedTitle", "以下插件更新失败（已保留原有版本回滚保护）："))}</strong></div></div>`
        : "";
      body.innerHTML = `${warn}${cards}`;
      $("#int-modal-foot").innerHTML = `<div class="int-sheet-foot-right" style="margin-left:auto"><button type="button" class="btn primary small" id="plg-upd-close">${esc(tx("plg.done"))}</button></div>`;
      $("#plg-upd-close").onclick = () => closeIntModal("done");
      body.scrollTop = keepScroll;
      if (focusHeading) { try { $("#int-modal-title")?.focus?.({ preventScroll: true }); } catch {} }
      return;
    }

    const pv = d.pv || { items: [], errors: [], summary: {} };
    const items = Array.isArray(pv.items) ? pv.items : [];
    const pending = items.filter((x) => x.status === "update_available");
    const failed = items.filter((x) => x.status === "failed");
    const upToDate = items.filter((x) => x.status === "up_to_date").length;
    const skipped = items.filter((x) => x.status === "skipped").length;
    const otherCount = skipped + failed.length;
    $("#int-modal-sub").textContent = otherCount > 0
      ? tx("plg.batchSubSummaryMore", "发现 {avail} 项可更新 · {up} 项已是最新 · {other} 项跳过/失败", { avail: pending.length, up: upToDate, other: otherCount })
      : tx("plg.batchSubSummary", "发现 {avail} 项可更新 · {up} 项已是最新", { avail: pending.length, up: upToDate });

    const selectedPending = pending.filter((x) => d.sel.has(x.id));
    const hasRiskySelected = selectedPending.some((x) => !!(x.diff?.requires_confirmation || x.manifest?.diff?.requires_confirmation));

    const warnBanner = hasRiskySelected
      ? `<div class="plg-diff-warn-banner"><span class="plg-diff-warn-icon" aria-hidden="true">!</span><span>${esc(tx("plg.batchConfirmWarn", "以下更新包含命令、权限或外部链接变更，请逐项核对差异后再手动确认。"))}</span></div>`
      : "";

    const pendingCards = pending.map((it) => {
      const diff = it.diff || it.manifest?.diff || null;
      const diffHTML = pluginDiffListHTML(diff);
      const pickId = "plg-upd-pick-" + String(it.id).replace(/[^A-Za-z0-9_-]/g, "_");
      const srcHint = [it.source || "", it.ref || ""].filter(Boolean).join(" · ");
      const compatWarn = it.manifest?.compat && it.manifest.compat.compatible === false
        ? `<p class="plg-field-err">${esc(tx("plg.batchCompatWarn", "兼容性提示：目标版本可能不满足当前环境前置条件，请谨慎更新。"))}</p>`
        : "";
      return `<div class="plg-audit-card"><div class="plg-audit-head"><input type="checkbox" id="${esc(pickId)}" data-plg-upd-pick="${esc(it.id)}" ${d.sel.has(it.id) ? "checked" : ""} ${d.applying ? "disabled" : ""} aria-label="${esc(tx("plg.batchPickAria", "选择更新 {name}", { name: it.name || it.id }))}"><div style="min-width:0;flex:1"><div class="plg-audit-title"><label class="plg-upd-pick-label" for="${esc(pickId)}"><span>${esc(it.name || it.id)}</span></label>${it.kind ? `<span class="int-kind-tag">${esc(pluginKindLabel(it.kind))}</span>` : ""}<span class="plg-upd-ver-delta">${esc(formatPluginVersionDelta(it.current_version, it.latest_version, it.current_commit, it.latest_commit))}</span></div>${srcHint ? `<p class="int-field-help mono" style="margin-top:3px;overflow-wrap:anywhere">${esc(srcHint)}</p>` : ""}${compatWarn}</div></div>${diffHTML || `<p class="plg-upd-quiet-note">${esc(tx("plg.batchNoRiskyDiff", "仅版本或代码更新，未变更声明命令、权限或外部链接。"))}</p>`}</div>`;
    }).join("");

    const failAlert = failed.length
      ? `<div class="int-modal-alert" role="alert"><span class="sdot error" aria-hidden="true"></span><div><strong>${esc(tx("plg.batchFailedTitle", "以下插件检查失败（其余插件可正常更新）："))}</strong><ul>${failed.map((x) => `<li><code class="mono">${esc(x.id)}</code> — ${esc(x.error || "")}</li>`).join("")}</ul></div></div>`
      : "";
    const emptyNote = !pending.length && !d.err
      ? `<p class="int-field-help">${esc(tx("plg.batchEmpty", "当前所有已托管插件均为最新版本。"))}</p>`
      : "";
    const skipNote = (upToDate > 0 || skipped > 0) && pending.length > 0
      ? `<p class="plg-upd-quiet-note">${esc(tx("plg.batchSkippedNote", "另有 {up} 项已是最新，{skip} 项未记录来源已跳过。", { up: upToDate, skip: skipped }))}</p>`
      : "";

    body.innerHTML = `${plgAlert(d.err)}${warnBanner}${pendingCards}${emptyNote}${failAlert}${skipNote}`;

    const n = selectedPending.length;
    const confirmLbl = d.applying
      ? tx("plg.updating", "更新中…")
      : (hasRiskySelected
        ? tx("plg.batchConfirmRiskBtnN", "接受变更并更新 ({n})", { n })
        : tx("plg.batchConfirmBtnN", "确认更新 ({n})", { n }));
    const rightBtns = pending.length && pv.preview_token
      ? `<button type="button" class="btn ghost small" id="plg-upd-recheck" ${d.applying ? "disabled" : ""}>${esc(tx("plg.batchRecheck", "重新预检"))}</button><button type="button" class="btn primary small" id="plg-upd-confirm" ${!n || d.applying ? "disabled" : ""}>${esc(confirmLbl)}</button>`
      : `<button type="button" class="btn small" id="plg-upd-recheck">${esc(tx("plg.batchRecheck", "重新预检"))}</button>`;
    $("#int-modal-foot").innerHTML = `<button type="button" class="btn ghost small" id="plg-upd-cancel" ${d.applying ? "disabled" : ""}>${esc(tx("common.cancel"))}</button><div class="int-sheet-foot-right">${rightBtns}</div>`;

    $("#plg-upd-cancel").onclick = () => closeIntModal("cancel");
    $("#plg-upd-recheck").onclick = () => fetchBatchUpdatePreview(d, true);
    body.onchange = (ev) => {
      const id = ev.target?.dataset?.plgUpdPick;
      if (!id) return;
      ev.target.checked ? d.sel.add(id) : d.sel.delete(id);
      renderPluginBatchUpdateModal();
    };
    const confirmBtn = $("#plg-upd-confirm");
    if (confirmBtn) {
      confirmBtn.onclick = async () => {
        if (d.applying || !n || !pv.preview_token) return;
        d.applying = true;
        d.err = "";
        renderPluginBatchUpdateModal();
        try {
          const res = await api("/api/super/plugins/update", {
            body: { preview_token: pv.preview_token, selected_ids: Array.from(d.sel) },
          });
          plgBatchPreviewCache = null;
          if (!isPlgModal("plugin-update-all", d)) return;
          d.applying = false;
          const okCount = Number(res?.summary?.updated) || 0;
          const failCount = Number(res?.summary?.failed) || 0;
          if (failCount > 0) {
            d.result = res;
            toast(tx("plg.batchPartialToast", "已更新 {ok} 个插件，{fail} 个失败", { ok: okCount, fail: failCount }), "attn");
            renderPluginBatchUpdateModal(true);
            refreshPluginsData(true).catch(() => {});
          } else {
            toast(tx("plg.batchDoneToast", "已更新 {n} 个本地插件", { n: okCount || n }));
            await closeIntModal("done");
            await refreshPluginsData(true);
          }
        } catch (err) {
          plgBatchPreviewCache = null;
          if (!isPlgModal("plugin-update-all", d)) return;
          d.applying = false;
          d.err = err.message || tx("common.loadFailed");
          renderPluginBatchUpdateModal();
        }
      };
    }
    body.scrollTop = keepScroll;
    if (focusHeading) { try { $("#int-modal-title")?.focus?.({ preventScroll: true }); } catch {} }
  }
