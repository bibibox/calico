  // Opened from the project output preview. Keep all reads, drafts and
  // send actions tied to the selected immutable version, even when the live path changes.
  const porDlg = $("#por-modal");
  let por;
  const porCurrent = (state) => por === state && porDlg.open && state.pid === po.pid;
  const porURL = (pid, id) => poPath(pid) + "/" + encodeURIComponent(id) + "/review";
  const porLoading = () => `<p class="por-hint">${esc(tx("common.loading", "加载中…"))}</p>`;
  const porButton = (action, text, options = "") => `<button type="button" class="btn" data-por="${action}" ${options}>${esc(text)}</button>`;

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

  async function porOpen({ x, latest, compare = false }) {
    const pid = po.pid, url = porURL(pid, x.id);
    const state = por = { url, pid, compare, x, latest, versions: [], seq: 0 };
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
