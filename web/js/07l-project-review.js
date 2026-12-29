  // Opened from the project output preview or a reply. Keep all reads, drafts and
  // send actions tied to the selected immutable version, even when the live path changes.
  const porDlg = $("#por-modal");
  let por;
  const porCurrent = (state) => por === state && porDlg.open && (state.reply ? sameReplySession(state.reply) : state.pid === po.pid);
  const porURL = (pid, id) => poPath(pid) + "/" + encodeURIComponent(id) + "/review";
  const porTime = (v) => new Date(v.captured).toLocaleString();
  const porLabel = (v) => `v${v.n} · ${paBase(v.path)} · ${porTime(v)}`;
  const porLoading = () => `<p class="por-hint">${esc(tx("common.loading", "加载中…"))}</p>`;
  const porButton = (action, text, options = "") => `<button type="button" class="btn" data-por="${action}" ${options}>${esc(text)}</button>`;

  // One small index per open conversation, shared by all visible cards. The
  // project list can arrive after the transcript, and capture after a reply.
  let replyOutputs;
  function replyProjectSession(session = fileContextSession()) {
    const row = projRowOf(session);
    if (row || !session?.session || session.hub) return row;
    const key = projSessKey(session);
    return projUI.archived.find((x) => projSessKey(x) === key) || null;
  }
  function sameReplySession(row) {
    const now = replyProjectSession();
    return now?.sid === row.sid && now.project === row.project;
  }
  // Split panes navigate via replaceHash and route(), without hashchange.
  function syncReplyOutputRoute() {
    if (replyOutputs && !sameReplySession(replyOutputs.row)) replyOutputs = null;
    if (por?.reply && !sameReplySession(por.reply)) porDlg.close();
  }
  function syncReplyOutputReviews(retry = true) {
    syncReplyOutputRoute();
    const thread = view === "pane" ? $("#thread") : view === "ext" ? $("#x-thread") : null;
    if (!thread) return;
    if (view === "ext" && extCur?.startsWith("s:")) syncReplyReference(thread);
    const row = replyProjectSession();
    if (row === replyOutputs?.row && !replyOutputs.failed) return;
    for (const card of thread.querySelectorAll(".reply-output[data-review-seen]")) hydrateReplyOutputReview(card, retry);
  }
  async function hydrateReplyOutputReview(card, retry = true) {
    const slot = card.querySelector(".reply-output-review"), row = replyProjectSession();
    if (!slot) return;
    card.dataset.reviewSeen = "1";
    if (!row?.project || !row.sid || (row.machine || "") !== card.dataset.outputMachine) {
      slot.hidden = true;
      return;
    }
    const at = Number(card.dataset.outputAt);
    if (row !== replyOutputs?.row || replyOutputs.failed || at > replyOutputs.time || Date.now() - replyOutputs.time > 30000) {
      const url = "/api/super/projects/" + encodeURIComponent(row.project) + "/reply-outputs?sid=" + encodeURIComponent(row.sid);
      replyOutputs = { row, time: Math.max(Date.now(), at || 0), data: projApi(url) };
    }
    const index = replyOutputs;
    // One delayed read for live deliveries whose background snapshot is
    // still being recorded. Old transcripts never poll.
    if (retry && !index.timer && at && Math.abs(at - Date.now()) < 60000) index.timer = setTimeout(() => {
      if (replyOutputs !== index || !sameReplySession(row)) return;
      replyOutputs = null;
      syncReplyOutputReviews(false);
    }, 2000);
    let data;
    try { data = await index.data; } catch { index.failed = true; return; }
    if (!card.isConnected || !sameReplySession(row)) return;
    if (index !== replyOutputs) return hydrateReplyOutputReview(card, false);
    if (data.machine !== (row.machine || "")) { slot.hidden = true; return; }
    const path = card.dataset.outputPath, home = data.homes.find((h) => h && path.startsWith(h + "/"));
    const key = home ? "~" + path.slice(home.length) : path;
    const x = data.outputs.find((a) => a.path === key);
    if (!x) { slot.hidden = true; return; }
    const n = x.saved;
    slot.innerHTML = (n ? `<small title="${esc(tx("review.replySavedTip", "此会话在该路径已保存 {n} 版。正文预览显示当前文件。", { n }))}">${esc(tx("review.replySaved", "{n} 版", { n }))}</small>` : "")
      + `<button type="button" data-output-review="notes">${esc(tx("review.notes", "批注"))}</button>`
      + `<button type="button" data-output-review="compare">${esc(tx("review.shortCompare", "对比"))}</button>`;
    slot.hidden = false;
    slot.onclick = (e) => {
      const action = e.target.closest("[data-output-review]")?.dataset.outputReview;
      if (action && sameReplySession(row)) porOpen({ x, reply: row, at, compare: action === "compare" });
    };
  }
  function porError(error) {
    switch (error?.message) {
      case "size": return tx("review.size", "文件过大。HTML 最多 5 MB，文本 1 MB，图片 20 MB。");
      case "quota": return tx("review.quota", "快照存储已满（512 MiB），没有可回收的无批注旧版。已保存的版本仍可查看。");
      case "format": return tx("review.format", "文件格式不支持，请使用 UTF-8 文本或图片。");
      case "missing": return tx("review.missing", "此产物或版本已不在项目中。");
      case "invalid": return tx("review.invalid", "单版最多 100 条批注，每条最多 3,000 字。");
      case "sending": return tx("review.sending", "另一页正在发送。若页面已关闭，请先核对来源会话，稍后再试。");
      case "conflict": return tx("review.conflict", "批注已在别处更新。请复制未保存的内容，重新打开后再试。");
      case "unavailable": return tx("review.unavailable", "无法保存此文件，可能已移动、无权访问或设备离线。");
      default: return error?.message || tx("common.loadFailed", "加载失败");
    }
  }

  async function porOpen({ x, latest, reply, at, compare = false }) {
    const pid = reply ? reply.project : po.pid;
    const url = porURL(pid, x.id) + (reply ? "?sid=" + encodeURIComponent(reply.sid) : "");
    const state = por = { url, pid, reply, at, compare, x, versions: [], seq: 0 };
    porDlg.innerHTML = `<header><h3 id="por-title">${esc(poName(x))}</h3>
      <nav>${porButton("notes", tx("review.notes", "批注"))}${porButton("compare", tx("review.compare", "版本对比"))}</nav>
      <button type="button" class="icon-btn" data-por="close" aria-label="${esc(tx("common.close", "关闭"))}">${PROJ_X_SVG}</button></header>
      <div id="por-error" role="alert"></div><div id="por-main">${porLoading()}</div>`;
    porDlg.showModal();
    try {
      const { versions } = await api(state.url, { local: true });
      if (!porCurrent(state)) return;
      porVersions(state, versions);
      // Opening the newest local output for review also works for deliveries
      // from before snapshots. It is saved as captured now, never backdated.
      if (!versions.some((v) => v.artifact === x.id) && latest && !x.machine) await porCapture(state);
      else porShow(state);
    } catch (e) {
      if (porCurrent(state)) { porShow(state); $("#por-error").textContent = porError(e); }
    }
  }

  function porVersions(state, versions, id) {
    versions.forEach((v, i) => { v.n = versions.length - i; });
    state.versions = versions;
    const own = versions.filter((v) => v.artifact === state.x.id && (!state.reply || projSessKey(v.source) === projSessKey(state.reply)));
    // Unchanged deliveries reuse a snapshot. Capture order can differ from
    // delivery order, and manual saves only count from the time they were made.
    const time = (v) => v.delivered || v.captured;
    let match;
    if (state.at) for (const v of own) {
      if (v.delivered === state.at) { match = v; break; }
      if (time(v) <= state.at && (!match || time(v) > time(match))) match = v;
    }
    state.v = versions.find((v) => v.id === id) || match || own[0];
    const i = state.reply ? own.indexOf(state.v) : -1;
    state.base = i >= 0 && own.length > 1 ? own[i + 1] || own[i - 1]
      : state.v && (versions.find((v) => v.n < state.v.n) || versions.find((v) => v !== state.v));
    if (state.compare && state.base && state.base.n > state.v.n) [state.v, state.base] = [state.base, state.v];
  }

  async function porCapture(state) {
    const url = state.v && state.v.artifact !== state.x.id ? porURL(state.pid, state.v.artifact) : state.url;
    const { id } = await api(url, { local: true, body: { capture: true } });
    const { versions } = await api(state.url, { local: true });
    if (!porCurrent(state)) return;
    porVersions(state, versions, id);
    if (state.reply) { replyOutputs = null; syncReplyOutputReviews(false); }
    porShow(state);
  }

  function porRead(state, v) {
    return api(state.url + (state.reply ? "&" : "?") + "version=" + v.id, { local: true });
  }

  function porSelect(state, key, selected, label) {
    return `<label><span>${esc(label)}</span><select data-por-version="${key}" data-title="${esc(label)}" title="${esc(label)}">`
      + state.versions.map((v) => `<option value="${v.id}"${v === selected ? " selected" : ""}>${esc(porLabel(v))}</option>`).join("") + "</select></label>";
  }

  function porDispose(state) {
    if (pickOpen && porDlg.contains(pickOpen)) closePick();
    state.detach?.();
    state.resize?.disconnect();
    state.port?.close();
    Object.assign(state, { port: null, tool: "", edit: null, items: [], missing: [] });
  }

  async function porShow(state) {
    porDispose(state);
    const { v, base, compare } = state, seq = ++state.seq;
    $("#por-error").textContent = "";
    for (const b of porDlg.querySelectorAll("nav button")) b.setAttribute("aria-pressed", b.dataset.por === (compare ? "compare" : "notes"));
    const pair = compare && base;
    const retention = esc(tx("review.retention", "快照共用 512 MiB。空间不足时优先清理已被替代的内容，再清理最早的快照。保留含批注或正在发送的版本，源文件不受影响。"));
    $("#por-title").textContent = poName(v && (state.reply ? v : poFind(v.artifact)) || state.x);
    $("#por-main").innerHTML = `<div class="por-controls">`
      + (pair ? porSelect(state, "base", base, tx("review.before", "旧版")) : "")
      + (v ? porSelect(state, "v", v, pair ? tx("review.after", "新版") : tx("review.snapshot", "已保存版本")) : "")
      + porButton("capture", tx("review.capture", "保存当前文件"), `title="${esc(v?.path || state.x.path)}\n${retention}" aria-description="${retention}"`) + "</div>"
      + `<div id="por-body">${porLoading()}</div>`;
    const body = $("#por-body");
    if (!v || (compare && !base)) {
      body.innerHTML = `<p class="por-hint">${esc(!v
        ? tx("review.noSnapshot", "还没有快照。可保存当前文件后添加批注，旧交付的内容无法补录。")
        : tx("review.needPair", "还需要一个版本。再次交付或保存修改后的文件，就能对比两版。"))}</p>`;
      return;
    }
    try {
      const [viewer, current, old] = await Promise.all([ensureAppViewerLoaded(), porRead(state, v), pair && porRead(state, base)]);
      if (!porCurrent(state) || seq !== state.seq) return;
      state.viewer = viewer;
      if (pair) viewer.porCompare(state, old, current);
      else viewer.porNotes(state, current);
    } catch (e) {
      if (!porCurrent(state) || seq !== state.seq) return;
      body.innerHTML = `<p class="por-hint">${esc(porError(e))} ${porButton("retry", tx("common.retry", "重试"))}</p>`;
    }
  }

  async function porSave(state, notes, action) {
    const { v } = state;
    const result = await api(state.url, { local: true, body: { version: v.id, revision: v.revision, notes, action } });
    if (result?.revision !== v.revision + 1) throw new Error("conflict");
    Object.assign(v, { notes, revision: result.revision });
    state.edit = null;
    if (por === state && action !== "reserve") state.viewer.porList(state);
  }

  async function porSend(state) {
    const { v } = state, notes = v.notes, drafts = notes.filter((n) => !n.sent);
    if (!drafts.length || !v.source || state.edit || drafts.some((n) => n.check)) return;
    const message = state.viewer.porMessage(state, drafts);
    // Persist the uncertainty before dispatch. Even if this page disappears
    // before release, neither reopening nor an expired lease permits a resend.
    const pending = notes.map((n) => n.sent ? n : { ...n, check: true });
    await porSave(state, pending, "reserve");
    if (por !== state) return porSave(state, notes, "release");
    let error;
    try {
      await sendProjectReview(v.source, message);
    } catch (err) {
      error = err;
    }
    const result = error ? (error.reviewRefused ? notes : pending) : notes.map((n) => ({ ...n, sent: true }));
    try { await porSave(state, result, "release"); }
    catch (err) {
      if (por === state) state.viewer.porList(state);
      if (error) throw err;
      throw new Error(tx("review.sentConflict", "批注已发送，但未能同步发送状态。请核对来源会话，避免重复发送。"));
    }
    if (error) throw error;
  }

  async function porResolve(state, received) {
    const { v } = state;
    if (state.edit || !v.notes.some((n) => n.check)) return;
    if (!received && !await askUser({
      icon: "restart", danger: true, title: tx("review.confirmMissing", "已核对来源会话，确认未收到这些批注吗？"),
      ok: tx("review.confirmRestore", "确认恢复草稿"),
    })) return;
    if (por !== state) return;
    // Resolve just the reserved batch. Other drafts created later stay drafts.
    await porSave(state, v.notes.map((n) => n.check ? { ...n, check: false, sent: received } : n));
  }

  porDlg?.addEventListener("change", (e) => {
    const state = por, key = e.target.dataset.porVersion;
    if (!state || state.busy || state.edit || !key) return;
    const version = state.versions.find((v) => v.id === Number(e.target.value));
    if (!version) return;
    const other = key === "v" ? "base" : "v";
    if (state[other] === version) state[other] = state[key];
    state[key] = version;
    porShow(state);
  });

  porDlg?.addEventListener("click", async (e) => {
    const state = por, b = e.target.closest("[data-por]");
    if (!state || !b || b.disabled || state.busy) return;
    const action = b.dataset.por, { v, edit } = state;
    const item = state.items?.[Number(b.closest("article")?.id.slice("por-note-".length))];
    $("#por-error").textContent = "";
    switch (action) {
      case "close": porDlg.close(); return;
      case "source": porDlg.close(); povHand(() => projEnterSession(v.source)); return;
      case "check": $("#por-check")?.scrollIntoView({ block: "nearest" }); return;
      case "notes": case "compare":
        state.compare = action === "compare";
        if (state.compare && state.base && state.base.n > v.n) [state.v, state.base] = [state.base, v];
        porShow(state); return;
      case "retry": porShow(state); return;
      case "new": case "old":
        $(".por-pair").dataset.side = action;
        for (const el of porDlg.querySelectorAll(".por-pair button")) el.setAttribute("aria-pressed", el === b);
        return;
      case "narrow": b.setAttribute("aria-pressed", $("#por-frame").classList.toggle("narrow")); return;
      case "element": case "area": case "point":
        state.viewer.porTool(state, state.tool === action ? "" : action); return;
      case "focus": if (item.anchor) state.port?.postMessage({ focus: item.anchor }); return;
      case "edit": case "cancel":
        state.edit = action === "edit" ? item.note : null;
        state.viewer.porTool(state, ""); return;
    }
    state.busy = true;
    $("#por-main").inert = true;
    try {
      if (action === "capture") await porCapture(state);
      else if (action === "save" && edit) {
        const text = $("#por-text").value.trim();
        if (!text) { $("#por-error").textContent = tx("review.required", "请先填写批注。"); return; }
        const note = { ...edit, text, id: edit.id || newOpId() };
        await porSave(state, edit.id ? v.notes.map((n) => n === edit ? note : n) : [...v.notes, note]);
      } else if (action === "delete" && item) await porSave(state, v.notes.filter((n) => n !== item.note));
      else if (action === "send") await porSend(state);
      else if (action === "received" || action === "restore") await porResolve(state, action === "received");
    } catch (err) {
      if (por === state) $("#por-error").textContent = porError(err);
    } finally {
      state.busy = false;
      if (por === state) $("#por-main").inert = false;
    }
  });
  porDlg?.addEventListener("cancel", (e) => { if (por?.busy) e.preventDefault(); });
  porDlg?.addEventListener("close", () => {
    if (!por || porDlg.open) return;
    porDispose(por);
    por = null;
    porDlg.replaceChildren();
  });
