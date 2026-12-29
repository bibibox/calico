  // An explicit send in the review dialog. Resolve the artifact's own native
  // session on this Hub once, as sessionCiteRoute does. Never take over an
  // outside session, launch a replacement, or fall back after a refusal.
  async function sendProjectReview(source, text) {
    const unavailable = () => Object.assign(new Error(tx("detail.cantSend", "这个会话现在不能从这里发送；草稿会保留")), { reviewRefused: true });
    if (!source?.kind || !source.session || !text.trim()) throw unavailable();
    const same = (x) => x && !x.hub && x.session === source.session && (x.machine || "") === (source.machine || "")
      && normTranscriptKind(x.kind) === normTranscriptKind(source.kind);
    if (archiving.has(projSessKey(source)) || projUI.archived.some(same)) throw unavailable();

    const panes = state.agents.filter(same);
    let target, action, input = { text };
    if (panes.length) {
      const v = panes[0], w = liveWorkerOf(v);
      if (panes.length !== 1 || !v.is_agent || !v.pane_id || !v.sid || !v.binding || v.archived || v.stale ||
        isSystemPane(v) || actsOf(v).send !== "prompt" || (isCalicoOwned(v) && !w)) throw unavailable();
      if (w && (!w.id || !w.worker_run || w.hibernating || w.pane_id !== v.pane_id || w.session && w.session !== v.session)) throw unavailable();
      target = paneCmd(v, w);
      action = "prompt";
    } else {
      const { visibleExt, visibleHist } = buildCalicoSessionFilter();
      const rows = [...visibleExt.filter(same), ...visibleHist.filter(same)];
      const x = rows[0];
      if (rows.length !== 1 || !x.id || !x.sid || x.archived || x.stale) throw unavailable();
      const acts = actsOf(x);
      if (visibleExt.includes(x) && acts.send === "external" && x.binding) {
        target = extCmd(x);
        action = "external-send";
      } else if (visibleHist.includes(x) && acts.send === "resume" && acts.resume && histOnline(x)) {
        target = histCmd(x);
        action = "resume-send";
        input = { prompt: text, label: histName(x).slice(0, 40) }; // wait for the message itself, no early launch
      } else throw unavailable();
    }
    let r;
    try {
      r = await sessionCommand(target, action, input, newOpId());
    } catch (err) {
      // deliveryOf also calls some network failures rejected. Only an actual
      // refusal allows review notes to go back to editable drafts immediately.
      if (!err.transient && err.delivery === "rejected" && (err.status
        ? err.status >= 400 && err.status < 500 && err.status !== 408
        : err.data?.delivery === "rejected")) err.reviewRefused = true;
      throw err;
    }
    // A written prompt is the normal terminal receipt. A hold, a launch
    // alone, or a note that the recipient may not have taken it is not.
    if (r?.sent === false || r?.ok === false || r?.starting || r?.note || r?.warning || r?.error ||
      !["written", "confirmed"].includes(r?.delivery) || (action === "resume-send" ? r.sent !== true : r.ok !== true)) {
      throw new Error(r?.error || r?.note || r?.warning || tx("detail.sendUnknown", "没法确定这条消息是否已经送到；请先在会话里核对，再决定是否重发"));
    }
  }
