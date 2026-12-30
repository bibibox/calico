  // ───────────────────────────── side chats: ask beside a session
  // A side chat is a fork of the open pane's session the Hub keeps with it (session_side.go): its rows, live and ended,
  // carry forked_from.side, the question it opened with, and leave every list of the page (01's mergedState, 00a's
  // composeSessionRows) for the panel beside their source. The panel shows one as Calico's own page of it, in a frame
  // (/?side=1, SIDE_PAGE): its stream, approvals, sends and resuming are that page's. A new one starts at its first
  // question, with all its source holds so far. What the frame hands back (sideToMain) joins the source's draft.
  // open: source session → the chat its panel shows, by sid ("" a new one); busy: the source one is being opened for;
  // drafts: what is typed in a chat's frame, by its sid, while no frame shows it.
  const sideChat = { src: "", open: new Map(), busy: "", drafts: new Map() };
  var sideComposer = null, sideInput = null; // the first question's box (20 binds it)
  // A row gone stale for a moment (its actions with it) keeps an open panel.
  const sideSrcKey = (v) => (v?.session && !SIDE_PAGE && (actsOf(v).fork || (v.stale && sideChat.open.has(transcriptKey(v)))) ? transcriptKey(v) : "");
  // The source's side chats, newest first: { sid, title, at, hash, status }.
  function sideChatsOf(key) {
    const out = new Map();
    for (const [rows, hash] of [[sideRows.agents, (a) => "#/p/" + encodeURIComponent(a.pane_id)], [sideRows.hist, (h) => "#/h/" + encodeURIComponent(h.id)]]) {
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
    const sid = sideChat.open.get(key), cur = list.find((c) => c.sid === sid), busy = sideChat.busy === key, sel = $("#sdc-pick");
    const html = `<option value="">${esc(tx("sidechat.new", "新的侧边对话"))}</option>` + list.map((c) => `<option value="${esc(c.sid)}" data-sub="${esc(sepTime(c.at))}">${esc(c.title)}</option>`).join("");
    if (sel._html !== html) sel.innerHTML = sel._html = html;
    sel.value = cur ? sid : "";
    sel.hidden = !list.length;
    syncPick(sel);
    $("#sdc-form").hidden = !!sid || busy;
    const note = $("#sdc-note");
    note.hidden = !!sid;
    note.textContent = busy ? tx("sidechat.opening", "正在打开侧边对话…") : tx("sidechat.hint", "它知道这个会话到目前为止的全部内容，只回答问题，默认不改文件。这里聊的不会进入主会话。");
    let frame = $("iframe", box);
    if (!sid) { dropSideFrame(); return; }
    if (frame?.dataset.sid === sid || !cur) return; // it follows its own session from there on, pane or history
    dropSideFrame();
    frame = document.createElement("iframe");
    frame.dataset.sid = sid;
    frame.title = tx("sidechat.title", "侧边对话");
    frame.src = "/?side=1" + cur.hash;
    $("#sdc-body").append(frame);
  }
  // What is typed in the frame waits here for its next one.
  function dropSideFrame() {
    const f = $("#side-chat iframe"), draft = sideFrameDraft();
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
  // Opens the panel beside the open pane: on a new chat with quote in its draft, else on the latest one, ended ones as
  // history lists them now.
  async function openSideChat(quote = "") {
    const key = sideSrcKey(find(current));
    if (!key) return;
    if (!quote) await loadHistory({ minIntervalMs: 3000 }).catch(() => {});
    if (sideSrcKey(view === "pane" ? find(current) : null) !== key) return;
    sideChat.open.set(key, quote ? "" : sideChat.open.get(key) || sideChatsOf(key)[0]?.sid || "");
    syncSidePanel();
    if (quote) quoteIntoDraft(sideInput, quote);
    else if (!$("#sdc-form").hidden) sideInput.focus({ preventScroll: true });
  }
  function closeSideChat() {
    sideChat.open.delete(sideChat.src);
    syncSidePanel();
  }
  async function startSideChat(text, { key, target, src }) {
    sideChat.busy = key;
    syncSidePanel();
    try {
      const r = await api("/api/session/side", { body: { target, input: { text } }, local: true });
      if (r.sent === false) sideChat.drafts.set(r.sid, text); // on a dialog at its start, say: asked again from its frame
      if (r.warning) toast(r.warning, "attn");
      if (sideChat.open.get(key) === "") sideChat.open.set(key, r.sid);
      // Until the state lists it, the reply says where it is.
      if (!sideRows.agents.some((a) => a.sid === r.sid)) {
        sideRows.agents = [...sideRows.agents, { pane_id: r.pane_id, sid: r.sid, forked_from: { kind: src.kind, session: src.session, side: sideTitle(text), at: new Date().toISOString() } }];
      }
    } finally {
      if (sideChat.busy === key) sideChat.busy = "";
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
    document.addEventListener("click", (e) => {
      const a = e.target.closest?.('a[href^="#/"]');
      if (!a || /^#\/file/.test(a.getAttribute("href"))) return;
      e.preventDefault();
      e.stopPropagation();
      parent.location.hash = a.getAttribute("href");
    }, true);
  } else {
    window.calicoSideDrafts = sideChat.drafts;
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
