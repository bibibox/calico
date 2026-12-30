  // ───────────────────────────── side chats: ask beside a session
  // A side chat is a fork of the open pane's session the Hub keeps with it (session_side.go): its rows, live and ended,
  // carry forked_from.side, the question it opened with, and leave every list of the page (01's mergedState, 00a's
  // composeSessionRows) for the panel beside their source. The panel shows one as Calico's own page of it, in a frame
  // (/?side=1, SIDE_PAGE): its stream, approvals, sends and resuming are that page's. A new one starts at its first
  // question, with all its source holds so far. What the frame hands back (sideToMain) joins the source's draft.
  // By source session: open, the chat its panel shows, by sid ("" a new one); busy, the question one is being opened with
  // ({ text, at }). By a chat's sid: asked, that question, shown here till its frame shows it, and kept while no frame
  // does till its transcript has it; drafts, what is typed in its frame while no frame shows it.
  const sideChat = { src: "", open: new Map(), busy: new Map(), asked: new Map(), drafts: new Map() };
  var sideComposer = null, sideInput = null; // the first question's box (20 binds it)
  // A row gone stale for a moment (its actions with it) keeps an open panel.
  const sideSrcKey = (v) => (v?.session && !SIDE_PAGE && (actsOf(v).fork || (v.stale && sideChat.open.has(transcriptKey(v)))) ? transcriptKey(v) : "");
  // The source's side chats, newest first: { sid, title, at, hash, status }.
  function sideChatsOf(key) {
    const out = new Map();
    for (const [rows, hash] of [[[...sideRows.agents, ...sideRows.started.values()], (a) => "#/p/" + encodeURIComponent(a.pane_id)], [sideRows.hist, (h) => "#/h/" + encodeURIComponent(h.id)]]) {
      for (const r of rows) {
        const f = r.forked_from;
        if (r.sid && !out.has(r.sid) && transcriptKey({ kind: f.kind, session: f.session }) === key) {
          out.set(r.sid, { sid: r.sid, title: f.side, at: Date.parse(f.at) || 0, hash: hash(r), status: r.pane_id ? effectiveAgentStatus(r) : "" });
        }
      }
    }
    return [...out.values()].sort((a, b) => b.at - a.at);
  }
  // Follows the open page: each session has its own panel, open or not.
  function syncSidePanel() {
    const box = $("#side-chat"), btn = $("#d-side"), v = view === "pane" ? find(current) : null, key = sideSrcKey(v);
    if (!box || !btn) return;
    const list = key ? sideChatsOf(key) : [], ask = list.some((c) => c.status === "blocked");
    const paired = typeof splitPaired === "function" && splitPaired();
    btn.hidden = !key;
    btn.classList.toggle("on", sideChat.open.has(key));
    btn.classList.toggle("attn", ask);
    btn.title = ask && paired ? tx("split.approval", "退出双栏，处理侧边对话的确认请求")
      : ask ? tx("sidechat.waits", "侧边对话在等你确认") : list.length ? tx("sidechat.openN", "侧边对话（{n}）", { n: list.length }) : tx("sidechat.open", "在侧边问，不影响这个会话");
    const show = !!key && sideChat.open.has(key) && !paired;
    box.hidden = !show;
    $("#app")?.classList.toggle("has-sidechat", show);
    sideChat.src = show ? key : "";
    sideComposer?.syncScope();
    if (!show) { dropSideFrame(); return; } // out of sight it would still count as watching its chat (viewing)
    const sid = sideChat.open.get(key), cur = list.find((c) => c.sid === sid), busy = sideChat.busy.get(key), sel = $("#sdc-pick");
    const html = `<option value="">${esc(tx("sidechat.new", "新的侧边对话"))}</option>` + list.map((c) => `<option value="${esc(c.sid)}" data-sub="${esc(sepTime(c.at))}">${esc(c.title)}</option>`).join("");
    if (sel._html !== html) sel.innerHTML = sel._html = html;
    sel.value = cur ? sid : "";
    sel.hidden = !list.length;
    syncPick(sel);
    $("#sdc-form").hidden = !!(sid || busy);
    let frame = $("iframe", box);
    const note = $("#sdc-note"), asked = sid ? sideChat.asked.get(sid) : busy;
    note.hidden = !!(asked || (sid && (cur || frame?.dataset.sid === sid)));
    note.textContent = busy || sid ? tx("sidechat.opening", "正在打开侧边对话…") : tx("sidechat.hint", "它知道这个会话到目前为止的全部内容，只回答问题，默认不改文件。这里聊的不会进入主会话。");
    drawSideAsked(asked);
    if (frame?.dataset.sid === sid) return; // it follows its own session from there on, pane or history
    dropSideFrame();
    if (!cur) return;
    frame = document.createElement("iframe");
    frame.dataset.sid = sid;
    frame.title = tx("sidechat.title", "侧边对话");
    frame.src = "/?side=1" + cur.hash;
    frame.onload = () => { // a gateway's sign-in page, say, is to be seen at once
      try { if (frame.contentWindow.calicoSideDraft) return; } catch {}
      sideAskedShown(sid);
    };
    $("#sdc-body").append(frame);
  }
  function drawSideAsked(q) {
    const box = $("#sdc-asked");
    box.hidden = !q;
    if (!q || box._q === q) return;
    box._q = q;
    box.innerHTML = echoBubbleHTML(q.text, box, 0) + `<div class="pane-echo-st">${esc(tx("detail.sending", "发送中"))}</div>`;
    syncExpandedPrompts(box);
  }
  function sideAskedShown(sid) {
    if (sideChat.asked.delete(sid)) syncSidePanel();
  }
  // What is typed in the frame waits here for its next one, and its question if no transcript has shown it yet.
  function dropSideFrame() {
    const f = $("#side-chat iframe"), draft = sideFrameDraft();
    try {
      const q = f?.contentWindow?.calicoSideQuestion?.();
      if (q) sideChat.asked.set(f.dataset.sid, { ...q });
    } catch {}
    if (draft) {
      if (draft.notes) draft.notes = Array.from(draft.notes, n => ({ ...n }));
      sideChat.drafts.set(f.dataset.sid, draft);
    }
    f?.remove?.();
  }
  function sideFrameDraft() {
    try {
      const win = $("#side-chat iframe")?.contentWindow;
      const text = win?.calicoSideDraft?.() || "", notes = win?.calicoSideNotes?.();
      return notes?.length ? { text, notes } : text;
    } catch { return ""; } // a gateway's sign-in page took it over
  }
  function hasSideChatDraft() {
    return !!(sideChat.drafts.size || sideFrameDraft());
  }
  // Opens the panel beside the open pane: on a new chat with quote in its draft, or on the one being opened, else on the
  // latest one, ended ones as history lists them now.
  async function openSideChat(quote = "") {
    const key = sideSrcKey(find(current));
    if (!key) return;
    if (!quote) await loadHistory({ minIntervalMs: 3000 }).catch(() => {});
    if (sideSrcKey(view === "pane" ? find(current) : null) !== key) return;
    sideChat.open.set(key, quote || sideChat.busy.has(key) ? "" : sideChat.open.get(key) || sideChatsOf(key)[0]?.sid || "");
    syncSidePanel();
    if (quote) quoteIntoDraft(sideInput, quote);
    else if (!$("#sdc-form").hidden) sideInput.focus({ preventScroll: true });
  }
  function closeSideChat() {
    sideChat.open.delete(sideChat.src);
    syncSidePanel();
  }
  async function startSideChat(text, { key, target, src }) {
    const q = { text, at: Date.now() };
    sideChat.busy.set(key, q);
    syncSidePanel();
    try {
      const r = await api("/api/session/side", { body: { target, input: { text } }, local: true });
      if ($("#side-chat iframe")?.dataset.sid === r.sid) dropSideFrame(); // picked while it opened: its frame loads again, with the question
      if (r.sent === false) { // on a dialog at its start, say: asked again from its frame, ahead of what is typed there
        const d = sideChat.drafts.get(r.sid);
        sideChat.drafts.set(r.sid, d ? { text: [text, d.text ?? d].filter(Boolean).join("\n"), notes: d.notes } : text);
      } else sideChat.asked.set(r.sid, q);
      if (r.warning) toast(r.warning, "attn");
      if (sideChat.open.get(key) === "") sideChat.open.set(key, r.sid);
      if (!sideRows.agents.some((a) => a.sid === r.sid)) sideRows.started.set(r.sid, { pane_id: r.pane_id, sid: r.sid, forked_from: { kind: src.kind, session: src.session, side: sideTitle(text), at: new Date().toISOString() } });
    } finally {
      sideChat.busy.delete(key);
      syncSidePanel();
    }
  }
  const sideTitle = (text) => (text.split("\n").find((l) => l.trim() && !l.startsWith(">")) || text).trim();
  // In the frame: hands text to the source's draft. A link to another page opens in the source's window.
  function sideToMain(text) {
    if (SIDE_PAGE && text) parent.postMessage({ calicoSide: String(text) }, location.origin);
  }
  if (SIDE_PAGE) {
    const drafts = parent.calicoSideDrafts, sid = window.frameElement?.dataset.sid;
    const draft = drafts?.get(sid);
    let text = draft?.text ?? draft ?? "", notes = draft?.notes;
    drafts?.delete(sid);
    window.calicoSideDraft = () => [text || askedKeep(), String((view === "ext" ? xInput : paneInput)?.value || "")].filter(Boolean).join("\n");
    window.calicoSideNotes = () => notes || (view === "ext" ? xComposer : paneComposer)?.notes();
    const put = (text || notes) && setInterval(() => { // once the page knows whose draft it is
      const key = view === "pane" ? paneSid(current) : view === "ext" && extCur ? extDraftScope(extCur) : "";
      if (!key || key.startsWith("x:")) return;
      clearInterval(put);
      paneComposer.putBack(key, text, [], notes);
      notes = null;
      text = "";
    }, 200);
    // Its first question stands as a new chat's does (07g's ncTurns) till the transcript has it; the panel's own goes
    // once the thread here shows anything.
    const pane = decodeURIComponent(/^#\/p\/(.+)$/.exec(location.hash)?.[1] || ""), asked = parent.calicoSideQuestions?.get(sid);
    if (asked && pane) {
      const o = { msg: ncFirstMessage(asked.text, asked.at) };
      ncTurns.set(pane, o);
      ncAwaitLine(pane, o);
      new MutationObserver((_, seen) => {
        seen.disconnect();
        parent.calicoSideShown(sid);
      }).observe($("#thread"), { childList: true });
    } else if (asked) parent.calicoSideShown(sid);
    window.calicoSideQuestion = () => {
      const m = ncTurns.get(pane)?.msg;
      return m && { text: m.text, at: m.started_at };
    };
    document.addEventListener("click", (e) => {
      const a = e.target.closest?.('a[href^="#/"]');
      if (!a || /^#\/file/.test(a.getAttribute("href"))) return;
      e.preventDefault();
      e.stopPropagation();
      parent.location.hash = a.getAttribute("href");
    }, true);
  } else {
    window.calicoSideDrafts = sideChat.drafts;
    window.calicoSideQuestions = sideChat.asked;
    window.calicoSideShown = sideAskedShown;
    addEventListener("message", (e) => {
      const text = e.data?.calicoSide;
      if (e.origin !== location.origin || typeof text !== "string" || e.source !== $("#side-chat iframe")?.contentWindow || view !== "pane") return;
      quoteIntoDraft(paneInput, text);
    });
  }
  $("#d-side")?.addEventListener("click", () => {
    if (splitPaired()) {
      const key = sideSrcKey(find(current)), ask = key && sideChatsOf(key).find((c) => c.status === "blocked");
      if (ask) openSplitApproval(key, ask.sid);
      return;
    }
    if (sideChat.src) closeSideChat();
    else openSideChat();
  });
  $("#sdc-close")?.addEventListener("click", closeSideChat);
  $("#sdc-pick")?.addEventListener("change", (e) => {
    sideChat.open.set(sideChat.src, e.target.value);
    syncSidePanel();
    if (!e.target.value) sideInput.focus({ preventScroll: true });
  });
