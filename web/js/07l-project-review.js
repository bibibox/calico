  // The viewer owns the selected versions and drafts. The shell can close
  // while the review is loading or a write is in flight.
  const porTime = (v) => new Date(v.captured).toLocaleString();
  const porLabel = (v) => `v${v.n} · ${paBase(v.path)} · ${porTime(v)}`;

  async function porStart(state, versions) {
    porVersions(state, versions);
    // Opening the newest local output for review also works for deliveries
    // from before snapshots. It is saved as captured now, never backdated.
    if (versions.some((v) => v.artifact === state.x.id) || !state.latest || state.x.machine) return porShow(state);
    try { await porCapture(state); }
    catch (err) {
      if (porCurrent(state)) { porShow(state); $("#por-error").textContent = porError(err); }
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
    if (state.reply) refreshReplyOutputReviews();
    porShow(state);
  }

  function porRead(state, v) {
    return api(state.url + (state.reply ? "&" : "?") + "version=" + v.id, { local: true });
  }

  function porSelect(state, key, selected, label) {
    return `<label><span>${esc(label)}</span><select data-por-version="${key}" data-title="${esc(label)}" title="${esc(label)}">`
      + state.versions.map((v) => `<option value="${v.id}"${v === selected ? " selected" : ""}>${esc(porLabel(v))}</option>`).join("") + "</select></label>";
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
      const [current, old] = await Promise.all([porRead(state, v), pair && porRead(state, base)]);
      if (!porCurrent(state) || seq !== state.seq) return;
      if (pair) porCompare(state, old, current);
      else porNotes(state, current);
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
    if (porCurrent(state) && action !== "reserve") porList(state);
  }

  async function porSend(state) {
    const { v } = state, notes = v.notes, drafts = notes.filter((n) => !n.sent);
    if (!drafts.length || !v.source || state.edit || drafts.some((n) => n.check)) return;
    const message = porMessage(state, drafts);
    // Persist the uncertainty before dispatch. Even if this page disappears
    // before release, neither reopening nor an expired lease permits a resend.
    const pending = notes.map((n) => n.sent ? n : { ...n, check: true });
    await porSave(state, pending, "reserve");
    if (!porCurrent(state)) return porSave(state, notes, "release");
    let error;
    try {
      await sendProjectReview(v.source, message);
    } catch (err) {
      error = err;
    }
    const result = error ? (error.reviewRefused ? notes : pending) : notes.map((n) => ({ ...n, sent: true }));
    try { await porSave(state, result, "release"); }
    catch (err) {
      if (porCurrent(state)) porList(state);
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
    if (!porCurrent(state)) return;
    // Resolve just the reserved batch. Other drafts created later stay drafts.
    await porSave(state, v.notes.map((n) => n.check ? { ...n, check: false, sent: received } : n));
  }

  function porChange(state, target) {
    const key = target.dataset.porVersion;
    if (state.busy || state.edit || !key) return;
    const version = state.versions.find((v) => v.id === Number(target.value));
    if (!version) return;
    const other = key === "v" ? "base" : "v";
    if (state[other] === version) state[other] = state[key];
    state[key] = version;
    porShow(state);
  }

  async function porAction(state, b) {
    const action = b.dataset.por, { v, edit } = state;
    const item = state.items?.[Number(b.closest("article")?.id.slice("por-note-".length))];
    $("#por-error").textContent = "";
    switch (action) {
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
        porTool(state, state.tool === action ? "" : action); return;
      case "focus": if (item.anchor) state.port?.postMessage({ focus: item.anchor }); return;
      case "edit": case "cancel":
        state.edit = action === "edit" ? item.note : null;
        porTool(state, ""); return;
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
      if (porCurrent(state)) $("#por-error").textContent = porError(err);
    } finally {
      state.busy = false;
      if (porCurrent(state)) $("#por-main").inert = false;
    }
  }
