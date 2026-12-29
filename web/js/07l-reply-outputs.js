  // Opened from the project output preview or a reply. Keep all reads, drafts and
  // send actions tied to the selected immutable version, even when the live path changes.
  const porDlg = $("#por-modal");
  let por;
  const porCurrent = (state) => por === state && porDlg.open && (state.reply ? sameReplySession(state.reply) : state.pid === po.pid);
  const porURL = (pid, id) => poPath(pid) + "/" + encodeURIComponent(id) + "/review";
  const porLoading = () => `<p class="por-hint">${esc(tx("common.loading", "加载中…"))}</p>`;
  const porButton = (action, text, options = "") => `<button type="button" class="btn" data-por="${action}" ${options}>${esc(text)}</button>`;

  // One small index per open conversation, shared by cards and inline links. The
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
  function refreshReplyOutputReviews() {
    replyOutputs = null;
    syncReplyOutputReviews(false);
  }
  async function replyOutputReview(el, retry = true) {
    const row = replyProjectSession();
    if (!row?.project || !row.sid || (row.machine || "") !== el.dataset.outputMachine) return null;
    const at = Number(el.dataset.outputAt);
    if (row !== replyOutputs?.row || replyOutputs.failed || at > replyOutputs.time || Date.now() - replyOutputs.time > 30000) {
      const url = "/api/super/projects/" + encodeURIComponent(row.project) + "/reply-outputs?sid=" + encodeURIComponent(row.sid);
      replyOutputs = { row, time: Math.max(Date.now(), at || 0), data: projApi(url) };
    }
    const index = replyOutputs;
    // One delayed read for live deliveries whose background snapshot is
    // still being recorded. Old transcripts never poll.
    if (retry && !index.timer && at && Math.abs(at - Date.now()) < 60000) index.timer = setTimeout(() => {
      if (replyOutputs !== index || !sameReplySession(row)) return;
      refreshReplyOutputReviews();
    }, 2000);
    let data;
    try { data = await index.data; } catch { index.failed = true; return; }
    if (!el.isConnected || !sameReplySession(row)) return;
    if (index !== replyOutputs) return replyOutputReview(el, false);
    if (data.machine !== (row.machine || "")) return null;
    const path = el.dataset.outputPath || el.dataset.path;
    const home = data.homes.find((h) => h && path.startsWith(h + "/"));
    const key = home ? "~" + path.slice(home.length) : path;
    const x = data.outputs.find((a) => a.path === key);
    return x ? { x, reply: row, at } : null;
  }
  async function hydrateReplyOutputReview(card, retry = true) {
    const slot = card.querySelector(".reply-output-review");
    if (!slot) return;
    card.dataset.reviewSeen = "1";
    const review = await replyOutputReview(card, retry);
    if (review === undefined) return;
    if (!review) { slot.hidden = true; return; }
    const n = review.x.saved;
    slot.innerHTML = (n ? `<small title="${esc(tx("review.replySavedTip", "此会话在该路径已保存 {n} 版。正文预览显示当前文件。", { n }))}">${esc(tx("review.replySaved", "{n} 版", { n }))}</small>` : "")
      + `<button type="button" data-output-review="notes">${esc(tx("review.notes", "批注"))}</button>`
      + `<button type="button" data-output-review="compare">${esc(tx("review.shortCompare", "对比"))}</button>`;
    slot.hidden = false;
    slot.onclick = (e) => {
      const action = e.target.closest("[data-output-review]")?.dataset.outputReview;
      if (action) porOpen({ ...review, compare: action === "compare" });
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
    if (reply && !sameReplySession(reply)) return;
    const pid = reply ? reply.project : po.pid;
    const url = porURL(pid, x.id) + (reply ? "?sid=" + encodeURIComponent(reply.sid) : "");
    const state = por = { url, pid, reply, at, compare, x, latest, versions: [], seq: 0 };
    porDlg.innerHTML = `<header><h3 id="por-title">${esc(poName(x))}</h3>
      <nav>${porButton("notes", tx("review.notes", "批注"))}${porButton("compare", tx("review.compare", "版本对比"))}</nav>
      <button type="button" class="icon-btn" data-por="close" aria-label="${esc(tx("common.close", "关闭"))}">${PROJ_X_SVG}</button></header>
      <div id="por-error" role="alert"></div><div id="por-main">${porLoading()}</div>`;
    if (!porDlg.open) porDlg.showModal();
    try {
      const [viewer, { versions }] = await Promise.all([ensureAppViewerLoaded(), api(url, { local: true })]);
      if (!porCurrent(state)) return;
      state.viewer = viewer;
      await viewer.porStart(state, versions);
    } catch (err) {
      if (!porCurrent(state)) return;
      $("#por-error").textContent = porError(err);
      $("#por-main").innerHTML = porButton("reload", tx("common.retry", "重试"));
    }
  }

  function porDispose(state) {
    if (pickOpen && porDlg.contains(pickOpen)) closePick();
    state.detach?.();
    state.resize?.disconnect();
    state.port?.close();
    Object.assign(state, { port: null, tool: "", edit: null, items: [], missing: [] });
  }

  porDlg?.addEventListener("change", (e) => por?.viewer?.porChange(por, e.target));
  porDlg?.addEventListener("click", (e) => {
    const state = por, b = e.target.closest("[data-por]");
    if (!state || !b || b.disabled || state.busy) return;
    switch (b.dataset.por) {
      case "close": porDlg.close(); return;
      case "reload": porOpen(state); return;
      case "source": porDlg.close(); povHand(() => projEnterSession(state.v.source)); return;
    }
    state.viewer?.porAction(state, b);
  });
  porDlg?.addEventListener("cancel", (e) => { if (por?.busy) e.preventDefault(); });
  porDlg?.addEventListener("close", () => {
    if (!por || porDlg.open) return;
    porDispose(por);
    por = null;
    porDlg.replaceChildren();
  });
