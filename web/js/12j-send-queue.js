  // ───────────────────────────── what waits for the open session's round to end
  // A message sent from a session's chat joins its queue in the Hub (internal/calico/session_queue.go) while its round
  // goes on, as the Hub judges; the state lists the queue for every page (v.queue), and it goes out one by one. It shows
  // on top in the composer's box, below the plan: each message is put into the round under way (insert), taken back to be
  // edited, moved or removed; its menu has it sent at once. ⌘/Ctrl+Enter, or a long press on send, inserts without
  // queueing (20's bindComposer). A terminal's own view shows no queue, so what is typed there goes in as ever.
  const sendqBox = $("#d-queue"), sendqMenu = $("#d-queue-menu");
  const sendqAdds = new Map(); // pane id -> [{ id, text, settled }] on their way into the Hub's queue
  const sendqLost = new Map(); // operation -> the draft it went back to, no answer having come: the Hub may have it
  const sendqBusy = new Set(); // ids with an action under way, "" for the queue's own
  let sendqDrag = null, sendqShut = { id: "", at: 0 };
  const sendqMoving = new Map(); // pane id -> its moves the Hub has yet to answer (sendqMove)
  function queuesSends(v) { return !!(v?.sid && v.binding && actsOf(v).queue); }
  // Whether v's round goes on, as listed.
  function sendWaits(v) { return ["working", "blocked", "retrying", "waiting"].includes(v?.foreground || v?.status); }
  // A command of the agent's terminal, which it takes as ever.
  function isAgentCommand(text) { return /^\s*(?:\/[\w:-]+(?:\s|$)|!)/.test(text); }
  function canInsertNow() {
    const v = view === "pane" && curMode() === "chat" ? find(current) : null;
    return queuesSends(v) && !!actsOf(v).insert && sendWaits(v);
  }
  // What the open session's composer sends. queues: it went from the chat, and not to be inserted (beforeSend). The Hub
  // says whether it waits; shown till then as this page would have it: in the queue, or at the end of the chat.
  function sendFromPane(text, { id, v, w, op, queues }) {
    const asks = !!queues && !isAgentCommand(text), key = paneSid(id) || "p:" + id;
    const send = () => sendMessageToPane(id, text, () => view === "pane" && current === id, v, w, op, asks).catch((err) => {
      if (asks && err.transient) {
        if (find(id)?.queue?.items.some((it) => it.id === op)) return { queued: op }; // a state told of it first
        sendqLost.set(op, key);
      }
      throw err;
    });
    const waits = asks && (sendWaits(v) || (!!v.queue?.items.length && !v.queue.paused) || sendqAdds.has(id) || !!paneEchoes.get(id)?.items.some((it) => !it.late));
    return waits ? { later: queuePaneSend(id, text, op, v, send) } : echoPaneSend(id, text, send, null, v?.binding);
  }
  // A change's answer has the queue as it left it: shown at once, ahead of the next state.
  function takeQueue(id, r) {
    const v = r && "queue" in r ? find(id) : null;
    if (!v) return;
    v.queue = r.queue || undefined;
    if (id === current) syncSendQueue();
  }
  // The composer is free for the next one meanwhile (later); they go in as I sent them, one after another.
  async function queuePaneSend(id, text, op, v, send) {
    const adds = sendqAdds.get(id) || [], add = { id: op, text }, at = Date.now();
    let settled;
    add.settled = new Promise((ok) => { settled = ok; });
    sendqAdds.set(id, [...adds, add]);
    syncSendQueue();
    await adds.at(-1)?.settled;
    try {
      const r = await send();
      // The round was just over: it went out, and shows at the end of the chat unless its line is there already.
      if (!r?.queued && !threadMsgs($("#thread")).some((m) => m?.kind === "user" && m.started_at >= at - ECHO_CLOCK_SKEW_MS && echoWords(m.text || "") === echoWords(text))) echoPaneSend(id, text, async () => r, null, v?.binding);
      return r;
    } finally {
      const left = sendqAdds.get(id).filter((a) => a !== add);
      if (left.length) sendqAdds.set(id, left); else sendqAdds.delete(id);
      syncSendQueue();
      settled();
    }
  }
  // One the Hub took though no answer came back: its draft, put back meanwhile, goes, or is told of once edited.
  function sendqFound(items) {
    for (const it of items) {
      const key = sendqLost.get(it.id);
      if (key === undefined) continue;
      sendqLost.delete(it.id);
      if (paneComposer.onlyText(key)?.trim() === it.text.trim()) paneComposer.take(key);
      else if (paneComposer.hasDraft(key)) toast(tx("queue.alsoDraft", "刚才那条消息其实已经在队列里，输入框里的那份不用再发"), "attn");
    }
  }
  const SENDQ_GRIP = '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.5h.01M10 3.5h.01M6 8h.01M10 8h.01M6 12.5h.01M10 12.5h.01"/></svg>';
  const SENDQ_MORE = '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3.5 8h.01M8 8h.01M12.5 8h.01"/></svg>';
  function sendqSays(q) {
    switch (q?.paused) {
      case "stopped": return tx("queue.stopped", "已暂停：这一轮被停止了");
      case "error": return tx("queue.error", "已暂停：上一轮出错了");
      case "switched": return tx("queue.switched", "已暂停：会话重新打开过，确认后再发");
      case "unsure": return tx("queue.unsure", "已暂停：有一条没法确认是否送达");
      case "failed": return tx("queue.failed", "已暂停：{why}", { why: q.why || "" });
    }
    return tx("queue.next", "本轮结束后依次发送");
  }
  function sendqHTML(v, q, items) {
    const works = sendWaits(v), inserts = works && actsOf(v).insert, waiting = items.filter((it) => !it.state);
    const head = `<div class="sq-head${q?.paused ? " is-paused" : ""}"><span class="sq-n">${esc(tx("queue.count", "排队 {n} 条", { n: items.length }))}</span>`
      + `<span class="sq-why">${esc(sendqSays(q))}</span>`
      + (q?.paused && waiting.length ? `<button type="button" class="sq-go" data-q-resume>${esc(tx("queue.resume", "继续"))}</button>` : "") + "</div>";
    const row = (it) => {
      const { bodyRaw, imgs, files, videos } = parseUserParts(it.text), n = imgs.length + files.length + videos.length;
      const text = bodyRaw.trim().replace(/\s*\n\s*/g, " ⏎ "), stays = !it.state || it.state === "unsure";
      const state = it.state === "unsure" ? tx("detail.echoUnconfirmed", "未确认送达") : it.state === "adding" ? tx("queue.adding", "加入中") : it.state ? tx("detail.sending", "发送中") : "";
      return `<li data-q="${esc(it.id)}" class="${it.state ? `is-${esc(it.state)}` : ""}${sendqBusy.has(it.id) ? " is-busy" : ""}"${sendqBusy.has(it.id) ? ' aria-busy="true"' : ""}>`
        + `<button type="button" class="sq-grip" data-q-grip${it.state || waiting.length < 2 ? " disabled" : ""} aria-label="${esc(tx("queue.drag", "拖动调整顺序，也可以按上下方向键"))}" title="${esc(tx("queue.dragTip", "拖动调整顺序"))}">${SENDQ_GRIP}</button>`
        + `<button type="button" class="sq-text" data-q-edit${stays ? "" : " disabled"} title="${esc(tx("queue.editTip", "点击放回输入框编辑"))}"><span>${esc(text)}</span>`
        + (n ? `<small>${esc(tx("queue.files", "{n} 个附件", { n }))}</small>` : "") + "</button>"
        + (state ? `<span class="sq-st">${esc(state)}</span>` : "")
        + (it.state ? "" : inserts ? `<button type="button" class="sq-in" data-q-insert title="${esc(tx("detail.echoQueued", "当前步骤结束后送达"))}">${esc(tx("queue.insert", "插入"))}</button>`
          : works || !q?.paused ? "" : `<button type="button" class="sq-in" data-q-now>${esc(tx("common.send", "发送"))}</button>`)
        + (stays ? `<button type="button" class="sq-more" data-q-more aria-haspopup="menu" aria-label="${esc(tx("queue.more", "更多操作"))}">${SENDQ_MORE}</button>` : "") + "</li>";
    };
    return head + `<ol class="sq-list">${items.map(row).join("")}</ol>`;
  }
  function syncSendQueue() {
    if (!sendqBox || sendqDrag) return; // drawn as I let go
    const v = view === "pane" && current && curMode() === "chat" ? find(current) : null, listed = v?.queue?.items || [];
    if (sendqLost.size) sendqFound(listed);
    const adds = v ? (sendqAdds.get(current) || []).filter((a) => !listed.some((it) => it.id === a.id)) : [];
    const items = [...listed, ...adds.map((a) => ({ ...a, state: "adding" }))], html = items.length ? sendqHTML(v, v.queue, items) : "";
    if (sendqBox._pane === current && sendqBox._html === html) return;
    if (!html && (sendqBox.hidden || sendqBox._html === undefined)) { sendqBox._pane = current; return; }
    const th = $("#thread"), was = !!th.childElementCount && !th._restore && nearBottom(th);
    // The key that moves a message stays under the finger that presses it.
    const on = sendqBox.contains(document.activeElement) && document.activeElement, at = on && on.closest("[data-q]")?.dataset.q, what = on && [...on.attributes].find((a) => /^data-q-/.test(a.name))?.name;
    sendqBox._pane = current;
    sendqBox.hidden = !html;
    setHTML(sendqBox, html);
    if (at && what) [...sendqBox.querySelectorAll("[data-q]")].find((li) => li.dataset.q === at)?.querySelector(`[${what}]`)?.focus({ preventScroll: true });
    if (sendqMenu?._id && !listed.some((it) => it.id === sendqMenu._id && (!it.state || it.state === "unsure"))) sendqMenu.hidePopover();
    stick(th, was);
  }
  // Runs op on session id's queue; key: what is held meanwhile. Its answer, or null: held already, or it failed, which
  // failed(err) sees to if it says so, else a toast.
  async function sendqRun(id, op, key, input = {}, failed = null) {
    const c = paneCmd(find(id));
    if (!c || sendqBusy.has(key)) return null;
    sendqBusy.add(key);
    syncSendQueue();
    try {
      const r = await sessionCommand(c, "queue", { op, ...input });
      takeQueue(id, r);
      return r;
    } catch (err) {
      if (!failed?.(err)) toast(err.message, "attn");
      return null;
    } finally {
      sendqBusy.delete(key);
      syncSendQueue();
    }
  }
  // Back into the composer, its files as chips (as 12b's put back).
  function sendqToDraft(key, text) {
    const { body, paths, suffix } = splitUserAttachmentBlock(text);
    if (paths.every((p) => /^(?:~?\/|[A-Za-z]:\\)/.test(p))) paneComposer.putBack(key, body + suffix, paths.map(sentFile));
    else paneComposer.putBack(key, text);
  }
  // Nobody can say what became of it (no answer, or none of the Hub's): its text is kept, to be checked first.
  const sendqUnknown = (err) => !err?.code && !(err?.status < 500);
  async function sendqTake(id, edit) {
    const pane = current, key = paneSid(pane) || "p:" + pane, it = find(pane)?.queue?.items.find((x) => x.id === id);
    if (!it) return;
    const r = await sendqRun(pane, "take", id, { id }, (err) => {
      if (!sendqUnknown(err)) return false;
      sendqToDraft(key, it.text);
      toast(tx("queue.takeUnknown", "没法确定是否已从队列取回；文字已放回输入框，请先看队列里还有没有这一条"), "attn");
      return true;
    });
    if (!r) return;
    if (edit) {
      sendqToDraft(key, r.text);
      if (paneComposer.scope() === canonSid(key)) paneInput.focus?.();
    } else {
      toast(tx("queue.removed", "已从队列移除"), "", { action: { label: tx("detail.echoDraft", "放回输入框"), run: () => sendqToDraft(key, r.text) } });
    }
  }
  const sendqClears = (text) => askUser({ icon: "term", danger: true, title: tx("detail.inputPendingClear", "清空终端里的文字，再发送这条消息？"), text: [text], ok: tx("detail.inputPendingOk", "清空并发送") });
  // Sends one ahead of the others: insert (into the round under way) or now. What the round it stops had not taken
  // waits in the queue: the chat shows it no more.
  async function sendqSend(op, id) {
    const pane = current, restore = returnUnsentTo(pane);
    let held = null;
    let r = await sendqRun(pane, op, id, { id }, (err) => { restore(err.data); return err.code === "input_pending" && !!(held = err); });
    if (held && pane === current && await sendqClears(held.message)) r = await sendqRun(pane, op, id, { id, clear: true });
    if (r) restore(r);
    return !!r;
  }
  // Shown at the end of the chat till its agent takes it, as one sent so is.
  function sendqInsert(id) {
    const v = find(current), it = v?.queue?.items.find((x) => x.id === id);
    if (it && !sendqBusy.has(id)) echoPaneSend(current, it.text, async () => { if (!await sendqSend("insert", id)) throw new Error("not sent"); }, null, v.binding).catch(() => {});
  }
  async function sendqResume() {
    const q = find(current)?.queue, pane = current;
    if (!q) return;
    const clear = q.code === "input_pending" && await sendqClears(q.why);
    if (q.code !== "input_pending" || clear) sendqRun(pane, "resume", "", { clear });
  }
  // byKey: opened from the keyboard, which it then takes; under a finger that would put the phone's away.
  function sendqOpenMenu(id, btn, byKey) {
    const v = find(current), it = v?.queue?.items.find((x) => x.id === id);
    if (!sendqMenu || !it || (sendqShut.id === id && Date.now() - sendqShut.at < 300)) return; // the same press closed it
    const own = v.kind === "claude" && actsOf(v).insert; // by its own key: what can go on in the background does
    const now = !it.state && sendWaits(v) ? `<button type="button" role="menuitem" data-m="now">${esc(own ? tx("detail.echoNow", "立即发送") : tx("detail.echoCutIn", "打断并发送"))}</button>` : "";
    sendqMenu.innerHTML = `<div role="menu">${now}<button type="button" role="menuitem" data-m="edit">${esc(tx("queue.edit", "编辑"))}</button>`
      + `<button type="button" role="menuitem" class="danger" data-m="drop">${esc(tx("detail.echoClose", "移除"))}</button></div>`;
    sendqMenu._id = id;
    sendqMenu.showPopover();
    const r = btn.getBoundingClientRect(), w = sendqMenu.offsetWidth, h = sendqMenu.offsetHeight;
    sendqMenu.style.left = Math.max(8, Math.min(r.right - w, innerWidth - w - 8)) + "px";
    sendqMenu.style.top = Math.max(8, r.top - 4 - h) + "px";
    if (byKey) sendqMenu.querySelector("button")?.focus();
  }
  // before: the message it goes ahead of, "" for last. Shown so at once; the Hub is told one move after another, and the
  // last answer shows, or, that one failed, the order the Hub was last known to have.
  function sendqMove(id, before) {
    const pane = current, v = find(pane), it = v?.queue?.items.find((x) => x.id === id);
    if (!it) return syncSendQueue(); // gone meanwhile
    const m = sendqMoving.get(pane) || { n: 0, hub: v.queue, told: Promise.resolve() };
    sendqMoving.set(pane, m);
    m.n++;
    const items = v.queue.items.filter((x) => x !== it), at = items.findIndex((x) => x.id === before);
    items.splice(at < 0 ? items.length : at, 0, it);
    v.queue = m.shown = { ...v.queue, items };
    syncSendQueue();
    m.told = m.told.then(async () => {
      let r = null;
      try {
        r = await sessionCommand(paneCmd(find(pane)), "queue", { op: "move", id, before });
        m.hub = r.queue;
      } catch (err) {
        toast(err.message, "attn");
      }
      if (--m.n) return;
      sendqMoving.delete(pane);
      if (r || find(pane)?.queue === m.shown) takeQueue(pane, { queue: m.hub }); // else a state has told since
    });
  }
  sendqBox?.addEventListener("click", (e) => {
    const b = e.target.closest("button"), id = b?.closest("[data-q]")?.dataset.q;
    if (!b || sendqBox._pane !== current) return;
    if (b.hasAttribute("data-q-resume")) sendqResume();
    else if (b.hasAttribute("data-q-edit")) sendqTake(id, true);
    else if (b.hasAttribute("data-q-insert")) sendqInsert(id);
    else if (b.hasAttribute("data-q-now")) sendqSend("now", id);
    else if (b.hasAttribute("data-q-more")) sendqOpenMenu(id, b, !e.detail);
  });
  sendqMenu?.addEventListener("click", (e) => {
    const m = e.target.closest("[data-m]")?.dataset.m, id = sendqMenu._id;
    if (!m) return;
    sendqMenu.hidePopover();
    if (sendqBox._pane !== current) return;
    if (m === "now") sendqSend("now", id);
    else sendqTake(id, m === "edit");
  });
  sendqMenu?.addEventListener("beforetoggle", (e) => { if (e.newState === "closed") { sendqShut = { id: sendqMenu._id, at: Date.now() }; sendqMenu._id = ""; } });
  sendqBox?.addEventListener("keydown", (e) => {
    const li = e.target.closest("[data-q-grip]")?.closest("[data-q]");
    if (!li || (e.key !== "ArrowUp" && e.key !== "ArrowDown")) return;
    e.preventDefault();
    const up = e.key === "ArrowUp", to = up ? li.previousElementSibling : li.nextElementSibling;
    if (to && !/is-(sending|adding)/.test(to.className)) sendqMove(li.dataset.q, up ? to.dataset.q : to.nextElementSibling?.dataset.q || "");
  });
  sendqBox?.addEventListener("pointerdown", (e) => {
    const grip = e.target.closest("[data-q-grip]:not(:disabled)"), li = grip?.closest("[data-q]");
    if (!li || e.button) return;
    e.preventDefault();
    const was = li.nextElementSibling;
    sendqDrag = li;
    li.classList.add("is-dragged");
    // The others move around it: a row taken out of the page, even to be put back, loses the finger on it.
    const move = (ev) => {
      if (ev.pointerId !== e.pointerId) return;
      for (const o of li.parentElement.children) {
        if (o === li || /is-(sending|adding)/.test(o.className)) continue;
        const r = o.getBoundingClientRect(), after = ev.clientY > r.top + r.height / 2;
        if (ev.clientY < r.top || ev.clientY > r.bottom) continue;
        const down = !!(li.compareDocumentPosition(o) & Node.DOCUMENT_POSITION_FOLLOWING);
        if (down && after) while (li.previousElementSibling !== o) li.before(li.nextElementSibling);
        if (!down && !after) while (li.nextElementSibling !== o) li.after(li.previousElementSibling);
        break;
      }
    };
    const up = (ev) => {
      if (ev.pointerId !== e.pointerId) return;
      document.removeEventListener("pointermove", move);
      for (const n of ["pointerup", "pointercancel"]) document.removeEventListener(n, up);
      li.classList.remove("is-dragged");
      sendqDrag = null;
      const to = li.nextElementSibling;
      sendqBox._html = null; // the rows are in another order than it was drawn in
      if (ev.type === "pointerup" && to !== was && sendqBox._pane === current) sendqMove(li.dataset.q, to?.dataset.q || "");
      else syncSendQueue();
    };
    document.addEventListener("pointermove", move);
    for (const n of ["pointerup", "pointercancel"]) document.addEventListener(n, up);
  });
