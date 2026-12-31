  // ───────────────────────────── devices: what the page keeps of the panel (11p-devices-panel.js, /app-panels.js), and updates
  let devTimer;
  let devAddr = store.get("pairAddr", "");
  let pairing = { browser: null, machine: null }; // {code, expires}
  let devPayload = null; // last /api/devices payload, for rename cell defaults
  let devHubAddOpen = false;

  const devRename = { key: "", draft: "", busy: false, timer: 0 };

  async function newCode(kind) {
    const r = await api("/api/pair/new", { body: { kind } });
    pairing[kind] = { code: r.code, expires: new Date(r.expires).getTime() };
    return r;
  }

  let devOpenSeq = 0;
  function renderDevicesStub(err = "") {
    const body = $("#devices-body");
    if (!body) return;
    body.innerHTML = err
      ? `<div class="card set-sec"><p class="panel-intro">${esc(err)}</p><button type="button" class="btn small" data-act="retry-devices-panel">${esc(tx("common.retry", "重试"))}</button></div>`
      : `<p class="panel-intro">${esc(tx("common.loading", "读取中…"))}</p>`;
    body.querySelector?.('[data-act="retry-devices-panel"]')?.addEventListener("click", () => openDevices());
  }
  function openDevices(restore = null) {
    const apiObj = mountAppPanelsIfRegistered();
    if (apiObj) return apiObj.openDevices(restore);
    const seq = ++devOpenSeq;
    renderDevicesStub();
    ensureAppPanelsLoaded().then((loaded) => {
      if (seq === devOpenSeq && view === "devices") loaded.openDevices(restore);
    }).catch((err) => {
      if (seq !== devOpenSeq || view !== "devices") return;
      const msg = lazyFailText(err, tx("common.panelLoadFailed", "面板组件加载失败，请重试"));
      toast(msg, "attn");
      renderDevicesStub(msg);
    });
  }
  function loadDevices(...args) { return _panelsApi?.loadDevices(...args); }
  function disconnectDevAgentsObserver() { return _panelsApi?.disconnectDevAgentsObserver(); }
  function syncDeviceUpdateButtons() { return _panelsApi?.syncDeviceUpdateButtons(); }
  function reconcilePairKind(kind) { return ensureAppPanelsLoaded().then((loaded) => loaded.reconcilePairKind(kind)); }
  // Only vX.Y.Z releases take auto/web updates; dev, dev-<sha> and the
  // historical v0.0.1 tag are source builds.
  const isRelease = (v) => v !== "v0.0.1" && /^v\d+\.\d+\.\d+$/.test(v || "");
  const isOld = (have, latest) => {
    const p = (v) => isRelease(v) ? v.slice(1).split(".").map(Number) : null;
    const a = p(have), b = p(latest);
    if (!a || !b) return false;
    for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] < b[i];
    return false;
  };
  const UPDATE_REQUEST_TIMEOUT_MS = 185_000;
  const getUpdateReqOpts = () => ({
    body: {},
    timeout: UPDATE_REQUEST_TIMEOUT_MS,
    timeoutMessage: tx("upd.timeout", "更新请求超时（可能下载较慢或网络卡顿），请检查网络后重试或刷新查看版本"),
    networkMessage: tx("upd.network", "连接中断，请检查网络或稍候刷新查看是否已更新"),
  });
  const UPDATE_REQ_OPTS = new Proxy({}, { get(_t, p) { return getUpdateReqOpts()[p]; } });
  const cleanUpdateError = (err) => String(err?.message || tx("upd.failed", "更新失败")).replace(/^(?:更新失败[：:]|Update failed:)\s*/i, "").trim() || tx("upd.failed", "更新失败");
  let versionInfo = { version: "", latest: "", outdated: [], machines: [], pending_update: null, update_error: null, auto_update: true };
  let devAutoUpdate = true;
  let versionRetryT = null, versionRetries = 0;
  let versionCheckInFlight = null;
  let lastVersionCheckAt = 0;
  let queuedUpdatePollT = null;
  let hubRestartWaitInFlight = false;
  let lastNotifiedUpdateErrAt = "";
  const updateFlow = {
    busy: false, phase: "idle", scope: "", targetVersion: "",
    total: 0, index: 0, currentId: null, currentName: "", failedId: "", failedMachine: "", error: "",
    errors: new Map(),
    pending: null,
    canceling: false,
  };
  function hubUpdatePhase() {
    return updateFlow.phase;
  }
  function stopQueuedUpdatePoll() {
    if (queuedUpdatePollT) {
      clearInterval(queuedUpdatePollT);
      queuedUpdatePollT = null;
    }
  }
  function startQueuedUpdatePoll() {
    if (queuedUpdatePollT) return;
    queuedUpdatePollT = setInterval(() => {
      if (updateFlow.phase !== "queued") {
        stopQueuedUpdatePoll();
        return;
      }
      if (!document.hidden && !isLoginVisible()) checkUpdates();
    }, 2500);
  }
  function updateQueuedLabel() {
    return tx("upd.background", "后台更新");
  }
  function canApplyQueuedAutoUpdate() {
    const pu = updateFlow.pending;
    // Older Hubs still hold automatic updates behind a normal Router turn.
    return updateFlow.phase === "queued" && pu?.source === "auto" && !updateFlow.canceling &&
      (pu.reason === "router_turn" || pu.reason === "router_blocked") &&
      !sup.router?.handover && sup.router?.status !== "dreaming";
  }
  function updateQueuedSubLabel(pu) {
    if (pu?.download_state === "ready") return tx("upd.queuedSubReady", "已就绪");
    if (pu?.download_state === "downloading") return tx("upd.queuedSubDownloading", "下载中");
    return "";
  }
  function updateQueuedNoteText(pu, fallbackVer) {
    const ver = pu?.version || fallbackVer || versionInfo.latest || tx("upd.newVersion", "新版本");
    const preparation = pu?.download_state === "ready"
      ? tx("upd.backgroundReady", "{ver} 已就绪。", { ver })
      : tx("upd.backgroundDownload", "正在后台准备 {ver}。", { ver });
    if (pu?.reason === "dream") return preparation + tx("upd.afterDream", "记忆整理完成后自动更新。");
    if (pu?.reason === "handover") return preparation + tx("upd.afterHandover", "会话交接完成后自动更新。");
    return preparation;
  }
  function resetUpdateFlow(keepErrors = false) {
    stopQueuedUpdatePoll();
    updateFlow.busy = false; updateFlow.phase = "idle"; updateFlow.scope = "";
    updateFlow.targetVersion = ""; updateFlow.total = 0; updateFlow.index = 0;
    updateFlow.currentId = null; updateFlow.currentName = "";
    updateFlow.failedId = ""; updateFlow.failedMachine = ""; updateFlow.error = "";
    updateFlow.pending = null; updateFlow.canceling = false;
    if (!keepErrors) updateFlow.errors.clear();
  }
  function syncPendingUpdateFromServer(pu, updateErr = undefined, opts = {}) {
    if (typeof updateFlow === "undefined") return;
    const prev = updateFlow.pending;
    const prevKey = prev
      ? `${prev.state || ""}:${prev.version || ""}:${prev.reason || ""}:${prev.download_state || ""}:${prev.source || ""}`
      : "";
    const nextKey = pu && pu.version
      ? `${pu.state || ""}:${pu.version || ""}:${pu.reason || ""}:${pu.download_state || ""}:${pu.source || ""}`
      : "";
    versionInfo.pending_update = pu && pu.version ? pu : null;
    if (updateErr !== undefined) versionInfo.update_error = updateErr || null;

    if (pu && pu.version) {
      if (updateFlow.phase === "restarting" && pu.state !== "restarting" && !opts.allowRequeue) return;
      updateFlow.pending = { ...pu };
      if (pu.state === "restarting") {
        stopQueuedUpdatePoll();
        updateFlow.busy = true;
        updateFlow.phase = "restarting";
        updateFlow.currentId = "";
        updateFlow.currentName = updateFlow.currentName || "hub";
        updateFlow.targetVersion = pu.version || updateFlow.targetVersion || versionInfo.latest;
        updateFlow.canceling = false;
        updateFlow.errors.delete("");
        renderUpdateEntry();
        if (!hubRestartWaitInFlight) {
          void waitForHubRestartAndReload(updateFlow.targetVersion, pu.source);
        }
        return;
      }
      // Do not clobber an active remote-node upgrade while a hub update is queued.
      const updatingRemote = updateFlow.busy && updateFlow.phase === "updating" && updateFlow.currentId && updateFlow.currentId !== "";
      if (!updatingRemote) {
        const hadRow = view === "devices" && !!$("#devices-body")?.querySelector?.('[data-update=""]');
        updateFlow.busy = true;
        updateFlow.phase = "queued";
        updateFlow.currentId = "";
        updateFlow.currentName = updateFlow.currentName || "hub";
        updateFlow.targetVersion = pu.version || updateFlow.targetVersion || versionInfo.latest;
        updateFlow.errors.delete("");
        startQueuedUpdatePoll();
        if (prevKey !== nextKey) {
          renderUpdateEntry();
          if (view === "devices" && !hadRow) loadDevices();
        }
      }
      return;
    }

    // Server reports no pending update.
    const wasQueued = updateFlow.phase === "queued";
    if (wasQueued && (!updateErr || prev?.source === "auto")) {
      if (hubVersionReached(opts.version, updateFlow.targetVersion)) {
        finishHubUpdate(opts.version, opts.build, prev?.source);
        return;
      }
      if (opts.fromSSE) {
        // The final update event can be overtaken by the reconnect snapshot.
        // Ask the new listener for its version before discarding the target.
        void checkUpdates();
        return;
      }
    }
    updateFlow.pending = null;
    updateFlow.canceling = false;
    stopQueuedUpdatePoll();
    if (wasQueued || (updateFlow.phase === "restarting" && updateErr?.version === updateFlow.targetVersion)) {
      const errObj = prev?.source === "auto" ? null : updateErr || versionInfo.update_error;
      if (errObj && errObj.error) {
        const msg = cleanUpdateError({ message: errObj.error });
        updateFlow.busy = false;
        updateFlow.phase = "failed";
        updateFlow.failedId = "";
        updateFlow.failedMachine = "hub";
        updateFlow.error = msg;
        updateFlow.errors.set("", msg);
        const errAt = String(errObj.at || errObj.error);
        if (errAt !== lastNotifiedUpdateErrAt) {
          lastNotifiedUpdateErrAt = errAt;
          toast(tx("upd.machineFailed", "更新 {name} 失败：{msg}", { name: "hub", msg }), "attn");
        }
      } else {
        resetUpdateFlow(true);
      }
      renderUpdateEntry();
      if (view === "devices") loadDevices();
    } else if (!opts.fromSSE && prevKey !== nextKey) {
      renderUpdateEntry();
    }
  }
  async function cancelQueuedUpdate() {
    if (updateFlow.canceling || updateFlow.phase !== "queued") return;
    updateFlow.canceling = true;
    renderUpdateEntry();
    try {
      await api("/api/update/cancel", { method: "POST", body: {} });
      resetUpdateFlow(true);
      versionInfo.pending_update = null;
      toast(tx("upd.canceledToast", "已取消更新"));
      renderUpdateEntry();
      if (view === "devices") await loadDevices();
    } catch (err) {
      updateFlow.canceling = false;
      const msg = cleanUpdateError(err);
      toast(tx("upd.cancelFailed", "取消更新失败：{err}", { err: msg }), "attn");
      renderUpdateEntry();
      checkUpdates();
    }
  }
  function outdatedOnlineMachines() {
    const latest = versionInfo.latest || updateFlow.pending?.version;
    if (!latest) return [];
    const byId = new Map();
    for (const m of versionInfo.machines || []) {
      const id = m.local ? "" : (m.id || "");
      byId.set(id, { id, name: m.name || (m.local ? "hub" : id), version: m.version || "", local: !!m.local, online: m.local ? true : !!m.online });
    }
    for (const m of localState.machines || []) {
      const id = m.local ? "" : (m.id || "");
      const prev = byId.get(id);
      byId.set(id, {
        id,
        name: m.name || prev?.name || (m.local ? "hub" : id),
        version: m.local ? (versionInfo.version || m.version || prev?.version || "") : (m.version || prev?.version || ""),
        local: !!m.local,
        online: m.local ? true : !!m.online,
      });
    }
    let out = [];
    if (byId.size) {
      for (const m of byId.values()) {
        if ((m.local || m.online) && isOld(m.version, latest)) out.push(m);
      }
    } else if (versionInfo.outdated?.length) {
      // Backwards-compatible fallback when talking to an older hub without `machines`.
      const names = new Set(versionInfo.outdated);
      if (isOld(versionInfo.version, latest)) out.push({ id: "", name: versionInfo.outdated[0] || "hub", version: versionInfo.version, local: true, online: true });
      for (const m of localState.machines || []) {
        if (!m.local && m.online && names.has(m.name)) out.push({ id: m.id, name: m.name, version: m.version || "", local: false, online: true });
      }
    }
    // Always update remote nodes first so restarting the hub never drops node tunnels.
    out.sort((a, b) => (a.local === b.local ? a.name.localeCompare(b.name) : a.local ? 1 : -1));
    return out;
  }
  function updatePillButtons() {
    return [$("#update-all-btn")].filter(Boolean);
  }
  function renderUpdateEntry() {
    const btns = updatePillButtons();
    if (!btns.length) return;
    const list = outdatedOnlineMachines();
    for (const k of [...updateFlow.errors.keys()]) {
      const m = (versionInfo.machines || []).find((x) => (x.local ? "" : (x.id || "")) === k);
      if (m && versionInfo.latest && !isOld(m.version, versionInfo.latest)) updateFlow.errors.delete(k);
    }
    const latest = updateFlow.targetVersion || versionInfo.latest;
    if (!updateFlow.busy && !list.length) {
      if (updateFlow.phase === "failed" && !updateFlow.errors.size) resetUpdateFlow();
      for (const b of btns) {
        b.hidden = true;
        b.removeAttribute("aria-disabled");
        b.classList.remove("busy", "failed");
      }
      if (typeof chpOpen !== "undefined" && chpOpen) renderCalicoHeadPop();
      syncDeviceUpdateButtons();
      return;
    }
    let html = "", tip = "", aria = "", cls = "";
    const busy = updateFlow.busy;
    if (updateFlow.phase === "queued") {
      const qLabel = canApplyQueuedAutoUpdate() ? tx("upd.applyNow", "立即更新") : updateQueuedLabel();
      html = `<span>${esc(qLabel)}</span>`;
      tip = updateQueuedNoteText(updateFlow.pending, latest);
      aria = qLabel;
    } else if (updateFlow.phase === "updating") {
      const step = updateFlow.total > 1 ? ` ${updateFlow.index}/${updateFlow.total}` : "";
      const label = tx("upd.updatingStep", "更新中{step}…", { step });
      html = `<span class="up-spin" aria-hidden="true"></span><span>${esc(label)}</span>`;
      tip = tx("upd.updatingTip", "正在更新 {name}{step}…", { name: updateFlow.currentName, step: step ? ` (${updateFlow.index}/${updateFlow.total})` : "" });
      aria = tx("upd.updatingAria", "{label}，正在更新 {name}", { label, name: updateFlow.currentName });
      cls = "busy";
    } else if (updateFlow.phase === "restarting") {
      html = `<span class="up-spin" aria-hidden="true"></span><span>${esc(tx("upd.restarting", "重启中…"))}</span>`;
      tip = tx("upd.restartingTip", "正在切换 {name} 的版本", { name: updateFlow.currentName || "hub" });
      aria = tx("upd.restartingAria", "正在切换版本");
      cls = "busy";
    } else if (updateFlow.phase === "reconnecting") {
      html = `<span class="up-spin" aria-hidden="true"></span><span>${esc(tx("upd.reconnecting", "重连中…"))}</span>`;
      tip = tx("upd.reconnectingTip", "节点已更新，正在等待重连…");
      aria = tx("upd.reconnectingAria", "重连中…，等待节点上线");
      cls = "busy";
    } else if (updateFlow.phase === "failed") {
      html = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/></svg><span>${esc(tx("upd.retry", "重试更新"))}</span>`;
      tip = tx("upd.failedTip", "更新 {name} 失败：{err}（点此重试）", { name: updateFlow.failedMachine || tx("common.device", "设备"), err: updateFlow.error });
      aria = tx("upd.failedAria", "重试更新（{name} 失败：{err}）", { name: updateFlow.failedMachine || tx("common.device", "设备"), err: updateFlow.error });
      cls = "failed";
    } else {
      const names = list.map((m) => m.name).join(curLang() === "en" ? ", " : "、");
      const arrow = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 19V5M6 11l6-6 6 6"/></svg>`;
      html = `${arrow}<span>${esc(tx("upd.toVer", "更新到 {ver}", { ver: latest }))}</span>`;
      tip = tx("upd.allTip", "一键更新到 {ver}（待更新：{names}）", { ver: latest, names });
      aria = tip;
    }
    for (const b of btns) {
      b.hidden = false;
      b.classList.toggle("busy", cls === "busy");
      b.classList.toggle("failed", cls === "failed");
      b.classList.toggle("is-queued", updateFlow.phase === "queued");
      if (busy && updateFlow.phase !== "queued") b.setAttribute("aria-disabled", "true"); else b.removeAttribute("aria-disabled");
      b.title = tip;
      b.setAttribute("aria-label", aria);
      if (b.innerHTML !== html) b.innerHTML = html;
    }
    if (typeof chpOpen !== "undefined" && chpOpen) renderCalicoHeadPop();
    syncDeviceUpdateButtons();
  }
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  function hubVersionReached(current, target) {
    return !!current && !!target && (current === target || isOld(target, current));
  }
  // Anything unsent a reload would interrupt. kept: also what outlives it, the text stored as it is typed (the main
  // chat's and those under cards, up to 32768 characters), and a box only in focus. What is unsent in a topic always
  // counts, shown or not: the text (one stored for all tabs), files, a message picked to reply to or on its way.
  function hasUpdateDraft(kept = true) {
    const stored = (el) => !kept && el.value.length <= 32768 && (((el === superInputEl() || el === superInputEl()?.textarea) && superDraftKey === MAIN_DRAFT) || !!el.dataset?.inlineInput);
    if (replyTo || hasParkedReply() || superLocalSend || (kept && inlineDecisionDrafts.size) || inlineDecisionFiles.size || devRename.key || devHubAddOpen || (typeof ncHasDraft === "function" && ncHasDraft())) return true;
    if (hasQuestionDraft() || hasSideChatDraft() || hasSplitDraft(kept)) return true;
    if ([$("#wd-input"), xInput, sideInput, paneInputEl(), superInputEl()].some((input) => input
      && ((input.value && !stored(input)) || input.form?._files?.length || input.form?._hasParkedDraft?.(kept ? null : MAIN_DRAFT) || (kept && (input === document.activeElement || input.hasFocus?.()))))) return true;
    // Any other field in sight written in since the page filled it (a memory file, a question's answer).
    return [...document.querySelectorAll("textarea, input:not([type=checkbox], [type=radio], [type=range], [type=file], [type=search])")]
      .some((el) => el.value !== el.defaultValue && !el.readOnly && !stored(el) && el.getClientRects?.().length > 0);
  }
  function finishHubUpdate(currentVersion, build, source) {
    const drawers = drawerShell();
    if (source === "manual" && !hasUpdateDraft() && !document.querySelector("dialog[open]") &&
        !drawers.isAnyRightOpen() && !drawers.notesOverlay && !drawers.sidebarOverlayOpen) {
      reloadForUpdate();
      return;
    }
    versionInfo.version = currentVersion;
    versionInfo.pending_update = null;
    for (const machine of versionInfo.machines) {
      if (machine.local) machine.version = currentVersion;
    }
    resetUpdateFlow();
    renderUpdateEntry();
    if (build) noteBuild(build);
  }
  async function readHubVersion(timeout) {
    const t = timeoutSignal(timeout);
    try {
      const res = await authFetch("/api/version", { cache: "no-store", credentials: "same-origin", signal: t.signal });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      return { data: await res.json(), build: res.headers.get("X-Calico-Web") };
    } finally {
      t.clear();
    }
  }
  async function waitForHubRestartAndReload(targetVersion, source, uncertainReceipt = false) {
    if (hubRestartWaitInFlight) return true;
    if (!targetVersion && uncertainReceipt) return false;
    hubRestartWaitInFlight = true;
    stopQueuedUpdatePoll();
    updateFlow.busy = true;
    updateFlow.phase = "restarting";
    updateFlow.targetVersion = targetVersion;
    updateFlow.canceling = false;
    renderUpdateEntry();
    try {
      for (let i = 0; i < (uncertainReceipt ? 8 : 30); i++) {
        await sleep(i < 6 ? 250 : uncertainReceipt ? 500 : 1000);
        if (updateFlow.phase !== "restarting") return true;
        const probe = await readHubVersion(1500).catch(() => null);
        if (probe) {
          const { data, build } = probe;
          if (hubVersionReached(data.version, targetVersion)) {
            finishHubUpdate(data.version, build, source);
            return true;
          }
          const pending = data.pending_update;
          if (pending?.version === targetVersion && pending.state === "queued") {
            syncPendingUpdateFromServer(pending, null, { allowRequeue: true });
            return true;
          }
          if (source === "manual" && !pending && data.update_error?.version === targetVersion) {
            syncPendingUpdateFromServer(null, data.update_error);
            return true;
          }
        }
      }
      if (uncertainReceipt) return false;
      if (source !== "manual") {
        resetUpdateFlow(true);
        renderUpdateEntry();
        return false;
      }
      updateFlow.busy = false;
      updateFlow.phase = "failed";
      updateFlow.failedId = "";
      updateFlow.failedMachine = updateFlow.currentName || "hub";
      updateFlow.error = tx("upd.waitRestartTimeout", "等待重启恢复超时，请刷新页面或重试");
      updateFlow.errors.set("", updateFlow.error);
      toast(tx("upd.waitRestartToast", "等待 hub 重启恢复超时，请手动刷新页面"), "attn");
      renderUpdateEntry();
      return false;
    } finally {
      hubRestartWaitInFlight = false;
    }
  }
  async function requestHubUpdate(targetVersion) {
    const source = updateFlow.pending?.source === "auto" ? "auto" : "manual";
    let r;
    try {
      r = await api("/api/update", UPDATE_REQ_OPTS);
    } catch (err) {
      // The connection may close after the Hub accepted the update.
      if (err.status === 502 || err.transient || err.cause || err.name === "TypeError" || err.name === "AbortError") {
        if (await waitForHubRestartAndReload(targetVersion, source, true)) return true;
      }
      throw err;
    }
    if (r.queued) {
      syncPendingUpdateFromServer({
        from: r.from || versionInfo.version, version: r.version || targetVersion,
        state: "queued", source: "manual", reason: r.reason || "", download_state: r.download_state || "downloading",
      }, null);
    } else if (!r.latest) {
      await waitForHubRestartAndReload(r.version || targetVersion, "manual");
    }
    return !r.latest;
  }
  async function waitForNodesReconnect(targetVersion) {
    updateFlow.phase = "reconnecting";
    renderUpdateEntry();
    for (let i = 0; i < 16; i++) {
      await sleep(1500);
      await checkUpdates();
      if (!outdatedOnlineMachines().length) {
        resetUpdateFlow();
        renderUpdateEntry();
        if (view === "devices") loadDevices();
        toast(tx("upd.allDoneToast", "已全部更新到 {ver}", { ver: targetVersion }));
        return;
      }
    }
    resetUpdateFlow();
    renderUpdateEntry();
    if (view === "devices") loadDevices();
    toast(tx("upd.triggeredToast", "已触发更新，等待节点重连"));
  }
  async function runUpdateAll() {
    const applyAuto = canApplyQueuedAutoUpdate();
    if (updateFlow.phase === "queued" && !applyAuto) {
      if (view === "calico" && typeof openCalicoHeadPop === "function") openCalicoHeadPop();
      else location.hash = "#/devices";
      return;
    }
    if (updateFlow.busy && !applyAuto) return;
    const targets = outdatedOnlineMachines();
    if (!targets.length) { await checkUpdates(); return; }
    const targetVersion = versionInfo.latest || updateFlow.pending?.version;
    updateFlow.busy = true;
    updateFlow.phase = "updating";
    updateFlow.scope = "all";
    updateFlow.targetVersion = targetVersion;
    updateFlow.total = targets.length;
    updateFlow.index = 0;
    updateFlow.currentId = null;
    updateFlow.currentName = "";
    updateFlow.failedId = "";
    updateFlow.failedMachine = "";
    updateFlow.error = "";
    renderUpdateEntry();
    let updatedAnyRemote = false;
    for (let i = 0; i < targets.length; i++) {
      const m = targets[i];
      updateFlow.index = i + 1;
      updateFlow.currentId = m.id;
      updateFlow.currentName = machineDisplay(m);
      updateFlow.errors.delete(m.id);
      renderUpdateEntry();
      try {
        if (m.local) {
          if (await requestHubUpdate(targetVersion)) return;
        } else {
          const qs = "?" + new URLSearchParams({ machine: m.id });
          const r = await api("/api/update" + qs, UPDATE_REQ_OPTS);
          updatedAnyRemote = true;
          // Give the remote node's self-exec a moment before touching the hub.
          if (!r.latest && i + 1 < targets.length && targets[i + 1].local) {
            await sleep(1000);
          }
        }
      } catch (err) {
        if (m.local && hubRestartWaitInFlight) return;
        const msg = cleanUpdateError(err);
        updateFlow.busy = false;
        updateFlow.phase = "failed";
        updateFlow.failedId = m.id;
        updateFlow.failedMachine = machineDisplay(m);
        updateFlow.error = msg;
        updateFlow.errors.set(m.id, msg);
        toast(tx("upd.machineFailed", "更新 {name} 失败：{msg}", { name: machineDisplay(m), msg }), "attn");
        renderUpdateEntry();
        checkUpdates();
        return;
      }
    }
    if (updatedAnyRemote) {
      await waitForNodesReconnect(targetVersion);
    } else {
      resetUpdateFlow();
      await checkUpdates();
      if (view === "devices") loadDevices();
      toast(tx("upd.alreadyLatest", "全端已是最新版本"));
    }
  }
  for (const b of updatePillButtons()) b.addEventListener("click", runUpdateAll);

  function checkUpdates(opts) {
    const minAgeMs = opts && typeof opts === "object" ? (Number(opts.minAgeMs) || 0) : 0;
    if (minAgeMs > 0 && !versionCheckInFlight && lastVersionCheckAt > 0 && versionInfo.version && (Date.now() - lastVersionCheckAt) < minAgeMs) {
      return Promise.resolve();
    }
    if (!versionCheckInFlight) {
      versionCheckInFlight = refreshUpdateVersion().finally(() => { versionCheckInFlight = null; });
    }
    return versionCheckInFlight;
  }
  async function refreshUpdateVersion() {
    clearTimeout(versionRetryT);
    if (isLoginVisible()) return;
    try {
      const { data: r, build } = await readHubVersion(2500);
      lastVersionCheckAt = Date.now();
      if (typeof r.auto_update === "boolean") devAutoUpdate = r.auto_update;
      versionInfo = {
        version: r.version || "",
        latest: r.latest || "",
        outdated: Array.isArray(r.outdated) ? r.outdated : [],
        machines: Array.isArray(r.machines) ? r.machines : [],
        pending_update: r.pending_update || null,
        update_error: r.update_error || null,
        auto_update: typeof r.auto_update === "boolean" ? r.auto_update : devAutoUpdate,
      };
      if (r.latest) {
        versionRetries = 0;
      } else if (versionRetries < 6) {
        versionRetries++;
        versionRetryT = setTimeout(checkUpdates, 5000);
      }
      syncPendingUpdateFromServer(r.pending_update || null, r.update_error || null, { version: r.version, build });
      noteBuild(build);
      renderUpdateEntry();
    } catch {}
  }
  setInterval(checkUpdates, 30 * 60 * 1000);

  // Clipboard API needs a secure context; plain-http LAN addresses fall back.
  async function copy(text) {
    if (!await copyText(text)) throw new Error(tx("common.copyFailed", "复制失败"));
  }
