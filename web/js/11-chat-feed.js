  // ───────────────────────────── live chats: one feed per chat, shared by its views
  // A live chat's SSE (a pane's /chat, an outside session's) is a feed, however many views show it: the
  // pane and the Worker drawer showing one pane share one connection. Its key is the URL (the Hub is in
  // it) and the run the view was opened for, so a rebound pane's view never starts from the old run's.
  // A view is its shell's handlers on its own thread (el._chatView): the feed applies each patch to that
  // thread (applyPatch), so paging, anchors and folds stay the view's, and draws it at most once a frame,
  // one rAF for all views. For a view joining late the feed keeps the newest view (applyPatch on a plain
  // holder) and the last meta, live, usage and startup log, and hands them over on join. The last view
  // to leave closes it. Versions: a Hub's patches name their msgSync and count (sync, seq). One its sync
  // already counted past is stale and dropped; an increment must follow the patch the feed holds (its
  // sync, the next count, and a version once the feed has one), else the feed reads the chat again on a
  // new connection. A connection's first patch is the whole view, under any sync (a restarted Hub counts
  // from 1 again); an older Hub sends neither and is taken as it comes. A feed through a linked Hub ends
  // with that link (releaseHub).
  const chatFeeds = new Map(); // key -> feed
  const chatDrawing = new Set(); // views with a draw waiting for the frame
  let chatDrawRAF = 0;

  // v: { draw(msgs | null), now?() draw without waiting, open, reset, meta, applied, log, live, usage, gone,
  // lost?(n) -> retry delay } (all optional but draw). Joins el's view to the feed of url for run `bind`.
  function joinChatFeed(el, url, v, bind = "") {
    leaveChatFeed(el);
    const key = url + "\n" + (bind || "");
    let f = chatFeeds.get(key);
    if (!f) {
      f = { key, url, hub: "", es: null, views: new Set(), hold: {}, sync: 0, seq: 0, legacy: false, got: false,
        meta: null, live: null, usage: null, log: null, retry: 0, timer: 0, dead: false };
      chatFeeds.set(key, f);
      openChatFeedES(f);
    }
    Object.assign(v, { el, feed: f, synced: null, pending: false, drawMsgs: null });
    el._chatView = v;
    f.views.add(v);
    // Late: what the feed holds, in the stream's order.
    if (f.meta) v.meta?.(f.meta);
    if (f.hold._msgs) {
      if (f.legacy) chatViewMessages(v, f.hold._msgs);
      else chatViewPatch(v, heldChatPatch(f));
    }
    if (f.usage) v.usage?.(f.usage);
    if (f.live) chatViewLive(v, f.live);
    if (f.tasks) v.tasks?.(f.tasks);
    if (f.log && !f.hold._msgs?.length) v.log?.(f.log);
    return v;
  }
  function leaveChatFeed(el) {
    const v = el?._chatView, f = v?.feed;
    if (!v) return;
    cancelChatDraw(el);
    el._chatView = null;
    v.feed = null;
    f.views.delete(v);
    if (!f.views.size) closeChatFeed(f);
  }
  function closeChatFeed(f) {
    f.dead = true;
    clearTimeout(f.timer);
    f.timer = 0;
    if (chatFeeds.get(f.key) === f) chatFeeds.delete(f.key);
    try { f.es?.close(); } catch {}
  }
  // A linked Hub let go: the feeds through it end, their draws and retries with them; a view joining again starts anew.
  function closeHubChatFeeds(key) {
    for (const f of [...chatFeeds.values()]) {
      if (f.hub !== key) continue;
      for (const v of f.views) cancelChatDraw(v.el);
      closeChatFeed(f);
    }
  }
  // A new connection for the feed, its views kept: the first patch it sends is the whole view.
  function openChatFeedES(f) {
    try { f.es?.close(); } catch {}
    clearTimeout(f.timer);
    f.timer = 0;
    f.hub = routeReq(f.url).hub?.key || "";
    const es = f.es = openES(f.url);
    f.sync = 0;
    f.seq = 0;
    const each = (fn) => { for (const v of [...f.views]) if (v.feed === f) fn(v); };
    const on = (type, fn) => es.addEventListener(type, (e) => { if (f.es === es && !f.dead) fn(e.data ? JSON.parse(e.data) : null); });
    es.onopen = () => {
      if (f.es !== es) return;
      f.retry = 0;
      f.sync = f.seq = 0; // EventSource reconnected by itself: its first patch may start a new count
      f.usage = null; // a new connection may carry none
      each((v) => v.open?.());
    };
    es.onerror = async () => {
      if (f.es !== es || es.readyState !== esClosedState()) return;
      try { await api("/api/session"); } catch {}
      if (f.es !== es || f.dead || f.timer || isLoginVisible() || !f.views.size) return;
      let delay = Math.min(15000, 1500 * Math.pow(2, Math.min(f.retry, 3)));
      f.retry++;
      each((v) => { const d = v.lost?.(f.retry); if (typeof d === "number") delay = Math.min(delay, d); });
      if (f.es !== es || f.dead) return; // its views gave up
      f.timer = setTimeout(() => {
        f.timer = 0;
        if (f.es === es && !f.dead && f.views.size && !isLoginVisible() && !document.hidden) openChatFeedES(f);
      }, delay);
    };
    on("meta", (m) => { f.meta = m; each((v) => v.meta?.(m)); });
    on("patch", (p) => chatFeedPatch(f, p));
    on("messages", (list) => { // an older computer: the whole list each time, no base for a patch
      Object.assign(f, { got: true, legacy: true, sync: 0, seq: 0, hold: { _msgs: Array.isArray(list) && list.length ? list : f.hold._msgs } });
      each((v) => chatViewMessages(v, list));
    });
    on("log", (d) => { f.log = d; each((v) => v.log?.(d)); });
    on("live", (lv) => { f.live = lv; if (lv) lv.at = Date.now(); each((v) => chatViewLive(v, lv)); });
    on("usage", (u) => { f.usage = u; each((v) => v.usage?.(u)); });
    on("tasks", (t) => { f.tasks = t; each((v) => v.tasks?.(t)); }); // all it proposes now, sent on every connection
    on("reset", () => { // another transcript
      Object.assign(f, { hold: {}, sync: 0, seq: 0, legacy: false, usage: null, log: null, tasks: null });
      each((v) => { cancelChatDraw(v.el); v.synced = null; v.reset?.(); });
    });
    on("gone", () => {
      closeChatFeed(f);
      each((v) => { flushChatDraw(v.el); v.gone?.(); });
    });
  }
  function chatFeedPatch(f, p) {
    const full = Array.isArray(p.msgs) && p.from === p.base, seq = p.seq || 0;
    if (seq && p.sync === f.sync && seq <= f.seq) return; // stale, or taken already
    if (!full && (f.legacy || (seq ? p.sync !== f.sync || seq !== f.seq + 1 : f.seq))) {
      openChatFeedES(f); // not on top of what the feed holds: read it again
      return;
    }
    Object.assign(f, { got: true, legacy: false, sync: p.sync || 0, seq });
    applyPatch(f.hold, p);
    for (const v of [...f.views]) {
      // A view whose thread no longer holds the list the feed left it (reset, reloaded) starts from the feed's.
      if (v.feed === f) chatViewPatch(v, full || (v.synced && v.el._msgs === v.synced) ? p : heldChatPatch(f));
    }
  }
  // An outside session's finite read while its stream warms up: taken only before the stream sends any.
  function chatFeedSnapshot(el, p) {
    const f = el?._chatView?.feed;
    if (f && !f.got && !f.dead) chatFeedPatch(f, p);
  }
  const heldChatPatch = (f) => ({ base: f.hold._base, from: f.hold._base, msgs: f.hold._msgs || [], earlier: f.hold._liveEarlier || 0, plan: f.hold._serverPlan, queued: f.hold._queued || [] });
  function chatViewPatch(v, p) {
    applyPatch(v.el, p);
    v.synced = v.el._msgs;
    v.applied?.();
    queueChatDraw(v, null);
  }
  function chatViewLive(v, lv) {
    if (lv && lv.status !== "working") flushChatDraw(v.el); // what came before it shows first
    v.live?.(lv);
  }
  function chatViewMessages(v, list) {
    if (Array.isArray(list) && list.length) v.el._msgs = list;
    v.synced = null; // a whole list: no base for a patch
    v.applied?.();
    queueChatDraw(v, list);
  }
  // A view's draw waits for the next frame, the newest msgs given (or its thread's) winning; drawn at once
  // without frames (a hidden tab) or where its view says so.
  function queueChatDraw(v, msgs) {
    v.pending = true;
    v.drawMsgs = msgs;
    if (typeof requestAnimationFrame !== "function" || (typeof document !== "undefined" && document.hidden) || v.now?.()) {
      flushChatDraw(v.el);
      return;
    }
    chatDrawing.add(v);
    if (chatDrawRAF) return;
    let ranSync = false;
    const id = requestAnimationFrame(() => {
      ranSync = true;
      chatDrawRAF = 0;
      for (const w of [...chatDrawing]) flushChatDraw(w.el);
    });
    if (ranSync) return;
    if (!id) {
      for (const w of [...chatDrawing]) flushChatDraw(w.el);
      return;
    }
    chatDrawRAF = id;
  }
  function cancelChatDraw(el) {
    const v = el?._chatView;
    if (v) {
      v.pending = false;
      v.drawMsgs = null;
      chatDrawing.delete(v);
    }
    if (!chatDrawing.size && chatDrawRAF) {
      if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(chatDrawRAF);
      chatDrawRAF = 0;
    }
  }
  // Draws el's waiting view now; false when none waited.
  function flushChatDraw(el) {
    const v = el?._chatView;
    if (!v?.pending) return false;
    const msgs = v.drawMsgs;
    cancelChatDraw(el);
    v.draw(msgs);
    return true;
  }
  // Wake (or, forced, renew) every feed still shown whose connection closed.
  function reviveChatFeeds(force = false) {
    for (const f of [...chatFeeds.values()]) {
      if (!f.views.size || (!force && f.es?.readyState !== esClosedState())) continue;
      openChatFeedES(f);
    }
  }
