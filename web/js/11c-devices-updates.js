  // ───────────────────────────── devices
  let devTimer;
  let devAddr = store.get("pairAddr", "");
  let pairing = { browser: null, machine: null }; // {code, expires}
  let devPayload = null; // last /api/devices payload, for rename cell defaults
  const DEV_VER_FORCE_COOLDOWN_MS = 6000;
  const devVerCheck = { phase: "idle", inFlight: null, reqSeq: 0, lastForceAt: 0 };
  const devAgentsExpanded = new Set();
  let devHubAddOpen = false;
  let devAgentsRO = null;
  let devAgentsLastW = -1;
  let devAgentsFontsHooked = false;

  const devRename = { key: "", draft: "", busy: false, timer: 0 };
  const DEV_RENAME_PENCIL_SVG = `<svg class="dev-rename-pencil" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z"/></svg>`;
  const devRenameKey = (kind, id) => kind + ":" + (id || "");
  function devRenameParseKey(key) {
    const i = String(key).indexOf(":");
    return { kind: key.slice(0, i), id: key.slice(i + 1) };
  }
  // Current {name (raw default), alias} for a rename row from the last payload.
  function devRowInfo(kind, id) {
    const r = devPayload;
    if (!r) return { name: "", alias: "" };
    if (kind === "hub") return { name: r.hub?.name || "", alias: r.hub?.alias || "" };
    const d = (r.devices || []).find((x) => x.id === id);
    return d ? { name: d.name || "", alias: d.alias || "" } : { name: "", alias: "" };
  }
  function devRowDisplay(kind, id) {
    const info = devRowInfo(kind, id);
    return String(info.alias || "").trim() || info.name || "";
  }
  function devNameCellHTML(kind, id, name, alias) {
    const key = devRenameKey(kind, id);
    const raw = String(name || "");
    const al = String(alias || "").trim();
    const display = al || raw;
    if (devRename.key === key) {
      const draft = devRename.draft != null ? devRename.draft : display;
      return `<form class="dev-rename-form" data-dev-rename-form="${esc(key)}">
        <input type="text" class="dev-rename-input" data-dev-rename-input="${esc(key)}" maxlength="40" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false"
          aria-label="${esc(tx("dev.renameInputAria", "自定义显示名，留空恢复默认名"))}"
          placeholder="${esc(tx("dev.renamePlaceholder", "留空使用默认名：{name}", { name: raw }))}"
          value="${esc(draft)}">
      </form>`;
    }
    const title = al
      ? tx("dev.renameRawTitle", "自定义名 · 原始名称：{name}（点击修改）", { name: raw })
      : tx("dev.renameNameTitle", "点击修改显示名");
    return `<button type="button" class="dev-name${al ? " is-aliased" : ""}" data-dev-rename="${esc(key)}"
      title="${esc(title)}" aria-label="${esc(tx("dev.renameAria", "修改显示名：{name}", { name: display }))}">
      <span class="dev-name-text">${esc(display)}</span>${DEV_RENAME_PENCIL_SVG}
    </button>`;
  }
  function devFocusRenameInput() {
    const inp = $("#devices-body")?.querySelector?.(".dev-rename-input");
    if (inp) { inp.focus?.(); if (typeof inp.select === "function") inp.select(); }
    return inp;
  }
  function devFocusRenameTrigger(key) {
    const btn = $("#devices-body")?.querySelector?.(`[data-dev-rename="${key}"]`);
    btn?.focus?.();
  }
  // Flush previous inline editor before opening another.
  async function startDevRename(key) {
    clearTimeout(devRename.timer);
    devRename.timer = 0;
    if (devRename.key && devRename.key !== key) {
      await commitDevRename(devRename.key, true);
      if (devRename.key) return; // previous save failed and kept its editor
    }
    const { kind, id } = devRenameParseKey(key);
    devRename.key = key;
    devRename.draft = devRowDisplay(kind, id);
    devRename.busy = false;
    await loadDevices();
    if (devRename.key === key) devFocusRenameInput();
  }
  function cancelDevRename(key) {
    if (devRename.key !== key) return;
    clearTimeout(devRename.timer);
    devRename.timer = 0;
    devRename.key = "";
    devRename.draft = "";
    devRename.busy = false;
    loadDevices().then(() => devFocusRenameTrigger(key));
  }
  async function commitDevRename(key, save) {
    if (!devRename.key || devRename.key !== key || devRename.busy) return;
    clearTimeout(devRename.timer);
    devRename.timer = 0;
    const body = $("#devices-body");
    const inp = body?.querySelector?.(".dev-rename-input");
    if (inp && inp.dataset.devRenameInput !== key) return;
    const { kind, id } = devRenameParseKey(key);
    const info = devRowInfo(kind, id);
    const hadAlias = !!String(info.alias || "").trim();
    const next = String(inp?.value != null ? inp.value : (devRename.draft || "")).trim();

    // Esc / explicit cancel: revert without a request.
    if (!save) { cancelDevRename(key); return; }
    // Empty input with no existing alias, or unchanged display: just close.
    if (next === "" && !hadAlias) { cancelDevRename(key); return; }
    if (next && next === (hadAlias ? String(info.alias).trim() : info.name)) {
      cancelDevRename(key);
      return;
    }

    devRename.busy = true;
    devRename.draft = next;
    if (inp) inp.disabled = true;
    const url = kind === "device"
      ? `/api/devices/${encodeURIComponent(id)}/rename`
      : "/api/machine/rename";
    const payload = kind === "device" ? { alias: next } : { id, alias: next };
    try {
      await api(url, { body: payload });
      devRename.key = "";
      devRename.draft = "";
      devRename.busy = false;
      toast(next === "" ? tx("dev.renameClearedToast", "已恢复默认名称") : tx("dev.renamedToast", "显示名已更新"));
      // Sync updated alias into shared machine state.
      try { setLocalState(await api("/api/state")); renderSide(); } catch {}
      await loadDevices();
    } catch (err) {
      devRename.busy = false;
      devRename.draft = next; // remember the attempted value for a later repaint
      // Keep draft in mounted editor for retry/Esc.
      if (inp && inp.isConnected) {
        inp.disabled = false;
        inp.focus?.();
        if (typeof inp.select === "function") inp.select();
      } else {
        await loadDevices();
        if (devRename.key === key) devFocusRenameInput();
      }
      toast(err.message || tx("dev.renameFailed", "改名失败，请重试"), "attn");
    }
  }

  let devOpenRAF = 0;
  function setHubAddOpen(open, { reset = false, focus = false, restoreFocus = false } = {}) {
    devHubAddOpen = !!open;
    const body = $("#devices-body");
    if (!body) return;
    const form = body.querySelector?.("#add-hub");
    const toggle = body.querySelector?.("[data-hub-add-toggle]");
    const empty = body.querySelector?.(".dev-hubs-empty");
    if (!devHubAddOpen && !restoreFocus && document.activeElement?.closest?.("#add-hub")) {
      document.activeElement.blur?.();
    }
    if (form) {
      if (reset) {
        if (typeof form.reset === "function") form.reset();
        const linkEl = form.querySelector?.('[name="link"]');
        const nameEl = form.querySelector?.('[name="name"]');
        const mutualEl = form.querySelector?.('[name="mutual"]');
        if (linkEl) {
          if (typeof form.reset !== "function") linkEl.value = "";
          linkEl.removeAttribute?.("aria-invalid");
        }
        if (nameEl && typeof form.reset !== "function") nameEl.value = "";
        if (mutualEl && typeof form.reset !== "function") mutualEl.checked = true;
      }
      form.hidden = !devHubAddOpen;
    }
    if (toggle) {
      toggle.setAttribute?.("aria-expanded", devHubAddOpen ? "true" : "false");
      toggle.hidden = devHubAddOpen;
    }
    if (empty) {
      empty.hidden = devHubAddOpen;
    }
    if (devHubAddOpen && focus) {
      const linkEl = form?.querySelector?.('[name="link"]');
      linkEl?.focus?.();
    } else if (!devHubAddOpen && restoreFocus) {
      toggle?.focus?.();
    }
  }
  function openDevices(restore = null) {
    clearInterval(devTimer);
    setHubAddOpen(false, { reset: true });
    if (devOpenRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(devOpenRAF);
      devOpenRAF = 0;
    }
    const body = $("#devices-body");
    if (restore) restoreSimpleScroll(body, restore);
    if (body?._devRendered && typeof requestAnimationFrame === "function") {
      devOpenRAF = requestAnimationFrame(() => {
        devOpenRAF = 0;
        if (view === "devices") loadDevices(null);
      });
    } else {
      loadDevices(restore);
    }
    if (!document.hidden) devTimer = setInterval(() => loadDevices(), 5000);
    loadHubs();
    triggerDeviceVersionCheck({ force: false });
  }
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      if (devTimer) { clearInterval(devTimer); devTimer = 0; }
      return;
    }
    if (view === "devices" && booted && !isLoginVisible()) {
      if (!devTimer) devTimer = setInterval(() => loadDevices(), 5000);
      loadDevices();
    }
  });

  async function newCode(kind) {
    const r = await api("/api/pair/new", { body: { kind } });
    pairing[kind] = { code: r.code, expires: new Date(r.expires).getTime() };
    return r;
  }

  const pairFlash = { browser: "", machine: "" }; // transient inline status line
  const pairFlashTimer = { browser: 0, machine: 0 };
  const pairRecon = { browser: null, machine: null }; // in-flight dedupe

  function pairFlashSet(kind, msg) {
    pairFlash[kind] = msg || "";
    if (pairFlashTimer[kind]) { clearTimeout(pairFlashTimer[kind]); pairFlashTimer[kind] = 0; }
    if (msg) {
      pairFlashTimer[kind] = setTimeout(() => {
        pairFlash[kind] = "";
        const el = document.querySelector(`[data-pair-status="${kind}"]`);
        if (el) el.textContent = "";
      }, 9000);
    }
  }

  async function reconcilePairKind(kind) {
    const cur = pairing[kind];
    if (!cur || !cur.code) return cur;
    if (pairRecon[kind]) return pairRecon[kind];
    pairRecon[kind] = (async () => {
      try {
        const st = await api(`/api/pair/status?code=${encodeURIComponent(cur.code)}`);
        if (pairing[kind]?.code !== cur.code) return pairing[kind]; // a manual rotate won the race
        if (st.state === "active") return cur;
        const reason = st.state === "expired"
          ? tx("dev.pairAutoExpired", "配对码已过期，已自动生成新码")
          : tx("dev.pairAutoUsed", "上一个配对码已被使用，已自动生成新码");
        await newCode(kind);
        pairFlashSet(kind, reason);
        return pairing[kind];
      } catch {
        return cur;
      } finally {
        pairRecon[kind] = null;
      }
    })();
    return pairRecon[kind];
  }

  // Manual 「换一个」: always mint a fresh code and tell the user inline.
  async function rotatePairKind(kind) {
    await newCode(kind);
    pairFlashSet(kind, tx("dev.pairRegenDone", "已生成新的配对码"));
  }

  const left = (p) => { const s = Math.max(0, Math.round((p.expires - Date.now()) / 1000)); return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`; };

  // Synced upgrade controls across online machines. Manual commands use the
  // public release installer, so a dev Hub still hands out release nodes.
  const INSTALL = "curl -fsSL https://bibibox.github.io/calico/install.sh | sh -s --";
  // POSIX shell word: plain values stay as-is; anything else (e.g. IPv6 [..],
  // which zsh globs) is single-quoted with embedded ' written as '\''.
  const shq = (s) => /^[\w@%+=:,./-]+$/.test(s) ? s : `'${String(s).replace(/'/g, `'\\''`)}'`;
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
  let devAutoUpdateSaving = false;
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
  async function toggleAutoUpdate(btn) {
    if (devAutoUpdateSaving) return;
    const next = !devAutoUpdate;
    devAutoUpdateSaving = true;
    if (btn) btn.disabled = true;
    try {
      const res = await patchHubSettings({ auto_update: next });
      const saved = res?.settings && typeof res.settings.auto_update === "boolean" ? res.settings.auto_update : next;
      devAutoUpdate = saved;
      versionInfo.auto_update = saved;
      if (btn) btn.setAttribute("aria-checked", saved ? "true" : "false");
      cacheSettingsData(res, true);
      if (!saved && updateFlow.phase === "queued" && updateFlow.pending?.source === "auto") {
        resetUpdateFlow(true);
        versionInfo.pending_update = null;
        renderUpdateEntry();
      }
      toast(saved ? tx("dev.autoUpdateOnToast", "已开启自动更新") : tx("dev.autoUpdateOffToast", "已关闭自动更新"));
    } catch (err) {
      toast(err.message || tx("common.saveFailed", "保存失败"), "attn");
    } finally {
      devAutoUpdateSaving = false;
      if (btn) btn.disabled = false;
      if (view === "devices") await loadDevices();
    }
  }
  function updateNoteState(id) {
    if (updateFlow.busy && updateFlow.currentId === id) {
      if (updateFlow.phase === "queued" && id === "") {
        return { cls: "queued", text: updateQueuedNoteText(updateFlow.pending, updateFlow.targetVersion), alert: false };
      }
      if (updateFlow.phase === "restarting") {
        return { cls: "busy", text: tx("upd.restartingNote", "正在切换到新版本…"), alert: false };
      }
      if (updateFlow.phase === "reconnecting") {
        return { cls: "busy", text: tx("upd.reconnectingNote", "节点已更新，正在等待重新上线…"), alert: false };
      }
      const ver = updateFlow.targetVersion || versionInfo.latest || tx("upd.newVersion", "新版本");
      return { cls: "busy", text: tx("upd.downloadingNote", "正在下载并校验 {ver}，完成后自动重启（运行中的 agent 不受影响）…", { ver }), alert: false };
    }
    const err = updateFlow.errors.get(id);
    if (err) return { cls: "error", text: tx("upd.failedWith", "更新失败：{err}", { err }), alert: true };
    return null;
  }
  function updateBtnHtml(id, latest) {
    if (id === "" && canApplyQueuedAutoUpdate()) return esc(tx("upd.applyNow", "立即更新"));
    if (updateFlow.busy && updateFlow.currentId === id) {
      const label = updateFlow.phase === "queued"
        ? updateQueuedLabel()
        : updateFlow.phase === "restarting"
          ? tx("upd.restarting", "重启中…")
          : updateFlow.phase === "reconnecting"
            ? tx("upd.reconnecting", "重连中…")
            : tx("upd.updating", "更新中…");
      const spinner = updateFlow.phase === "queued" ? "" : '<span class="up-spin" aria-hidden="true"></span>';
      return `${spinner}<span>${esc(label)}</span>`;
    }
    if (updateFlow.errors.has(id)) return esc(latest ? tx("upd.retryTo", "重试更新到 {ver}", { ver: latest }) : tx("upd.retry", "重试更新"));
    return esc(latest ? tx("upd.toVer", "更新到 {ver}", { ver: latest }) : tx("upd.btn", "更新"));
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
  function syncDeviceUpdateButtons() {
    if (view !== "devices") return;
    const latest = versionInfo.latest;
    for (const b of $$("#devices-body button[data-update]")) {
      const id = b.dataset.update;
      b.disabled = updateFlow.busy && (id !== "" || !canApplyQueuedAutoUpdate());
      const isMe = b.disabled && updateFlow.currentId === id;
      b.setAttribute("aria-busy", isMe ? "true" : "false");
      const nextHtml = updateBtnHtml(id, latest);
      if (b.innerHTML !== nextHtml) b.innerHTML = nextHtml;
    }
    for (const cb of $$("#devices-body button[data-update-cancel]")) {
      const showCancel = updateFlow.phase === "queued";
      cb.hidden = !showCancel;
      cb.disabled = !showCancel || updateFlow.canceling;
      const label = updateFlow.canceling ? tx("upd.canceling", "取消中…") : tx("common.cancel", "取消");
      if (cb.textContent !== label) cb.textContent = label;
    }
    for (const n of $$("#devices-body [data-update-note]")) {
      const st = updateNoteState(n.dataset.updateNote);
      if (!st) {
        n.hidden = true;
        n.className = "update-note";
        n.removeAttribute("role");
        n.textContent = "";
      } else {
        n.hidden = false;
        n.className = `update-note ${st.cls}`;
        if (st.alert) n.setAttribute("role", "alert"); else n.removeAttribute("role");
        n.textContent = st.text;
      }
    }
  }
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  function hubVersionReached(current, target) {
    return !!current && !!target && (current === target || isOld(target, current));
  }
  // Anything unsent a reload would interrupt. kept: also what outlives it, the text stored as it is typed (the main
  // chat's, a topic's and those under cards, up to 32768 characters), and a box only in focus.
  function hasUpdateDraft(kept = true) {
    const stored = (el) => !kept && el.value.length <= 32768 && (el === superInputEl() || el === $("#td-input") || !!el.dataset?.inlineInput);
    if (replyTo || superLocalSend || (kept && inlineDecisionDrafts.size) || inlineDecisionFiles.size || devRename.key || devHubAddOpen || (typeof ncHasDraft === "function" && ncHasDraft())) return true;
    if (hasQuestionDraft() || hasSideChatDraft()) return true;
    if ([$("#td-input"), $("#wd-input"), $("#x-input"), $("#sdc-input"), paneInputEl(), superInputEl()].some((input) => input
      && ((input.value && !stored(input)) || input.form?._files?.length || input.form?._hasParkedDraft?.() || (kept && (input === document.activeElement || input.hasFocus?.()))))) return true;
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
  // Which agents a computer has: nothing when not known (an older node).
  const agentsTag = (list, key = "") => !Array.isArray(list) ? ""
    : list.length
      ? `<div class="dev-comp-agents"${key ? ` data-dev-agents-key="${esc(key)}"` : ""} title="${esc(tx("dev.agentsInstalledTitle", "这台电脑上装了的 agent"))}">${list.map((k) => `<span class="dev-agent-unit"><span class="dev-agent-name">${esc(AGENT_LABEL[k] || k)}</span></span>`).join("")}${list.length > 1 ? `<button type="button" class="dev-agents-more" data-dev-agents-toggle="${esc(key)}" aria-expanded="false" hidden></button>` : ""}</div>`
      : `<div class="dev-comp-agents"><span class="tag attn" title="${esc(tx("dev.noAgentsTitle", "找不到 claude、codex、agy、doubao、cursor-agent、pi、omp 命令：装一个，再重连这台电脑"))}">${esc(tx("dev.noAgentsTag", "没装 agent"))}</span></div>`;
  function devHomeDisplay(home) {
    const raw = String(home || "").trim();
    if (!raw) return "";
    const t = tilde(raw);
    const disp = t.replace(/\/+$/, "") || (t.startsWith("/") ? "/" : "");
    return !disp || disp === "~" ? "" : disp;
  }
  function disconnectDevAgentsObserver() {
    if (devAgentsRO) {
      try { devAgentsRO.disconnect(); } catch {}
      devAgentsRO = null;
    }
    devAgentsLastW = -1;
  }
  function layoutDevMetaRow(row) {
    const units = Array.from(row?.querySelectorAll?.(".dev-meta-unit") || []);
    if (!units.length) return;
    if (units.length === 1) {
      units[0].classList?.remove("is-line-end");
      return;
    }
    const tops = units.map((u) => {
      const r = u.getBoundingClientRect?.();
      return r && Number.isFinite(r.top) ? r.top : (u.offsetTop || 0);
    });
    for (let i = 0; i < units.length; i++) {
      const isLineEnd = i < units.length - 1 && tops[i + 1] > tops[i] + 2;
      units[i].classList?.toggle("is-line-end", isLineEnd);
    }
  }
  function layoutDevAgentsRow(row) {
    if (!row) return;
    const units = Array.from(row.querySelectorAll?.(".dev-agent-unit") || []);
    const btn = row.querySelector?.(".dev-agents-more");
    if (!units.length) return;
    if (units.length <= 1 || !btn) {
      for (const u of units) {
        u.hidden = false;
        u.classList?.remove("is-folded-last", "is-line-end", "is-clamped");
      }
      if (btn) btn.hidden = true;
      row.classList?.remove("is-expanded");
      return;
    }

    const rectW = row.getBoundingClientRect?.().width || 0;
    const clientW = row.clientWidth || 0;
    const avail = rectW > 0 && clientW > 0 ? Math.min(rectW, clientW) : (rectW || clientW);
    if (avail <= 0) return;

    const key = row.dataset?.devAgentsKey || "";
    const expanded = !!(key && devAgentsExpanded.has(key));

    // Measure intrinsic single-line widths with all units un-clamped.
    row.classList?.remove("is-expanded");
    for (const u of units) {
      u.hidden = false;
      u.classList?.remove("is-folded-last", "is-line-end", "is-clamped");
    }
    btn.hidden = true;
    btn.classList?.remove("is-collapse");

    const cs = typeof getComputedStyle === "function" ? getComputedStyle(row) : null;
    const parsedGap = cs ? parseFloat(cs.columnGap) : NaN;
    const gap = Number.isFinite(parsedGap) ? parsedGap : 5;

    const fullW = [];
    const nameW = [];
    let allWidth = 0;
    for (let i = 0; i < units.length; i++) {
      const u = units[i];
      const ur = u.getBoundingClientRect?.();
      const fw = ur && Number.isFinite(ur.width) ? ur.width : 0;
      const nameEl = u.querySelector?.(".dev-agent-name");
      const nr = nameEl?.getBoundingClientRect?.();
      const nw = nr && Number.isFinite(nr.width) && nr.width > 0 ? nr.width : fw;
      fullW.push(fw);
      nameW.push(nw);
      allWidth += fw;
    }
    allWidth += gap * (units.length - 1);

    if (allWidth <= avail) {
      if (key) devAgentsExpanded.delete(key);
      return;
    }

    if (expanded) {
      row.classList?.add("is-expanded");
      const collapseLabel = tx("dev.agentsCollapse", "收起");
      const collapseAria = tx("dev.agentsCollapseAria", "收起引擎列表");
      btn.hidden = false;
      btn.classList?.add("is-collapse");
      btn.textContent = collapseLabel;
      btn.setAttribute("aria-expanded", "true");
      btn.setAttribute("aria-label", collapseAria);
      btn.title = collapseAria;

      const tops = units.map((u) => {
        const r = u.getBoundingClientRect?.();
        return r && Number.isFinite(r.top) ? r.top : (u.offsetTop || 0);
      });
      for (let i = 0; i < units.length - 1; i++) {
        units[i].classList?.toggle("is-line-end", tops[i + 1] > tops[i] + 2);
      }
      return;
    }

    btn.hidden = false;
    btn.textContent = "+" + (units.length - 1);
    const br = btn.getBoundingClientRect?.();
    const btnW = br && Number.isFinite(br.width) && br.width > 0 ? br.width : 28;

    let fit = 1;
    let prefixFull = 0;
    for (let i = 0; i < units.length - 1; i++) {
      const count = i + 1;
      const needed = prefixFull + nameW[i] + gap * count + btnW;
      if (needed <= avail) {
        fit = count;
      } else {
        break;
      }
      prefixFull += fullW[i];
    }

    const hiddenCount = units.length - fit;
    for (let i = 0; i < units.length; i++) {
      units[i].hidden = i >= fit;
      units[i].classList?.toggle("is-folded-last", i === fit - 1);
    }
    if (fit === 1 && nameW[0] + gap + btnW > avail) {
      units[0].classList?.add("is-clamped");
    }

    const hiddenNames = units.slice(fit).map((u) => {
      const nameEl = u.querySelector?.(".dev-agent-name");
      return String(nameEl ? nameEl.textContent : u.textContent || "").trim();
    }).filter(Boolean);
    const moreAria = tx("dev.agentsMoreAria", "展开其余 {n} 个引擎", { n: hiddenCount });
    const listSep = tx("dev.agentsListSep", "、");
    btn.hidden = false;
    btn.classList?.remove("is-collapse");
    btn.textContent = "+" + hiddenCount;
    btn.setAttribute("aria-expanded", "false");
    btn.setAttribute("aria-label", moreAria);
    btn.title = hiddenNames.length
      ? tx("dev.agentsMoreTip", "展开其余 {n} 个：{list}", { n: hiddenCount, list: hiddenNames.join(listSep) })
      : moreAria;
  }
  function layoutAllDevAgents(body = $("#devices-body")) {
    if (!body) return;
    for (const row of body.querySelectorAll?.(".dev-comp-agents") || []) {
      layoutDevAgentsRow(row);
    }
    for (const meta of body.querySelectorAll?.(".dev-comp-meta") || []) {
      layoutDevMetaRow(meta);
    }
  }
  function bindDevAgentsLayout(body = $("#devices-body")) {
    if (!body) return;
    layoutAllDevAgents(body);
    const card = body.querySelector?.(".dev-computers-card");
    if (!card || typeof ResizeObserver !== "function") return;
    disconnectDevAgentsObserver();
    devAgentsLastW = card.clientWidth || card.getBoundingClientRect?.().width || -1;
    devAgentsRO = new ResizeObserver((entries) => {
      if (view !== "devices") return;
      const entry = entries[entries.length - 1];
      const w = entry?.contentRect?.width ?? card.clientWidth ?? 0;
      if (w <= 0 || Math.abs(w - devAgentsLastW) < 1) return;
      devAgentsLastW = w;
      layoutAllDevAgents(body);
    });
    try { devAgentsRO.observe(card); } catch {}
    if (!devAgentsFontsHooked && typeof document !== "undefined" && document.fonts?.ready?.then) {
      devAgentsFontsHooked = true;
      document.fonts.ready.then(() => {
        if (view === "devices") layoutAllDevAgents($("#devices-body"));
      }).catch(() => {});
    }
  }
  function toggleDevAgents(btn) {
    const key = btn?.dataset?.devAgentsToggle;
    const row = btn?.closest?.(".dev-comp-agents");
    if (!key || !row) return;
    if (devAgentsExpanded.has(key)) devAgentsExpanded.delete(key);
    else devAgentsExpanded.add(key);
    layoutDevAgentsRow(row);
  }
  const HERDR_MIN_VER = "0.9.0";
  const HERDR_UPGRADE_CMD = "curl -fsSL https://herdr.dev/install.sh | sh";
  const parseSemverParts = (v) => {
    const m = String(v || "").trim().match(/^v?(\d+)\.(\d+)(?:\.(\d+))?/i);
    return m ? [Number(m[1]), Number(m[2]), Number(m[3] || 0)] : null;
  };
  const isHerdrOld = (have, minVer = HERDR_MIN_VER) => {
    const a = parseSemverParts(have);
    const b = parseSemverParts(minVer || HERDR_MIN_VER);
    if (!a || !b) return false;
    for (let i = 0; i < 3; i++) {
      if (a[i] !== b[i]) return a[i] < b[i];
    }
    return false;
  };
  const herdrVerTag = (have, minVer = HERDR_MIN_VER) => !have || !isHerdrOld(have, minVer) ? ""
    : `<span class="tag attn" title="${esc(tx("dev.herdrOldTitle", "当前 herdr {have} 低于推荐基线 {min}+，请升级以避免 Codex 启动吞指令", { have, min: minVer }))}">herdr ${esc(have)} → ${esc(minVer)}+</span>`;
  const herdrUpgradeRow = (have, minVer = HERDR_MIN_VER) => {
    if (!have || !isHerdrOld(have, minVer)) return "";
    return `<div class="update-cmd"><p class="pair-hint">${esc(tx("dev.herdrOldRow", "herdr {have} 偏旧（需 {min}+），在这台电脑上运行以升级：", { have, min: minVer }))}</p><div class="code"><span>${esc(HERDR_UPGRADE_CMD)}</span><button class="icon-btn" data-copy="${esc(HERDR_UPGRADE_CMD)}" title="${esc(tx("common.copy", "复制"))}"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div></div>`;
  };
  const verTag = (have, latest, cmd) => !have ? "" : isOld(have, latest)
    ? `<span class="tag attn" title="${esc(tx("dev.updateCmdTitle", "更新：{cmd}", { cmd }))}">${esc(have)} → ${esc(latest)}</span>`
    : `<span class="dev-meta-code"${isRelease(have) ? "" : ` title="${esc(tx("dev.devBuildTitle", "开发版，不参与自动更新和网页更新"))}"`}>${esc(have)}</span>`;
  const devMetaHTML = (parts) => {
    const items = parts.filter(Boolean);
    if (!items.length) return "";
    return `<div class="dev-comp-meta">${items.map((item, i) => `<span class="dev-meta-unit">${item}${i < items.length - 1 ? '<span class="dev-meta-sep" aria-hidden="true">·</span>' : ""}</span>`).join("")}</div>`;
  };
  function effectiveDeviceLatest(r) {
    const rl = r?.latest || "";
    const vl = versionInfo.latest || "";
    if (!vl) return rl;
    if (!rl) return vl;
    return isOld(rl, vl) ? vl : rl;
  }
  function hubVerStatusMeta(have) {
    const ver = String(have || "");
    const phase = devVerCheck.phase;
    if (phase === "checking") {
      const text = tx("upd.checkChecking", "检查中…");
      return {
        cls: "ver-recheck is-checking",
        text,
        showState: true,
        busy: true,
        title: tx("upd.checkCheckingTip", "正在检查最新版本…"),
        aria: tx("upd.checkCheckingAria", "{ver} 检查中…", { ver }),
      };
    }
    if (phase === "latest") {
      const text = tx("upd.checkLatest", "已是最新");
      return {
        cls: "ver-recheck is-latest",
        text,
        showState: true,
        busy: false,
        title: tx("upd.checkLatestTip", "点击再次检查更新"),
        aria: tx("upd.checkLatestAria", "{ver} 已是最新，点击再次检查更新", { ver }),
      };
    }
    return {
      cls: phase === "failed" ? "ver-recheck is-failed" : "ver-recheck",
      text: "",
      showState: false,
      busy: false,
      title: tx("upd.checkRetryTip", "点击检查更新"),
      aria: tx("upd.checkRetryAria", "{ver}，点击检查更新", { ver }),
    };
  }
  function hubVerTag(have, latest, cmd) {
    if (!isRelease(have)) return verTag(have, latest, cmd); // dev Hub: nothing to check
    if (isOld(have, latest)) {
      const checking = devVerCheck.phase === "checking"
        ? `<span class="ver-state is-checking" aria-busy="true">${esc(tx("upd.checkChecking", "检查中…"))}</span>`
        : "";
      return `<span class="ver-wrap is-outdated" data-hub-ver-wrap="${esc(have)}"><span class="tag attn" title="${esc(tx("dev.updateCmdTitle", "更新：{cmd}", { cmd }))}">${esc(have)} → ${esc(latest)}</span>${checking}</span>`;
    }
    const st = hubVerStatusMeta(have);
    return `<button type="button" class="${st.cls}" data-ver-recheck data-hub-ver="${esc(have)}"${st.busy ? ' aria-disabled="true" aria-busy="true"' : ""} title="${esc(st.title)}" aria-label="${esc(st.aria)}"><span class="ver-num">${esc(have)}</span><span class="ver-state"${st.showState ? "" : " hidden"}>${esc(st.text)}</span></button>`;
  }
  function syncHubVersionStatus() {
    if (view !== "devices") return;
    const body = $("#devices-body");
    if (!body) return;
    const btn = body.querySelector?.("[data-ver-recheck]");
    if (btn) {
      const have = btn.dataset?.hubVer || devPayload?.hub?.version || versionInfo.version || "";
      const st = hubVerStatusMeta(have);
      btn.className = st.cls;
      if (st.busy) {
        btn.setAttribute("aria-disabled", "true");
        btn.setAttribute("aria-busy", "true");
      } else {
        btn.removeAttribute("aria-disabled");
        btn.removeAttribute("aria-busy");
      }
      btn.title = st.title;
      btn.setAttribute("aria-label", st.aria);
      const stateEl = btn.querySelector?.(".ver-state");
      if (stateEl) {
        stateEl.hidden = !st.showState;
        setText(stateEl, st.text);
      }
      return;
    }
    const wrap = body.querySelector?.("[data-hub-ver-wrap]");
    if (wrap) {
      let stateEl = wrap.querySelector?.(".ver-state");
      if (devVerCheck.phase === "checking") {
        if (!stateEl && typeof document.createElement === "function") {
          stateEl = document.createElement("span");
          stateEl.className = "ver-state is-checking";
          stateEl.setAttribute("aria-busy", "true");
          wrap.appendChild(stateEl);
        }
        if (stateEl) {
          stateEl.hidden = false;
          setText(stateEl, tx("upd.checkChecking", "检查中…"));
        }
      } else if (stateEl) {
        stateEl.hidden = true;
        setText(stateEl, "");
      }
    }
  }
  async function triggerDeviceVersionCheck({ force = false } = {}) {
    if (isLoginVisible()) return;
    if (devVerCheck.inFlight) {
      syncHubVersionStatus();
      return devVerCheck.inFlight;
    }
    const now = Date.now();
    if (force && devVerCheck.lastForceAt && now - devVerCheck.lastForceAt < DEV_VER_FORCE_COOLDOWN_MS) {
      return;
    }
    if (force) devVerCheck.lastForceAt = now;
    const seq = ++devVerCheck.reqSeq;
    const prevRenderedLatest = devPayload ? effectiveDeviceLatest(devPayload) : (versionInfo.latest || "");
    devVerCheck.phase = "checking";
    syncHubVersionStatus();

    const qs = force ? "?refresh=1&force=1" : "?refresh=1";
    const run = (async () => {
      try {
        const r = await api("/api/version" + qs, { timeout: 10000 });
        if (seq !== devVerCheck.reqSeq) return;
        lastVersionCheckAt = Date.now();
        const nextLatest = r.latest || versionInfo.latest || "";
        if (typeof r.auto_update === "boolean") devAutoUpdate = r.auto_update;
        versionInfo = {
          version: r.version || versionInfo.version || "",
          latest: nextLatest,
          outdated: Array.isArray(r.outdated) ? r.outdated : [],
          machines: Array.isArray(r.machines) ? r.machines : [],
          pending_update: r.pending_update || null,
          update_error: r.update_error || null,
          auto_update: typeof r.auto_update === "boolean" ? r.auto_update : devAutoUpdate,
        };
        const checkFailed = r.check_status === "error" || r.check_status === "timeout" || !r.latest;
        if (r.latest) versionRetries = 0;
        const hubVer = r.version || devPayload?.hub?.version || versionInfo.version || "";
        if (checkFailed) {
          devVerCheck.phase = "failed";
        } else if (isOld(hubVer, r.latest)) {
          devVerCheck.phase = "outdated";
        } else {
          devVerCheck.phase = "latest";
        }
        syncPendingUpdateFromServer(r.pending_update || null, r.update_error || null, { version: r.version });
        renderUpdateEntry();
        const anyOutdatedChanged = !!(devPayload && nextLatest !== prevRenderedLatest) && (
          isOld(devPayload.hub?.version, nextLatest) !== isOld(devPayload.hub?.version, prevRenderedLatest)
          || (devPayload.devices || []).some((d) => d.kind === "machine" && isOld(d.version, nextLatest) !== isOld(d.version, prevRenderedLatest))
        );
        if (devPayload && nextLatest) devPayload.latest = nextLatest;
        if (view === "devices") {
          if (anyOutdatedChanged) {
            loadDevices();
          } else {
            syncHubVersionStatus();
          }
        }
      } catch {
        if (seq !== devVerCheck.reqSeq) return;
        devVerCheck.phase = "failed";
        syncHubVersionStatus();
      } finally {
        if (devVerCheck.inFlight === run) devVerCheck.inFlight = null;
      }
    })();
    devVerCheck.inFlight = run;
    return run;
  }
  const updateRow = (have, latest, cmd, note, id, name) => {
    const hubQueued = id === "" && updateFlow.phase === "queued" && !!updateFlow.pending;
    const effLatest = latest || (hubQueued ? updateFlow.pending.version : "");
    if (!hubQueued && !isOld(have, effLatest)) return "";
    const busy = updateFlow.busy && (id !== "" || !canApplyQueuedAutoUpdate());
    const isMe = busy && updateFlow.currentId === id;
    const st = updateNoteState(id);
    const noteHtml = st
      ? `<div class="update-note ${st.cls}" data-update-note="${esc(id)}"${st.alert ? ' role="alert"' : ""}>${esc(st.text)}</div>`
      : `<div class="update-note" data-update-note="${esc(id)}" hidden></div>`;
    const cancelBtnHtml = id === ""
      ? `<button type="button" class="btn small ghost" data-update-cancel${hubQueued ? "" : " hidden"}${!hubQueued || updateFlow.canceling ? " disabled" : ""}>${esc(updateFlow.canceling ? tx("upd.canceling", "取消中…") : tx("common.cancel", "取消"))}</button>`
      : "";
    return `<div class="update-cmd"><p class="pair-hint">${esc(tx("upd.newVerRow", "有新版本 {ver}。", { ver: effLatest }))}<button class="btn small primary" data-update="${esc(id)}" data-name="${esc(name)}" aria-busy="${isMe ? "true" : "false"}"${busy ? " disabled" : ""}>${updateBtnHtml(id, effLatest)}</button>${cancelBtnHtml}</p>${noteHtml}<p class="pair-hint muted">${esc(tx("upd.manualFallback", "如果自动更新失败或需要手动安装，在这台电脑上运行{note}：", { note: note ? ` (${note})` : "" }))}</p><div class="code"><span>${esc(cmd)}</span><button class="icon-btn" data-copy="${esc(cmd)}" title="${esc(tx("common.copy", "复制"))}"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div></div>`;
  };

  async function loadDevices(restore = null) {
    if (isLoginVisible() || document.hidden) return;
    const body = $("#devices-body");
    const keepTop = !restore && body.clientHeight > 0 ? { scrollTop: body.scrollTop, atBottom: body.scrollHeight - body.scrollTop - body.clientHeight <= AT_BOTTOM_PX } : null;
    let r;
    try { r = await api("/api/devices"); } catch (err) { body.innerHTML = `<p class="panel-intro">${esc(err.message)}</p>`; return; }
    devPayload = r;
    if (typeof r.auto_update === "boolean") {
      devAutoUpdate = r.auto_update;
      versionInfo.auto_update = r.auto_update;
    }
    if (r.pending_update !== undefined || r.update_error !== undefined) {
      syncPendingUpdateFromServer(r.pending_update || null, r.update_error || null, { version: r.hub?.version });
    }
    if (view !== "devices") return;
    const latestVer = effectiveDeviceLatest(r);
    if (r.latest && (!versionInfo.latest || isOld(versionInfo.latest, r.latest))) {
      versionInfo.latest = r.latest;
      if (r.hub?.version) versionInfo.version = r.hub.version;
      if (!devVerCheck.inFlight) checkUpdates();
    }
    const addrs = r.addresses || [];
    if (!addrs.includes(devAddr)) devAddr = addrs[0] || location.origin;
    await Promise.all([reconcilePairKind("browser"), reconcilePairKind("machine")]);
    const fresh = (k) => pairing[k] && pairing[k].expires - Date.now() > 15000;
    if (!fresh("browser")) await newCode("browser").catch(() => {});
    const pb = pairing.browser;
    const phoneURL = pb ? `${devAddr}/?pair=${pb.code}` : "";
    const pm = fresh("machine") ? pairing.machine : null;
    const nodeArgs = pm ? `node --hub ${shq(devAddr)} --code ${shq(pm.code)}` : "";
    const nodeCmd = pm ? `calico ${nodeArgs}` : "";
    const installCmd = pm ? `${INSTALL} ${nodeArgs}` : "";
    const machines = r.devices.filter((d) => d.kind === "machine");
    const browsers = r.devices.filter((d) => d.kind !== "machine");
    const dispName = (d) => String(d?.alias || "").trim() || d?.name || "";
    const hubDisplay = String(r.hub?.alias || "").trim() || r.hub?.name || "";
    const addrSel = addrs.length > 1 ? `<label class="addr-pick">${esc(tx("dev.addrLabel", "用这个地址"))}<select id="dev-addr" data-pick="compact">${addrs.map((a) => `<option ${a === devAddr ? "selected" : ""}>${esc(a)}</option>`).join("")}</select></label>` : "";
    const keepOpen = (pickOpen && pickOpen.id === "dev-addr") || document.activeElement?.id === "dev-addr" || (devHubAddOpen && document.activeElement?.closest?.("#add-hub"));
    if (keepOpen) return; // don't redraw under an open select or a half-typed form
    const devSig = JSON.stringify({
      r,
      latestVer,
      devAddr,
      pbCode: pb?.code || "",
      pmCode: pm?.code || "",
      pbFlash: pairFlash.browser,
      pmFlash: pairFlash.machine,
      hubs: hubs.map((h) => [h.key, h.name, h.url, !!remote.get(h.key)?.online]),
      hubAddOpen: devHubAddOpen,
      upBusy: updateFlow.busy,
      upPhase: updateFlow.phase,
      upCur: updateFlow.currentId,
      upCanceling: updateFlow.canceling,
      upPend: updateFlow.pending ? [updateFlow.pending.version, updateFlow.pending.state, updateFlow.pending.reason, updateFlow.pending.download_state, updateFlow.pending.source] : null,
      upErrs: [...updateFlow.errors.entries()],
      autoUpd: devAutoUpdate,
      autoUpdSaving: devAutoUpdateSaving,
      // Exclude live draft from paint signature to preserve composition.
      renameKey: devRename.key,
    });
    if (body._devSig === devSig && body._devRendered) {
      const bLeft = body.querySelector('[data-pair-left="browser"]');
      if (bLeft && pb) setText(bLeft, left(pb));
      const mLeft = body.querySelector('[data-pair-left="machine"]');
      if (mLeft && pm) setText(mLeft, left(pm));
      bindDevAgentsLayout(body);
      if (restore) restoreSimpleScroll(body, restore);
      return;
    }
    const typed = devHubAddOpen
      ? [...body.querySelectorAll("#add-hub input")].map((i) => (i.type === "checkbox" ? Boolean(i.checked) : i.value))
      : [];
    body._devSig = devSig;
    body._devRendered = true;

    const hubHome = devHomeDisplay(r.hub.home);
    const hubRelease = isRelease(r.hub.version);
    const hubMeta = devMetaHTML([
      hubHome ? `<span class="dev-meta-code is-path">${esc(hubHome)}</span>` : "",
      hubVerTag(r.hub.version, latestVer, INSTALL + " hub"),
      r.hub.herdr ? herdrVerTag(r.hub.herdr_version, r.hub.min_herdr_version || HERDR_MIN_VER) : "",
    ]);
    const hubNote = r.hub.herdr ? "" : `<div class="dev-comp-note">${esc(tx("dev.hubNoHerdr", "没检测到 herdr，这台只当 hub 用"))}</div>`;
    const hubUpgrades = `${updateRow(r.hub.version, latestVer, INSTALL + " hub", tx("dev.hubUpdateNote", "装 hub 时加过 --url 等参数的话照样带上"), "", hubDisplay)}${r.hub.herdr ? herdrUpgradeRow(r.hub.herdr_version, r.hub.min_herdr_version || HERDR_MIN_VER) : ""}`;
    const machineRow = (d) => {
      const homeDisp = devHomeDisplay(d.home);
      const meta = devMetaHTML([
        homeDisp ? `<span class="dev-meta-code is-path">${esc(homeDisp)}</span>` : "",
        d.os ? `<span class="dev-meta-code">${esc(d.os)}</span>` : "",
        verTag(d.version, latestVer, INSTALL + " node"),
        d.online ? herdrVerTag(d.herdr_version, r.hub.min_herdr_version || HERDR_MIN_VER) : "",
        !d.online && d.last_seen ? `<span class="dev-meta-time">${esc(tx("dev.lastSeen", "上次 {time}", { time: when(d.last_seen) }))}</span>` : "",
      ]);
      const stateText = d.online ? tx("common.online", "在线") : tx("dev.offline", "离线");
      const nameDisp = dispName(d);
      const upgrades = `${updateRow(d.version, latestVer, INSTALL + " node", "", d.id, nameDisp)}${d.online ? herdrUpgradeRow(d.herdr_version, r.hub.min_herdr_version || HERDR_MIN_VER) : ""}`;
      return `<li class="dev-comp${d.online ? "" : " is-offline"}">
          <span class="dev-comp-indicator" aria-hidden="true"><span class="dot ${d.online ? "online" : "offline"}"></span></span>
          <div class="dev-comp-main">
            <div class="dev-comp-head">
              <div class="dev-comp-id">${devNameCellHTML("machine", d.id, d.name, d.alias)}</div>
              <div class="dev-comp-right"><span class="dev-comp-state ${d.online ? "is-online" : "is-offline"}">${esc(stateText)}</span><span class="dev-comp-sep" aria-hidden="true"></span><button type="button" class="dev-comp-remove" data-del-dev="${esc(d.id)}" data-name="${esc(nameDisp)}" aria-label="${esc(tx("dev.removeAria", "移除 {name}", { name: nameDisp }))}">${esc(tx("common.remove", "移除"))}</button></div>
            </div>
            ${d.online ? agentsTag(d.agents, "machine:" + d.id) : ""}
            ${meta}
            ${upgrades}
          </div>
        </li>`;
    };

    const otherHubRow = (h) => {
      const on = !!remote.get(h.key)?.online;
      const stateText = on ? tx("common.online", "在线") : tx("dev.unreachable", "连不上");
      const safeUrl = parseSafeHubUrl(h.url);
      const openTip = tx("hub.openAria", "切换到 {name}", { name: h.name });
      const newTabTip = tx("hub.openNewTabAria", "新标签打开 {name}", { name: h.name });
      const openActs = safeUrl
        ? `<a class="dev-hub-open" href="${esc(safeUrl)}" data-hub-switch="${esc(h.key)}" title="${esc(openTip)}" aria-label="${esc(openTip)}">${esc(tx("hub.open", "打开"))}</a><a class="dev-hub-ext" href="${esc(safeUrl)}" target="_blank" rel="noopener noreferrer" data-hub-switch="${esc(h.key)}" data-hub-newtab="1" title="${esc(newTabTip)}" aria-label="${esc(newTabTip)}">${hubSwitchExtSVG()}</a>`
        : "";
      return `<li class="dev-comp${on ? "" : " is-offline"} dev-hub-row">
          <span class="dev-comp-indicator" aria-hidden="true"><span class="dot ${on ? "online" : "offline"}"></span></span>
          <div class="dev-comp-main">
            <div class="dev-comp-head">
              <div class="dev-comp-id"><span class="dev-hub-name">${esc(h.name)}</span></div>
              <div class="dev-comp-right"><span class="dev-comp-state ${on ? "is-online" : "is-offline"}">${esc(stateText)}</span>${openActs}<span class="dev-comp-sep" aria-hidden="true"></span><button type="button" class="dev-comp-remove" data-del-hub="${esc(h.key)}" data-name="${esc(h.name)}" aria-label="${esc(tx("dev.removeAria", "移除 {name}", { name: h.name }))}">${esc(tx("common.remove", "移除"))}</button></div>
            </div>
            <div class="dev-comp-meta"><span class="dev-meta-code is-path">${esc(h.url)}</span></div>
          </div>
        </li>`;
    };

    $("#devices-body").innerHTML = `
      <p class="panel-intro">${tx("dev.introHtml", "Calico 适合放在一台常开的开发机上当 hub：手机、平板和浏览器只连 hub；你的 Mac 等电脑运行 <code>calico node</code> 主动连上来，hub 就能在上面开 agent、看对话、处理确认。不用开端口，也不需要 SSH。")}</p>

      <div class="pair-grid">
        <div class="card pair-card">
          <div class="card-h">${esc(tx("dev.pairPhoneTitle", "连接手机或平板"))}</div>
          <div class="qr-wrap">${pb ? `<img class="qr" alt="${esc(tx("dev.pairQrAlt", "配对二维码"))}" src="/api/qr?text=${encodeURIComponent(phoneURL)}">` : ""}</div>
          <p class="pair-hint">${tx("dev.pairPhoneHintHtml", '用相机扫一下，在浏览器里打开即可，之后可「添加到主屏幕」。<b data-pair-left="browser">{left}</b> 内有效，只能用一次。', { left: pb ? left(pb) : "" })}</p>
          <div class="code"><span>${esc(phoneURL)}</span><button class="icon-btn" data-copy="${esc(phoneURL)}" title="${esc(tx("common.copy", "复制"))}"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div>
          <p class="pair-status${pairFlash.browser ? " is-flash" : ""}" data-pair-status="browser" role="status" aria-live="polite">${esc(pairFlash.browser)}</p>
          <button type="button" class="btn ghost small pair-regen" data-pair-regen="browser"><svg viewBox="0 0 24 24" width="13" height="13" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.34-5.66M20 4v4h-4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>${esc(tx("dev.pairRegen", "换一个"))}</button>
          ${addrSel}
        </div>

        <div class="card pair-card">
          <div class="card-h">${esc(tx("dev.pairMachineTitle", "连接一台电脑"))}</div>
          <p class="pair-hint">${esc(tx("dev.pairMachineIntro", "在那台电脑（macOS / Linux / WSL2）上运行下面命令，下载最新正式版、补装 herdr 并注册后台服务常驻："))}</p>
          ${pm ? `<div class="code big"><span>${esc(installCmd)}</span><button class="icon-btn" data-copy="${esc(installCmd)}" title="${esc(tx("common.copy", "复制"))}"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div>
               <p class="pair-hint">${esc(tx("dev.pairMachineInstalled", "已经装了 calico 的话："))}</p>
               <div class="code"><span>${esc(nodeCmd)}</span><button class="icon-btn" data-copy="${esc(nodeCmd)}" title="${esc(tx("common.copy", "复制"))}"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div>
               <p class="pair-hint">${tx("dev.pairMachineValidHtml", '<b data-pair-left="machine">{left}</b> 内有效，只能用一次。之后它会自动重连。', { left: left(pm) })}</p>
               <p class="pair-status${pairFlash.machine ? " is-flash" : ""}" data-pair-status="machine" role="status" aria-live="polite">${esc(pairFlash.machine)}</p>
               <button type="button" class="btn ghost small pair-regen" data-pair-regen="machine"><svg viewBox="0 0 24 24" width="13" height="13" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.34-5.66M20 4v4h-4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>${esc(tx("dev.pairRegen", "换一个"))}</button>`
             : `<button class="btn primary small" id="new-node-code">${esc(tx("dev.pairMachineGenBtn", "生成连接命令"))}</button>`}
          <p class="pair-hint muted">${esc(tx("dev.pairMachineNetHint", "需要这台电脑能访问该地址（同一内网或 VPN）。"))}</p>
        </div>
      </div>

      <div class="card dev-computers-card"><div class="card-h dev-comp-card-h"><span>${esc(tx("dev.computersTitle", "电脑"))}</span>${hubRelease ? `<div class="dev-auto-upd" title="${esc(tx("dev.autoUpdateTip", "新正式版下载完成后自动安装（跳过开发版与跨大版本）"))}"><span class="dev-auto-upd-lbl" id="dev-auto-upd-lbl">${esc(tx("dev.autoUpdate", "自动更新"))}</span><button type="button" class="switch dev-auto-upd-sw" role="switch" aria-checked="${devAutoUpdate ? "true" : "false"}" aria-labelledby="dev-auto-upd-lbl" data-act="toggle-auto-update"${devAutoUpdateSaving ? " disabled" : ""}></button></div>` : ""}</div><ul class="rows dev-comp-list" role="list">
        <li class="dev-comp${r.hub.herdr ? "" : " is-offline"}">
          <span class="dev-comp-indicator" aria-hidden="true"><span class="dot ${r.hub.herdr ? "online" : "offline"}"></span></span>
          <div class="dev-comp-main">
            <div class="dev-comp-head">
              <div class="dev-comp-id">${devNameCellHTML("hub", "", r.hub.name, r.hub.alias)}<span class="dev-hub-badge">hub</span></div>
              ${r.hub.herdr ? `<div class="dev-comp-right"><span class="dev-comp-state is-online">${esc(tx("common.online", "在线"))}</span></div>` : ""}
            </div>
            ${agentsTag(r.hub.agents, "hub")}
            ${hubNote}
            ${hubMeta}
            ${hubUpgrades}
          </div>
        </li>
        ${machines.map(machineRow).join("")}
      </ul></div>

      <div class="card dev-hubs-card">
        <div class="card-h">
          <span>${esc(tx("dev.otherHubsTitle", "其他 hub"))}</span>
          <button type="button" class="dev-hub-add-btn" data-hub-add-toggle aria-expanded="${devHubAddOpen ? "true" : "false"}" aria-controls="add-hub" aria-label="${esc(tx("dev.addHubOpenAria", "添加其他 hub"))}"${devHubAddOpen ? " hidden" : ""}><svg class="dev-hub-add-ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 3.25v9.5M3.25 8h9.5"/></svg><span>${esc(tx("common.add", "添加"))}</span></button>
        </div>
        ${hubs.length
          ? `<ul class="rows dev-comp-list dev-hub-list" role="list">${hubs.map(otherHubRow).join("")}</ul>`
          : `<p class="dev-hubs-empty"${devHubAddOpen ? " hidden" : ""}>${esc(tx("dev.otherHubsDesc", "连接别的网络里的 Calico hub，在同一侧栏查看"))}</p>`}
        <form id="add-hub" class="hub-add" aria-label="${esc(tx("dev.addHubOpenAria", "添加其他 hub"))}"${devHubAddOpen ? "" : " hidden"}>
          <div class="hub-add-row">
            <label for="add-hub-link" class="visually-hidden">${esc(tx("dev.addHubLinkLabel", "配对链接"))}</label>
            <input id="add-hub-link" class="hub-add-link" name="link" type="text" inputmode="url" enterkeyhint="next" required autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="${esc(tx("dev.addHubLinkPh", "粘贴配对链接"))}">
            <label for="add-hub-name" class="visually-hidden">${esc(tx("dev.addHubNameLabel", "备注名（可选）"))}</label>
            <input id="add-hub-name" class="hub-add-name" name="name" type="text" maxlength="30" autocomplete="off" enterkeyhint="done" placeholder="${esc(tx("dev.addHubNamePh", "备注名（可选）"))}">
            <div class="hub-add-acts">
              <button type="button" class="dev-hub-cancel" data-hub-add-cancel>${esc(tx("common.cancel", "取消"))}</button>
              <button type="submit" class="dev-hub-submit">${esc(tx("common.add", "添加"))}</button>
            </div>
          </div>
          <label class="hub-add-mutual" for="add-hub-mutual">
            <input id="add-hub-mutual" class="hub-add-mutual-chk" name="mutual" type="checkbox" checked>
            <span>${esc(tx("dev.addHubMutual", "同时将本机加入对方切换列表"))}</span>
          </label>
        </form>
      </div>

      <div class="card"><div class="card-h">${esc(tx("dev.browsersTitle", "手机和浏览器"))}</div><ul class="rows">
        ${browsers.length ? browsers.map((d) => `<li class="row dev-row">
          <span class="dot unknown"></span>
          <div><div class="meta">${devNameCellHTML("device", d.id, d.name, d.alias)}${d.current ? `<span class="tag">${esc(tx("dev.currentTag", "当前"))}</span>` : ""}<span>${esc(tx("dev.recentSeen", "最近 {time}", { time: when(d.last_seen) }))}</span></div></div>
          <button class="btn ghost small" data-del-dev="${esc(d.id)}" data-name="${esc(dispName(d))}">${esc(tx("common.remove", "移除"))}</button></li>`).join("")
        : `<li class="empty-row">${esc(tx("dev.browsersEmpty", "还没有配对过的手机。用访问令牌登录的浏览器不在这里列出。"))}</li>`}
      </ul></div>`;
    if (devHubAddOpen && typed.length) {
      body.querySelectorAll("#add-hub input").forEach((i, n) => {
        if (i.type === "checkbox") {
          if (typeof typed[n] === "boolean") i.checked = typed[n];
        } else {
          i.value = typed[n] || "";
        }
      });
    }
    bindDevAgentsLayout(body);
    if (restore) restoreSimpleScroll(body, restore);
    else if (keepTop && !keepTop.atBottom) { markProgrammaticScroll(); body.scrollTop = keepTop.scrollTop; }
  }

  $("#devices-body").addEventListener("change", (e) => {
    if (e.target.id === "dev-addr") { devAddr = e.target.value; store.set("pairAddr", devAddr); e.target.blur(); loadDevices(); }
  });
  $("#devices-body").addEventListener("input", (e) => {
    if (e.target?.id === "add-hub-link" && e.target.getAttribute?.("aria-invalid") === "true") {
      e.target.removeAttribute("aria-invalid");
    }
  });
  function isLoopbackHostname(host) {
    const h = String(host || "").trim().toLowerCase().replace(/^\[|\]$/g, "");
    return !h || h === "localhost" || h === "::1" || h === "0.0.0.0" || h.endsWith(".localhost") || /^127(?:\.\d{1,3}){3}$/.test(h);
  }
  function resolveLocalHubUrlForPeer(peerUrl, candidates = []) {
    const peerSafe = parseSafeHubUrl(peerUrl);
    if (!peerSafe) return { ok: false, reason: "no-url", url: "" };
    const peerU = new URL(peerSafe);
    const peerLb = isLoopbackHostname(peerU.hostname), peerHttps = peerU.protocol === "https:";
    const seen = new Set();
    let sawMixed = false, fbLb = "";
    for (const raw of candidates) {
      const safe = parseSafeHubUrl(raw);
      if (!safe || safe === peerSafe || seen.has(safe)) continue;
      seen.add(safe);
      const u = new URL(safe), isLb = isLoopbackHostname(u.hostname);
      if (!peerLb && isLb) continue;
      if (peerHttps && u.protocol !== "https:") { sawMixed = true; continue; }
      if (!isLb) return { ok: true, reason: "", url: safe };
      if (!fbLb) fbLb = safe;
    }
    if (peerLb && fbLb) return { ok: true, reason: "", url: fbLb };
    return { ok: false, reason: sawMixed ? "mixed-proto" : "no-url", url: "" };
  }
  async function registerLocalHubOnPeer(peerUrl, peerToken, peerHost, { candidates = [], localName = "", peerName = "" } = {}) {
    const peerSafe = parseSafeHubUrl(peerUrl), tokB = String(peerToken || "").trim();
    if (!peerSafe || !tokB) return { ok: false, reason: "failed" };
    const resolved = resolveLocalHubUrlForPeer(peerSafe, candidates);
    if (!resolved.ok) return { ok: false, reason: resolved.reason };

    let localDevId = "", localTok = "";
    try {
      const code = String((await api("/api/pair/new", { body: { kind: "browser" } }))?.code || "").trim();
      if (!code) return { ok: false, reason: "failed" };
      const peerLabel = String(peerName || "").trim() || String(peerHost || new URL(peerSafe).host).trim();
      const pairRes = await fetch("/api/pair", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "same-origin", // a gateway in front of this Hub wants its cookie
        body: JSON.stringify({ code, kind: "browser", name: "Hub · " + peerLabel, want_token: true }),
      });
      const pairData = await pairRes.json().catch(() => ({}));
      if (!pairRes.ok || !pairData?.token) return { ok: false, reason: "failed" };
      localDevId = String(pairData.id || "").trim();
      localTok = String(pairData.token || "").trim();
    } catch { return { ok: false, reason: "failed" }; }

    const cleanup = () => { if (localDevId) api(`/api/devices/${encodeURIComponent(localDevId)}/delete`, { body: {} }).catch(() => {}); };
    const t = timeoutSignal(5000);
    try {
      const regRes = await fetch(peerSafe + "/api/hubs/register", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Authorization": "Bearer " + tokB },
        credentials: "omit",
        body: JSON.stringify({
          name: String(localName || currentHubDisplayName() || "").trim().slice(0, 30),
          url: resolved.url,
          token: localTok,
        }),
        signal: t.signal,
      });
      if (regRes?.ok) return { ok: true, reason: "", url: resolved.url };
      cleanup();
      return { ok: false, reason: (regRes && (regRes.status === 404 || regRes.status === 405)) ? "old-peer" : "failed" };
    } catch {
      cleanup();
      return { ok: false, reason: "failed" };
    } finally { t.clear(); }
  }

  $("#devices-body").addEventListener("submit", async (e) => {
    if (e.target.id !== "add-hub") return;
    e.preventDefault();
    const f = e.target;
    const linkEl = f.link || f.querySelector?.('[name="link"]');
    const nameEl = f.name || f.querySelector?.('[name="name"]');
    const mutualEl = f.mutual || f.querySelector?.('[name="mutual"]');
    const btn = f.querySelector?.('button[type="submit"]') || f.querySelector?.("button");
    const cancelBtn = f.querySelector?.("[data-hub-add-cancel]");
    const wantMutual = Boolean(mutualEl?.checked);
    const failInvalid = (msg) => {
      linkEl?.setAttribute?.("aria-invalid", "true");
      linkEl?.focus?.();
      toast(msg, "attn");
    };
    let u;
    try { u = new URL(String(linkEl?.value || "").trim()); } catch { failInvalid(tx("dev.errBadUrl", "链接不对：要以 http:// 或 https:// 开头")); return; }
    if (u.protocol !== "http:" && u.protocol !== "https:") { failInvalid(tx("dev.errBadUrl", "链接不对：要以 http:// 或 https:// 开头")); return; }
    const code = u.searchParams.get("pair");
    if (!code) { failInvalid(tx("dev.errNoPair", "链接里没有配对码（?pair=…），在那个 hub 的「设备」页复制「连接手机或平板」下面的链接")); return; }
    const url = (u.origin + u.pathname).replace(/\/+$/, "");
    if (parseSafeHubUrl(url) === currentHubBaseUrl()) { failInvalid(tx("dev.errSameHub", "这就是当前这个 hub")); return; }
    if (location.protocol === "https:" && u.protocol === "http:") { failInvalid(tx("dev.errMixedProto", "这个页面是 https，浏览器不让它连 http 的 hub")); return; }
    linkEl?.removeAttribute?.("aria-invalid");
    if (btn) btn.disabled = true;
    if (cancelBtn) cancelBtn.disabled = true;
    if (mutualEl) mutualEl.disabled = true;
    try {
      let res;
      try {
        res = await fetch(url + "/api/pair", { method: "POST", headers: { "Content-Type": "application/json" }, credentials: "omit",
          body: JSON.stringify({ code, kind: "browser", name: "hub " + location.host, want_token: true }) });
      } catch { throw new Error(tx("dev.errCantReach", "这个浏览器连不上 {url}（或者它还是旧版本，不允许跨站访问）", { url })); }
      const d = await res.json().catch(() => ({}));
      if (!res.ok || !d.token) throw new Error(d.error || (res.ok ? tx("dev.errOldHub", "那个 hub 是旧版本，先升级到 v0.2.4") : res.statusText));
      const key = "h" + Math.random().toString(36).slice(2, 8);
      const name = String(nameEl?.value || "").trim().slice(0, 30) || u.hostname.split(".")[0];
      const next = [...hubs, { key, name, url, token: d.token }];
      hubs = (await api("/api/hubs", { body: { hubs: next } })).hubs;
      setHubAddOpen(false, { reset: true, restoreFocus: false });
      if (wantMutual) {
        const mutRes = await registerLocalHubOnPeer(url, d.token, u.host, {
          candidates: [currentHubBaseUrl(), devAddr, ...(devPayload?.addresses || [])],
          localName: currentHubDisplayName(),
          peerName: name,
        });
        const mutMsgs = {
          "mixed-proto": ["dev.addedHubMutualMixed", "已添加 {name}（本机为 HTTP 地址，无法自动加入 HTTPS 对方列表）"],
          "no-url": ["dev.addedHubMutualNoUrl", "已添加 {name}（未能推导出对方可访问的本机地址，可在对方设备页手动添加）"],
          "old-peer": ["dev.addedHubMutualOldPeer", "已添加 {name}（对方版本较旧，暂不支持自动反向加入）"],
        };
        if (mutRes.ok) {
          toast(tx("dev.addedHubMutualOk", "已添加 {name}，并同步将本机加入对方切换列表", { name }));
        } else {
          const [k, fb] = mutMsgs[mutRes.reason] || ["dev.addedHubMutualFailed", "已添加 {name}（未能自动加入对方切换列表，可在对方设备页手动添加）"];
          toast(tx(k, fb, { name }), "attn");
        }
      } else {
        toast(tx("dev.addedHub", "已添加 {name}", { name }));
      }
      await loadHubs();
      setTimeout(loadExternal, 1500);
      loadDevices();
    } catch (err) { toast(err.message, "attn"); }
    finally {
      if (btn) btn.disabled = false;
      if (cancelBtn) cancelBtn.disabled = false;
      if (mutualEl) mutualEl.disabled = false;
    }
  });
  $("#devices-body").addEventListener("click", async (e) => {
    const hubLink = e.target.closest?.("a[data-hub-switch]");
    if (hubLink) {
      handleHubSwitchClick(e, hubLink);
      return;
    }
    const b = e.target.closest("button");
    if (!b) return;
    try {
      if (b.dataset.copy) { await copy(b.dataset.copy); flashCopyButtonOk(b, 1500); toast(tx("common.copied", "已复制"), "ok"); }
      else if (b.dataset.devRename) { await startDevRename(b.dataset.devRename); }
      else if (b.dataset.devAgentsToggle !== undefined) { toggleDevAgents(b); }
      else if (b.dataset.hubAddToggle !== undefined) { setHubAddOpen(!devHubAddOpen, { focus: true }); }
      else if (b.dataset.hubAddCancel !== undefined) { setHubAddOpen(false, { reset: true, restoreFocus: true }); }
      else if (b.dataset.verRecheck !== undefined) {
        if (b.getAttribute("aria-disabled") === "true") return;
        triggerDeviceVersionCheck({ force: true });
      }
      else if (b.dataset.act === "toggle-auto-update") {
        await toggleAutoUpdate(b);
      }
      else if (b.dataset.updateCancel !== undefined) {
        await cancelQueuedUpdate();
      }
      else if (b.id === "new-node-code") { await newCode("machine"); loadDevices(); }
      else if (b.dataset.pairRegen) {
        const kind = b.dataset.pairRegen === "machine" ? "machine" : "browser";
        b.disabled = true;
        try {
          await rotatePairKind(kind);
          loadDevices();
        } finally { b.disabled = false; }
      }
      else if (b.dataset.update !== undefined) {
        if (updateFlow.busy && (b.dataset.update !== "" || !canApplyQueuedAutoUpdate())) return;
        const id = b.dataset.update, name = b.dataset.name || (id || "hub");
        updateFlow.busy = true;
        updateFlow.phase = "updating";
        updateFlow.scope = "single";
        updateFlow.targetVersion = versionInfo.latest || updateFlow.pending?.version;
        updateFlow.total = 1;
        updateFlow.index = 1;
        updateFlow.currentId = id;
        updateFlow.currentName = name;
        updateFlow.failedId = "";
        updateFlow.failedMachine = "";
        updateFlow.error = "";
        updateFlow.errors.delete(id);
        renderUpdateEntry();
        try {
          if (!id) {
            if (await requestHubUpdate(updateFlow.targetVersion)) return;
          } else {
            const qs = "?" + new URLSearchParams({ machine: id });
            const r = await api("/api/update" + qs, UPDATE_REQ_OPTS);
            if (!r.latest) {
              toast(tx("upd.updatedRestarting", "已更新到 {ver}，正在重启", { ver: r.version }));
              await waitForNodesReconnect(r.version || versionInfo.latest);
              return;
            }
          }
          toast(tx("upd.alreadyLatestOne", "已经是最新版"));
          resetUpdateFlow();
          await checkUpdates();
          loadDevices();
        } catch (err) {
          if (!id && hubRestartWaitInFlight) return;
          const msg = cleanUpdateError(err);
          updateFlow.busy = false;
          updateFlow.phase = "failed";
          updateFlow.failedId = id;
          updateFlow.failedMachine = name;
          updateFlow.error = msg;
          updateFlow.errors.set(id, msg);
          renderUpdateEntry();
          toast(tx("upd.machineFailed", "更新 {name} 失败：{msg}", { name, msg }), "attn");
          checkUpdates();
        }
      }
      else if (b.dataset.delHub) {
        if (!await askUser({ icon: "close", title: tx("dev.rmHubConfirm", "不再显示「{name}」的会话？", { name: b.dataset.name }),
          text: [tx("dev.rmHubNote", "那个 hub 本身不受影响。")], ok: tx("common.remove", "移除") })) return;
        hubs = (await api("/api/hubs", { body: { hubs: hubs.filter((h) => h.key !== b.dataset.delHub) } })).hubs;
        await loadHubs(); loadExternal(); loadHistory(); loadDevices();
      }
      else if (b.dataset.delDev) {
        const rk = devRename.key ? devRenameParseKey(devRename.key) : null;
        if (rk && rk.id === b.dataset.delDev) {
          clearTimeout(devRename.timer);
          devRename.timer = 0;
          devRename.key = "";
          devRename.draft = "";
          devRename.busy = false;
        }
        if (!await askUser({ icon: "trash", danger: true, title: tx("dev.rmDevConfirm", "移除「{name}」？", { name: b.dataset.name }),
          text: [tx("dev.rmDevNote", "它需要重新配对才能再连进来。")], ok: tx("dev.rmDevOk", "移除设备") })) return;
        devAgentsExpanded.delete("machine:" + b.dataset.delDev);
        await api(`/api/devices/${encodeURIComponent(b.dataset.delDev)}/delete`, { body: {} });
        loadDevices();
      }
    } catch (err) { toast(err.message, "attn"); }
  });

  $("#devices-body").addEventListener("submit", async (e) => {
    const form = e.target.closest?.("[data-dev-rename-form]");
    if (!form) return;
    e.preventDefault();
    const key = form.dataset.devRenameForm;
    const inp = form.querySelector(".dev-rename-input");
    const ime = trackIME(inp);
    if (isIMEComposing(e, ime)) return; // let the IME confirm the composition
    await commitDevRename(key, true);
  });
  $("#devices-body").addEventListener("keydown", (e) => {
    const addHubForm = e.target?.closest?.("#add-hub");
    if (addHubForm) {
      if (e.key === "Escape") {
        const ime = e.target?.tagName === "INPUT" ? trackIME(e.target) : null;
        if (ime && isIMEComposing(e, ime)) return;
        e.preventDefault();
        e.stopPropagation();
        setHubAddOpen(false, { reset: true, restoreFocus: true });
        return;
      }
      if (e.key === "Enter" && e.target?.tagName === "INPUT") {
        const ime = trackIME(e.target);
        if (isIMEComposing(e, ime) || isPostCompositionSafariEnter(e, ime)) {
          e.preventDefault();
        }
      }
      return;
    }
    const inp = e.target?.closest?.(".dev-rename-input");
    if (!inp) return;
    const key = inp.dataset.devRenameInput;
    const ime = trackIME(inp);
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      cancelDevRename(key);
      return;
    }
    if (e.key === "Enter" && (isIMEComposing(e, ime) || isPostCompositionSafariEnter(e, ime))) {
      e.preventDefault();
    }
  });
  $("#devices-body").addEventListener("focusout", (e) => {
    const inp = e.target?.closest?.(".dev-rename-input");
    if (!inp) return;
    const key = inp.dataset.devRenameInput;
    clearTimeout(devRename.timer);
    devRename.timer = setTimeout(() => { commitDevRename(key, true); }, 80);
  });

  // Clipboard API needs a secure context; plain-http LAN addresses fall back.
  async function copy(text) {
    if (!await copyText(text)) throw new Error(tx("common.copyFailed", "复制失败"));
  }
