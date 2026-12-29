  // ───────────────────────────── agents in other terminals (outside herdr)
  // ext and hist are 00a's projections; _lastExtSig set says the outside list landed.
  let extTimer, extCur = null, _lastExtSig = "", _lastExtRenderAt = 0;
  function sessionListSig(list) {
    if (!list || !list.length) return "0";
    let out = String(list.length);
    for (let i = 0; i < list.length; i++) {
      const e = list[i];
      if (!e) continue;
      out += `|${e.id || ""}:${e.sid || ""}:${e.live ? 1 : 0}:${e.status || ""}:${e.label || ""}:${e.title || ""}:${e.updated || e.ended || e.started || ""}:${e.sent_at || ""}:${e.duty || ""}:${e.away || ""}:${e.off_at || ""}:${e.archived ? 1 : 0}`;
    }
    return out;
  }
  let _lastExtOkAt = 0;
  function loadExternal(opts = {}) {
    if (opts?.minIntervalMs > 0 && _lastExtOkAt > 0 && (Date.now() - _lastExtOkAt) < opts.minIntervalMs) return Promise.resolve();
    if (document.hidden && ext.length) return Promise.resolve();
    return loadSessionLists("ext");
  }
  // Each Hub's list loads and lands on its own (this Hub's, each linked one's): one slow, failing or unchanged (304)
  // holds up none of the others. A round settles once all have; a call while this Hub's list is on its way shares it.
  const listRounds = { ext: null, hist: null };
  function loadSessionLists(field, force = false) {
    const cur = listRounds[field];
    if (cur && !force && cur.login === loginSeq) return cur.done;
    const own = refreshLocalList(field).finally(() => { if (listRounds[field] === round) listRounds[field] = null; });
    const round = { login: loginSeq, done: Promise.allSettled([own, ...hubs.map((h) => loadHubList(h, field, force))]).then(() => {}) };
    listRounds[field] = round;
    return round.done;
  }
  // This Hub's list, versioned: lands with its version and ETag (00a's receiveSessionList); unchanged, it only
  // re-renders now and then for the times it shows. An answer to an earlier sign-in (304 too) times nothing.
  async function refreshLocalList(field) {
    const isExt = field === "ext", login = loginSeq;
    let r;
    try { r = await api(isExt ? "/api/external" : "/api/history", { etagKey: isExt ? "external" : "history" }); } catch { return; }
    if (login !== loginSeq) return;
    if (isExt) _lastExtOkAt = Date.now(); else _lastHistOkAt = Date.now();
    if (receiveSessionList(field, r)) return showSessionList(field);
    const now = Date.now();
    if (isExt && _lastExtSig && now - _lastExtRenderAt >= 30000) { _lastExtRenderAt = now; renderExt(); }
    if (!isExt && _lastHistSig && now - _lastHistRenderAt >= 30000) { _lastHistRenderAt = now; renderHist(); }
  }
  // Another account (00a's resetSessionStore): nothing the last one's lists showed, timed, taught (sid aliases) or
  // followed (a pane released) stays.
  function resetSessionListViews() {
    _lastExtSig = _lastHistSig = "";
    _lastExtRenderAt = _lastHistRenderAt = _lastExtOkAt = _lastHistOkAt = 0;
    sessionPick = null;
    releasedPanes.clear();
    sessionDrafts.resume.clear();
    sidAliases.clear();
    dropTranscriptKeyCaches();
  }
  // A linked Hub's list through its public API, as any client asks: only the last request of the link it went on lands,
  // whatever it answers and whenever (one overtaken, its Hub gone away, unlinked or linked again is cancelled and
  // drops it). api() tags its ids once; a row whose machine its Hub omits is that Hub's own computer ("!" + key), so
  // all it reads or reopens goes back there. One that fails keeps its rows, reading only, until it answers again; a Hub
  // away is not asked (staleHubRows).
  function loadHubList(h, field, force = false) {
    const r = remote.get(h.key);
    if (!r?.online) return Promise.resolve();
    const l = hubList(r, field);
    if (l.load && !force) return l.load.p;
    dropHubLoad(l);
    const load = l.load = { ctl: new AbortController(), p: null }, mine = () => l.load === load;
    load.p = api(field === "ext" ? "/api/external" : "/api/history", { hub: h, signal: load.ctl.signal }).then((d) => {
      if (!Array.isArray(d?.sessions)) throw new Error("no list");
      if (!mine()) return;
      l.stale = false;
      l.rows = d.sessions.map((e) => ({ ...e, id: tagged(e.id, h.key), hub: h.key, machine: typeof e.machine === "string" ? e.machine : tagged("", h.key) }));
      showSessionList(field);
    }).catch(() => {
      if (!mine() || l.stale) return;
      l.stale = true;
      showSessionList(field);
    }).finally(() => { if (mine()) l.load = null; });
    return load.p;
  }
  // A linked Hub gone away (01's connectHub): its rows listed now read only at once, as a failing list leaves them,
  // until it answers again. Nothing is fetched for it, and what it was asked before lands nowhere, even once it is back.
  function staleHubRows(key) {
    const r = remote.get(key);
    if (!r) return;
    const lists = [hubList(r, "ext"), hubList(r, "hist")];
    for (const l of lists) {
      l.stale = true;
      dropHubLoad(l);
    }
    if (lists.some((l) => l.rows.length)) { showSessionList("ext"); showSessionList("hist"); }
  }
  // ext or hist as shown now (00a's composeSessionRows), re-rendered when it changed or, for its times, 30s on.
  function showSessionList(field) {
    const next = composeSessionRows(field), sig = sessionListSig(next), now = Date.now();
    noteSidAliases(next);
    if (field === "ext") {
      ext = next;
      if (sig !== _lastExtSig || now - _lastExtRenderAt >= 30000) {
        _lastExtSig = sig;
        _lastExtRenderAt = now;
        renderExt();
        if (typeof projArchiveCheck === "function") projArchiveCheck(ext);
      }
      if (view === "ext") renderExtHead();
      if (view === "ext") syncSessCardEnded(sessCardOf($("#x-thread"))); // its listing may only now say it goes on, or ended
      followRestoredExt(); // its row may only now name the conversation a pane runs
      return;
    }
    const changed = sig !== _lastHistSig;
    hist = next;
    if (changed || now - _lastHistRenderAt >= 30000) {
      _lastHistSig = sig;
      _lastHistRenderAt = now;
      renderHist();
    }
    if (changed && view === "calico") renderSuper();
    if (changed && typeof projSideDraw === "function") projSideDraw();
    if (changed && typeof projArchiveCheck === "function") projArchiveCheck(hist);
    if (changed && superSearchOpen) window.__calicoRefreshSearchResults?.();
    if (changed && drawerShell().isWorkerOpen() && !drawerShell().workerPaneId) {
      syncWorkerDrawerMeta();
      const curCtx = resolveWorkerContext();
      const target = curCtx.transcriptTarget || curCtx.past;
      const sameInflight = !!(wdThreadEl?._awaitingLoad && wdThreadEl?._loadingTranscriptSession && target?.session && wdThreadEl._loadingTranscriptSession === target.session);
      if (!wdThreadEl?._msgs && target && !sameInflight) openWorkerDrawerStream({ preserve: true });
    }
    if (view === "ext" && extCur?.startsWith("h:")) renderHistHead(extCur.slice(2));
  }
  // The machine a row names when shown, never where it routes: none for a Hub's own computer, this one's ("") or a
  // linked one's ("!" + key, as loadHubList tags it).
  const shownMachine = (m) => (m && m[0] !== "!" ? m : "");

  // ───────────────────────────── ended sessions: read them, continue them
  let _lastHistSig = "", _lastHistRenderAt = 0;
  function ensureHistoryLoaded() {
    if (!hist.length && !_lastHistSig && typeof loadHistory === "function") loadHistory();
  }
  let _histIndexCache = { ref: null, len: -1, byName: new Map(), bySession: new Map(), bySid: new Map(), byId: new Map(), routers: [] };
  // The agent whose log a conversation is: a standalone TUI plugin its own machine declares as a native CLI
  // (detect_as, as the Hub's resolveTranscriptKind) writes that CLI's; never by name, nor another Hub's or machine's plugins.
  function transcriptKindOf(s) {
    const kind = normTranscriptKind(s.kind);
    const p = !s.hub && kind ? pluginCatalogByMachine.get(s.machine || "")?.plugins?.find((x) => x && !x.builtin_override && x.id === kind) : null;
    const base = p?.protocol === "tui" ? normTranscriptKind(p.detect_as) : "";
    return base === "claude" || base === "codex" || base === "agy" ? base : kind;
  }
  const transcriptKey = (s) => JSON.stringify([s.hub || "", s.machine || "", transcriptKindOf(s), s.session]);
  const UUID_FULL_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
  function getHistIndex() {
    const arr = hist || [];
    if (_histIndexCache.ref === arr && _histIndexCache.len === arr.length) return _histIndexCache;
    const byName = new Map();
    const bySession = new Map();
    const bySid = new Map(); // a conversation's newest ended record (01's sidOf)
    const byId = new Map();
    const routers = [];
    const newest = (m, k, h, endedMs) => {
      const prev = m.get(k);
      if (!prev || endedMs >= (+new Date(prev.ended) || 0)) m.set(k, h);
    };
    for (let i = 0; i < arr.length; i++) {
      const h = arr[i];
      if (!h) continue;
      const endedMs = +new Date(h.ended) || 0;
      const item = { h, endedMs };
      if (h.id) byId.set(h.id, h);
      if (h.session) newest(bySession, transcriptKey(h), h, endedMs);
      if (h.sid) newest(bySid, sidOf(h), h, endedMs);
      if (h.name === ROUTER) routers.push(item);
      if (h.name) {
        let list = byName.get(h.name);
        if (!list) { list = []; byName.set(h.name, list); }
        list.push(item);
      }
    }
    _histIndexCache = { ref: arr, len: arr.length, byName, bySession, bySid, byId, routers };
    return _histIndexCache;
  }
  // A worker's ended session by its handle: the first that ended at/after `at` (its start: never an earlier run's),
  // never a personal one the human started in a Calico pane (calico_born) under that handle; with a scope (the
  // worker), only on its Hub, machine and kind. Of two that would do, two Hubs', machines' or agents' (no scope, or
  // one of no kind) or, for a worker, two conversations, neither.
  const workerHist = (name, at, scope = null, requireEmptySession = false) => {
    if (!name) return null;
    const t = +new Date(at) || 0;
    const kind = scope ? transcriptKindOf({ ...scope, machine: machineOfPane(scope) }) : "";
    let best = null, bestMs = Infinity, place = "", conv = "";
    for (const { h, endedMs } of getHistIndex().byName.get(name) || []) {
      if (h.calico_born || (requireEmptySession && h.session) || endedMs < t) continue;
      if (scope && ((h.hub || "") !== (scope.hub || "") || (h.machine || "") !== machineOfPane(scope)
        || (kind && transcriptKindOf(h) !== kind))) continue;
      const p = transcriptKey({ ...h, session: "" }), c = h.session ? transcriptKey(h) : "";
      if ((place && p !== place) || (scope && conv && c && c !== conv)) return null;
      place = p; conv ||= c;
      if (endedMs < bestMs) { best = h; bestMs = endedMs; }
    }
    return best;
  };
  // A worker's own ended session: the one the Hub names (hist_id) or its conversation, each only on its Hub, machine
  // and kind (one of no kind has no conversation to match); with no conversation known, by its handle (workerHist).
  function archiveForWorker(w) {
    if (!w) return null;
    const idx = getHistIndex();
    const key = { hub: w.hub, machine: machineOfPane(w), kind: w.kind, session: w.session };
    const own = (h) => !!h && (h.hub || "") === (key.hub || "") && (h.machine || "") === key.machine
      && (!w.kind || transcriptKindOf(h) === transcriptKindOf(key)) && (!w.session || h.session === w.session);
    const byId = w.hist_id ? idx.byId.get(w.hist_id) : null;
    if (own(byId)) return byId;
    if (w.session) {
      return (w.kind ? idx.bySession.get(transcriptKey(key)) : null) || workerHist(w.name, w.created_at, w, true);
    }
    return workerHist(w.name, w.created_at, w, false);
  }
  // Ended Calico session closest to a legacy handover/dream line.
  const routerHist = (at) => {
    const t = +new Date(at);
    if (!t) return null;
    const routers = getHistIndex().routers;
    let best = null, bestDiff = 10 * 60e3;
    for (let i = 0; i < routers.length; i++) {
      const d = Math.abs(routers[i].endedMs - t);
      if (d < bestDiff) { best = routers[i].h; bestDiff = d; }
    }
    return best;
  };
  let _lastHistOkAt = 0;
  // force: asked anew even with a list on its way (one older lands nowhere once it has).
  function loadHistory(opts = {}) {
    if (opts?.minIntervalMs > 0 && _lastHistOkAt > 0 && (Date.now() - _lastHistOkAt) < opts.minIntervalMs) return Promise.resolve();
    if (!opts?.force && document.hidden && hist.length) return Promise.resolve();
    return loadSessionLists("hist", !!opts?.force);
  }
  function isDirtyHistTitle(t) {
    const s = cleanLabel(t);
    if (!s) return false;
    if (s.includes(" _bridge ") || s.endsWith(" _bridge")) return true;
    const first = (s.split(/\s+/)[0] || "").replace(/…+$/, "");
    if (!first) return false;
    if (/^(?:\/|~\/)/.test(first) && !/\s/.test(s)) return true;
    const low = first.replace(/^\/+/, "").toLowerCase();
    if (first.includes("/") && /(?:^|\/)calico(?:\.exe)?$/.test(low)) return true;
    if (/\/(?:\.local\/bin|usr\/local\/bin|usr\/bin)\//.test("/" + low)) return true;
    if (/^(?:home|users|usr|opt|var|tmp|mnt|volumes|root|data\d+)\/[^/\s]+\//.test(low)) return true;
    return false;
  }
  // Calico's workers by identity: handle on their Hub and machine, and conversation (transcriptKey).
  const workerHandleKey = (s) => JSON.stringify([s.hub || "", machineOfPane(s), s.name || ""]);
  let _workerIdCache = { ref: null, len: -1, handles: new Set(), sessions: new Set() };
  function workerIds() {
    const ws = allKnownWorkers();
    if (_workerIdCache.ref === ws && _workerIdCache.len === ws.length) return _workerIdCache;
    const handles = new Set(), sessions = new Set();
    for (const w of ws) {
      if (w?.name) handles.add(workerHandleKey(w));
      if (w?.session) sessions.add(transcriptKey({ ...w, machine: machineOfPane(w) }));
    }
    return (_workerIdCache = { ref: ws, len: ws.length, handles, sessions });
  }
  // transcriptKey reads the plugin catalog, and sidOf the sids merged so far: a newly loaded catalog or a new
  // sid_aliases re-keys both indexes on their next use.
  function dropTranscriptKeyCaches() { _histIndexCache.ref = null; _workerIdCache.ref = null; }
  // A worker's ended session: under a worker's handle on its own Hub and machine; one the Hub started (calico_born)
  // only as a conversation Calico owns (`owned`, a worker's by default).
  const isWorkerHist = (h, owned = workerIds().sessions) => !!(h?.name && workerIds().handles.has(workerHandleKey(h))
    && (!h.calico_born || (!!h.session && owned.has(transcriptKey(h)))));
  const histName = (h) => {
    if (!h) return "";
    const lbl = cleanLabel(h.label);
    if (lbl) return lbl;
    const t = cleanLabel(h.title);
    const isRouter = h.name === ROUTER;
    // Hub-titled assistant sessions ("Calico · 交接前的会话（…）") show the nickname.
    if (t && !isDirtyHistTitle(t)) return isRouter ? t.replace(/^Calico(?= · )/, () => identityDisplayName()) : t;
    if (isRouter) return identityDisplayName();
    // A personal session untitled by its agent never goes by its internal or hand-typed name (title()).
    if (!h.created_by && !isSystemAgentName(h.name) && !isWorkerHist(h)) return tx("side.newSession", "新会话");
    return (h.name && !autoName(h.name) ? h.name : base(tilde(h.cwd)));
  };
  const histOnline = (h) => !h.machine || (state.machines || []).some((m) => m.id === h.machine && m.online);
  const renderHist = () => renderSessions();
  // `s:<kind>/<session>[@machine]`: a sent @-reference no list has, read-only by exactly these.
  function sessionRefOf(id) {
    const m = String(id || "").startsWith("s:") && ("/s/" + id.slice(2)).match(SESSION_REF_TARGET_RE);
    const ref = m && { kind: m[1], session: m[2], machine: m[3] || "" };
    // Any way in (a hand-made `#/x/s:…` too) passes the sent-reference check: full Codex ids only.
    return ref && sessionCiteTarget(ref) ? ref : null;
  }
  // #x-composer's draft scope for page id (extCur): the conversation of the outside row or ended record it shows
  // (01's sidOf), the same draft its pane shows; else one of the page's own.
  function extDraftScope(id) {
    const o = id.startsWith("h:") ? hist.find((x) => x.id === id.slice(2)) : id.startsWith("s:") ? null : ext.find((x) => x.id === id);
    return sidOf(o) || "x:" + id;
  }
  function currentHistory() {
    return extCur?.startsWith("h:") ? getHistIndex().byId.get(extCur.slice(2)) : null;
  }
  // A draft overrides this clock-out's saved mode. Snapshot what the picker
  // shows on send, even if a backfill lands while a file uploads.
  function resumePicks(h) {
    const settings = actsOf(h).resume_settings;
    if (!settings) return null;
    const picked = sessionDrafts.resume.get(h.id);
    if (picked && picked.ended === h.ended) return picked.input;
    return settings.permissions?.length ? { permission: h.perm || "" } : null;
  }
  function renderHistHead(hid, ref = null) {
    xComposer?.syncScope(); // its record (and so its conversation) may have just landed
    const h = ref ? null : hist.find((x) => x.id === hid);
    const on = h && histOnline(h);
    const rec = h || ref;
    $("#x-name").textContent = h ? histName(h) : ref ? ref.session : tx("ext.endedTitle", "已结束的会话");
    const xKindEl = $("#x-kind");
    if (xKindEl) {
      if (rec && rec.kind) {
        const badge = actsOf(h).resume_settings ? { kind: rec.kind } : rec;
        const hb = renderEngineModelBadge({ kind: badge.kind, model: badge.model, effort: badge.effort, machine: rec.machine || "", allowCatalogDefault: false, className: "eng-meta-sm" });
        xKindEl.classList.add("is-eng-badge");
        xKindEl.innerHTML = hb.html;
        xKindEl.title = hb.tip || engineDisplayName(rec.kind);
      } else {
        xKindEl.classList.remove("is-eng-badge");
        xKindEl.textContent = "";
        xKindEl.title = "";
      }
    }
    // A session a message sent from here reopens (its actions' send "resume": one this Hub put away off duty, here
    // on this computer): reading it starts nothing (resumeHist). Others with resume args keep their continue button.
    const acts = actsOf(h), offDuty = acts.send === "resume";
    // A branch a fork made but could not open (forkPane put it aside): read here, continued as itself.
    const forked = !!h && h.reason === "fork" && !shownMachine(h.machine);
    $("#x-tag").textContent = ref ? tx("ext.readonly", "只读") : offDuty ? tx("ext.offDuty", "已下班") : forked ? tx("ext.forkAside", "未打开的分支") : h?.archived ? tx("st.archived", "已归档") : tx("st.ended", "已结束");
    $("#x-status").className = "status ended";
    $("#x-status").textContent = h ? tx("ext.endedAt", "结束于 {ago}", { ago: ago(h.ended) }) : "";
    $("#x-cwd").textContent = h ? (shownMachine(h.machine) ? machineName(h.machine) + " · " : "") + tilde(h.cwd) : ref?.machine ? machineName(ref.machine) : "";
    $("#x-note").textContent = ref || offDuty ? "" : !h ? tx("ext.goneRecord", "这条记录已经不在了。")
      : !acts.resume ? "" : forked ? tx("ext.forkAsideNote", "这是分叉出的分支，还没能在 Calico 里打开（可能正被别的客户端占着）。这里只能看；那边关掉它后，继续会接着这个分支打开，不会再分叉。") + (h.draft ? tx("ext.forkDraft", "分叉时的提问会放回输入框，不会自动发送。") : "")
      : on ? tx("ext.continueOnline", "继续会{onMachine}用同一个会话重新打开 {kind}，之前的上下文都还在。", { onMachine: shownMachine(h.machine) ? tx("ext.continueOnMachine", "在 {machine} 上", { machine: machineName(h.machine) }) : "", kind: KIND_LABEL[h.kind] || h.kind })
      : tx("ext.continueOffline", "{machine} 现在不在线，连上后才能继续。", { machine: machineName(h.machine) });
    const b = $("#x-takeover");
    b.textContent = tx("ext.continueSession", "继续这个会话");
    b.className = "btn ghost small";
    b.hidden = !!ref || offDuty || (!!h && !acts.resume);
    b.disabled = !on;
    syncRemindBell($("#x-remind"), extRemindSrc());
    syncExtArchive();
    $("#x-composer").hidden = !offDuty;
    $("#x-resume-hint").hidden = !offDuty;
    $("#x-hint").hidden = offDuty;
    xInput.syncMode?.();
    if (offDuty) xInput.placeholder = agentInputPlaceholder(h.kind);
    syncResumePicks(offDuty ? h : null);
    $("#x-working").hidden = true;
  }
  // The history page's read of its log (openHist), let go on leaving it (closeExt).
  let histRead = null;
  async function openHist(hid, restore = null, ref = null) {
    const key = (ref ? "s:" : "h:") + hid;
    const cacheKey = "grouped:" + key; // its whole turns, never a worker drawer's plain read of the same record ("h:")
    const el = $("#x-thread");
    const token = el._histOpen = {};
    const read = histRead = new AbortController();
    const mine = () => view === "ext" && extCur === key && el._histOpen === token;
    resetEarlier(el, null); el._msgs = null;
    el._live = endedLiveCtx; el._workSteps = new Map(); el._workURL = null; // a finished log: every turn done
    el._restore = restore && !restore.atBottom ? restore : null;
    clearSessCard(sessCardOf(el));
    openSessCard(sessCardOf(el), "");
    primeThread(el, cacheKey);
    if (!ref && !hist.some((h) => h.id === hid)) await loadHistory();
    if (!mine()) return;
    renderHistHead(hid, ref);
    const h = ref || hist.find((x) => x.id === hid);
    if (!h) { el.innerHTML = ""; el._restore = null; return; }
    const q = new URLSearchParams({ kind: h.kind, session: h.session });
    if (!ref) q.set("cwd", h.cwd); // a reference's link cwd is never trusted
    if (h.machine) q.set("machine", h.machine);
    openSessCard(sessCardOf(el), `/api/transcript/overview?${q}`, true);
    const g = new URLSearchParams(q);
    g.set("grouped", "1"); // whole turns as the hub groups them; an older computer answers plain messages
    try {
      const r = await readTranscript(g, { signal: read.signal });
      if (mine()) {
        resetEarlier(el, (c) => `/api/transcript?${g}&before=${c}`);
        el._workURL = (w) => `/api/transcript/work?${q}&from=${w.from}&to=${w.to}&block=${encodeURIComponent(w.block)}`;
        el._msgs = r.messages || []; el._liveEarlier = r.earlier || 0;
        keepThread(cacheKey, el._msgs);
        el._redraw = () => {
          if (!mine()) return;
          drawThread(threadMsgs(el), el, tx("ext.noMsgs", "这个会话没有消息。"));
          loadOpenWork(el);
        };
        el._redraw();
      }
    } catch (err) {
      if (mine()) { // no messages to list beside the error, nor a list read still on its way
        el._restore = null; el.innerHTML = `<div class="thread-empty">${esc(err.message)}</div>`;
        openSessCard(sessCardOf(el), "");
      }
      // Its Claude Code / Codex log is gone from that computer: a record nothing can open again leaves the list.
      // ponytail: other kinds may be placed by discovery alone, recent ones only, so their miss proves nothing.
      if (!ref && err.status === 404 && (h.kind === "claude" || h.kind === "codex")) void forgetHist(h.id);
    }
  }
  // Shown gone at once, on the projection alone: the next list, asked in full (no ETag), says for good.
  async function forgetHist(hid) {
    apiEtags.delete("history");
    await api(`/api/history/${encodeURIComponent(hid)}/delete`, { body: {} }).catch(() => {});
    hist = hist.filter((x) => x.id !== hid);
    renderHist();
    if (store.get("last") === "#/h/" + encodeURIComponent(hid)) store.set("last", "#/calico");
  }
  async function continueHist(hid) {
    const h = hist.find((x) => x.id === hid);
    if (!actsOf(h).resume) return;
    const b = $("#x-takeover");
    b.disabled = true; b.textContent = tx("ext.opening", "正在打开…");
    try {
      await resumeHist(h);
    } catch (err) {
      toast(err.message, "attn");
      if (view === "ext" && extCur === "h:" + hid) renderHistHead(hid);
    }
  }
  // Reopen ended session h in a pane with its own resume args (its actions): the same conversation, title, model
  // and effort. With text (sent from its history page, only where its actions send "resume") it starts only now,
  // with text as its first message, its pane first where its actions say early (and its first message shows at
  // once). The Hub starts a session once and names
  // the pane already running it. A message that did not go out stays its conversation's draft: on the history
  // page when no pane came of it, else on the pane (launchEarly does that for its own launch), which the answer
  // names with it. A launch still starting (launchEarly) keeps h, to reopen should it fail: the Hub forgets h
  // once the session runs (watchEndings). Only a page still on h follows it to the pane. A fork's branch the Hub
  // answers plainly, once it saw the pane run it, so a failure leaves text and its draft here.
  // A linked Hub's reopens on that Hub alone, never this one, its machine there untagged ("!hub" → "", "m!hub" → "m"):
  // this Hub's own rebuilds all but its label and first message from its record (00b's histCmd).
  // op: text's delivery (00b), as the history page's composer sent it. Its message not in (refused, or nobody can
  // tell) is thrown back to that composer once all else here is done, restoreKey the conversation the answer named,
  // where it puts back draft and files as written (bindComposer); an early one settles later (the answer's later).
  async function resumeHist(h, text = "", op = "", picks = null) {
    const acts = actsOf(h), c = histCmd(h), hub = c.hub, action = text ? "resume-send" : "resume";
    if (!acts.resume || (text && acts.send !== "resume")) throw new Error(tx("detail.cantSend", "这个会话现在不能从这里发送；草稿会保留"));
    const input = { label: histName(h).slice(0, 40), prompt: text, ...picks };
    const early = !!text && !!acts.early && hub === null;
    let r, fail = null; // fail: the message did not go in, or nobody can tell
    try {
      r = early ? await launchEarly(input, "/api/session/" + action, { echo: true, target: c.target, local: true, stub: h, op })
        : await sessionCommand(c, action, input, op);
    } catch (err) {
      // Already running (session_live), or started with its message not in (a delivery's answer, 00b): that pane.
      const live = err.code === "session_live", pane = live ? err.data?.pane_id : !err.status && err.data?.pane_id;
      if (!pane) {
        if (err.data?.history_id) await loadHistory({ force: true }).catch(() => {}); // a fork the Hub put back, maybe dropped meanwhile
        throw err;
      }
      r = live ? { pane_id: hub ? tagged(pane, hub.key) : pane, sid: err.data.sid, warning: tx("ext.resumeLive", "这个会话已经在运行，已打开它") } : err.data;
      fail = text ? err : null;
    }
    // An answer saying nothing of its message (a linked Hub's): a warning, the message not sent, says it did not go in.
    if (!fail && text && !r.starting && !r.delivery && r.warning && r.sent !== true) fail = { delivery: "rejected" };
    const key = noteLaunch(r, h.hub);
    if (h.draft) paneComposer?.putBack(key, parseUserParts(h.draft).bodyRaw); // a fork put aside: its question, never sent
    if (fail) fail = Object.assign(new Error(r.warning || fail.message), { delivery: fail.delivery || "rejected", restoreKey: key });
    else if (r.warning) toast(r.warning, "attn");
    if (!early) await forgetHist(h.id);
    if (view === "ext" && extCur === "h:" + h.id) {
      replaceHash("#/p/" + encodeURIComponent(r.pane_id));
      route();
    }
    if (fail) throw fail;
    return r.later && { later: r.later, key };
  }
  // Off-duty sessions this Hub put away leave its state for history: fetch that now rather than on the next
  // poll. Any own pane with a conversation that went may be one, as a lost update can skip its off-duty row:
  // its history entry (by sid) says. An open one becomes that entry's page, which shows the same conversation's
  // draft and files; a parked one's wait there, as they would on a pane resuming it. Only the pane's latest
  // release follows, and only while the pane stays empty: one running again (any conversation) keeps its page.
  const releasedPanes = new Map(); // pane id → the agent that last left it
  let leftOpen = null; // the agent that left the open pane: reopened elsewhere (another tab's switchRun), its page goes along
  function followReleasedPanes(prevAgents, nextAgents) {
    const left = new Set((nextAgents || []).map((b) => b?.pane_id));
    const on = leftOpen && view === "pane" && current === leftOpen.pane_id && runSwitch !== current && !left.has(current)
      && (nextAgents || []).find((b) => sidOf(b) === sidOf(leftOpen));
    if (on) { leftOpen = null; replaceHash("#/p/" + encodeURIComponent(on.pane_id)); route(); }
    const gone = (prevAgents || []).filter((a) => a?.sid && !a.machine && !a.hub && !left.has(a.pane_id));
    if (!gone.length) return;
    leftOpen = gone.find((a) => view === "pane" && a.pane_id === current) || leftOpen;
    for (const a of gone) releasedPanes.set(a.pane_id, a);
    loadHistory({ force: true }).then(() => {
      for (const a of gone) {
        if (releasedPanes.get(a.pane_id) !== a) continue;
        releasedPanes.delete(a.pane_id);
        const h = getHistIndex().bySid.get(sidOf(a));
        if (h?.reason !== "off_duty" || view !== "pane" || current !== a.pane_id
          || (state.agents || []).some((b) => b?.pane_id === a.pane_id)) continue;
        replaceHash("#/h/" + encodeURIComponent(h.id));
        route();
      }
    });
  }
  // An outside session's page (#/x/) whose conversation a personal pane (duty: never a worker's) runs now, as the live
  // state lists it (never the cached one): that pane, where the page, its draft and its files go (02's route); else "".
  // Its row names the conversation (Hub and sid). With no such row (gone once taken over), a link to a Codex App
  // thread desktop.go lists as "cx-"+session names this computer's own Codex pane running that very session.
  function restoredExtPane(id) {
    if (!snapshotChannels.state.lastAppliedSource || !id) return "";
    const k = sidOf(ext.find((x) => x.id === id));
    const a = (state.agents || []).find((v) => v?.is_agent && v.duty && (k ? sidOf(v) === k
      : !v.hub && !v.machine && v.kind === "codex" && v.session && "cx-" + v.session === id));
    return a?.pane_id || "";
  }
  // A page still on such a link goes to the pane once the live state (01's receiveStateSnapshot) or its row says so.
  function followRestoredExt() {
    if (view === "ext" && restoredExtPane(extCur)) route();
  }
  // Where conversation o (its Hub and sid) shows now: its live pane, its outside row, its ended record; "" if none.
  function sidRoute(o) {
    const k = sidOf(o), same = (x) => !!k && sidOf(x) === k;
    const a = k && (state.agents || []).find(same), e = k && !a && ext.find(same), h = k && !a && !e && getHistIndex().bySid.get(k);
    return a ? "#/p/" + encodeURIComponent(a.pane_id) : e ? "#/x/" + encodeURIComponent(e.id) : h ? "#/h/" + encodeURIComponent(h.id) : "";
  }
  // Its agent's own title, as on every personal session (title()).
  const extName = (e) => e.title || tx("side.newSession", "新会话");
  // A session outside herdr running a round right now.
  const extGoing = (e) => !!(e?.live && e.status !== "idle" && e.status !== "unknown");
  // In 上班喵: this Hub's clock keeps it there while it runs and for its countdown after, as its own
  // sessions; a linked Hub's, or one without a clock, only while it runs.
  const extOnDuty = (e) => (!e.hub && e.duty ? e.duty === "on" : extGoing(e));
  // The listed session outside herdr this tab shows, for syncPaneView.
  function shownExt() { return view === "ext" && extCur ? ext.find((x) => x.id === extCur) : null; }
  function splitSearchTerms(q) {
    return [...new Set(String(q || "").trim().split(/\s+/).filter(Boolean))];
  }
  function highlightTermsHTML(text, q) {
    const raw = String(text || "");
    const terms = splitSearchTerms(q).sort((a, b) => b.length - a.length);
    if (!terms.length || !raw) return esc(raw);
    const re = new RegExp("(" + terms.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + ")", "gi");
    let out = "", pos = 0;
    for (const m of raw.matchAll(re)) {
      if (m.index > pos) out += esc(raw.slice(pos, m.index));
      if (!m[0]) continue;
      out += `<mark>${esc(m[0])}</mark>`;
      pos = m.index + m[0].length;
    }
    if (pos < raw.length) out += esc(raw.slice(pos));
    return out;
  }
  function snippetAroundTerms(text, q, maxLen = 78) {
    const raw = String(text || "").replace(/\s+/g, " ").trim();
    if (!raw) return "";
    if (raw.length <= maxLen) return raw;
    const terms = splitSearchTerms(q).map((t) => t.toLowerCase());
    const low = raw.toLowerCase();
    let hitPos = -1;
    for (const t of terms) {
      const idx = low.indexOf(t);
      if (idx >= 0 && (hitPos < 0 || idx < hitPos)) hitPos = idx;
    }
    if (hitPos <= 16) return raw.slice(0, maxLen - 1).trimEnd() + "…";
    const start = Math.max(0, hitPos - 18);
    const end = Math.min(raw.length, start + maxLen - 2);
    return (start > 0 ? "…" : "") + raw.slice(start, end).trim() + (end < raw.length ? "…" : "");
  }
  const TASK_STATUS_PREFIX_MAP = new Map([
    ["等我", "blocked"], ["等我处理", "blocked"], ["待确认", "blocked"], ["blocked", "blocked"], ["status:blocked", "blocked"],
    ["进行中", "active"], ["在跑", "active"], ["active", "active"], ["running", "active"], ["status:active", "active"],
    ["已结束", "ended"], ["已完成", "ended"], ["已中止", "ended"], ["ended", "ended"], ["done", "ended"], ["stopped", "ended"], ["status:ended", "ended"],
    ["已归档", "archived"], ["归档", "archived"], ["archived", "archived"], ["status:archived", "archived"],
  ]);
  function parseTaskStatusPrefix(raw) {
    const trimmed = String(raw || "").trim();
    if (!trimmed) return { statusFilter: "", textQuery: "" };
    const parts = trimmed.split(/\s+/);
    const mapped = TASK_STATUS_PREFIX_MAP.get(parts[0].toLowerCase()) || "";
    if (!mapped) return { statusFilter: "", textQuery: trimmed };
    return { statusFilter: mapped, textQuery: parts.slice(1).join(" ").trim() };
  }
  // The removed project Dream's panes by their exact names and labels (the Hub's projectDreamNames / projectDreamLabels):
  // their ended records keep its old sessions Calico's own. A name only starting alike is the user's.
  const PD_SLOT_NAME_RE = /^calico-project-dream(?:-[1-3])?$/, PD_SLOT_LABEL_RE = /^calico · project dream(?: [1-3])?$/;
  const isSystemAgentName = (name) => name === ROUTER || name === "calico-dream" || PD_SLOT_NAME_RE.test(name || "");
  // Calico's own router and dream panes (an old project Dream's too), as the Hub tells them (isHubSystemPane): its name can lag, its workspace label doesn't.
  const isSystemPane = (a) => !!a && (a.hubRouter || isSystemAgentName(a.name) || a.workspace_label === "calico · router" ||
    a.workspace_label === "calico · dream" || PD_SLOT_LABEL_RE.test(a.workspace_label || ""));
  // The status sidebar's sessions as the current projection (state, ext, hist) lists them: each personal conversation
  // once, as its pane, else its outside row, else its newest ended record. One is its sid (sidOf, which names the Hub),
  // else, for a row of none, its full native session (transcriptKey): two sids are two conversations whatever session
  // they name. A Hub whose state fails keeps its last panes there (00a, stale), so what they run never passes for
  // ended. Calico's own (its router and dreams, its workers' conversations) stay apart; system panes stay in state for
  // dialogs and direct links. One archived (archiveSession) lists only as a pane.
  // One selection for every list that shows them (the status sidebar, 07e's project rows, search, the @-picker), made
  // once per projection: anew only when state's panes, ext, hist or what keys them (workerIds: the workers, sid
  // aliases, plugin catalogs) changed.
  let sessionPick = null;
  function buildCalicoSessionFilter() {
    const agents = state?.agents || [], ids = workerIds(), p = sessionPick;
    if (p && p.agents === agents && p.n === agents.length && p.ext === ext && p.nx === ext.length && p.hist === hist && p.nh === hist.length && p.ids === ids) return p.f;
    const f = pickCalicoSessions(agents);
    sessionPick = { agents, n: agents.length, ext, nx: ext.length, hist, nh: hist.length, ids, f };
    return f;
  }
  function pickCalicoSessions(agents) {
    // One conversation is one agent's (kind) on one Hub and machine (a pane's by its id's @ suffix, machineOfPane);
    // another agent's same id is another session.
    const sessionKey = (s) => (s?.session ? transcriptKey({ ...s, machine: machineOfPane(s) }) : "");
    // Every worker's conversation; Calico's panes and ended sessions join below.
    const ownedSessions = new Set(workerIds().sessions);
    const isCalicoHist = (h) => !!(h && (isSystemAgentName(h.name) || h.created_by || isWorkerHist(h, ownedSessions)));
    const addSess = (s) => {
      const k = sessionKey(s);
      if (k) ownedSessions.add(k);
    };
    // A row's whole native session (session_bindings.go wholeNative): no path, a Codex one only by its full ID; else "".
    const nativeKey = (s) => {
      if (!s?.session || /[/\\]/.test(s.session)) return "";
      const m = { ...s, machine: machineOfPane(s) }, kind = transcriptKindOf(m);
      return (kind !== "codex" && kind !== "windows-codex") || UUID_FULL_RE.test(s.session) ? transcriptKey(m) : "";
    };
    // The conversations shown so far: their sids, and their full native sessions (true where a row of no sid names one).
    const sids = new Set(), natives = new Map();
    const picked = (s, k = nativeKey(s)) => (s.sid ? sids.has(sidOf(s)) || !!natives.get(k) : natives.has(k));
    const pick = (s) => {
      const k = nativeKey(s);
      if (s.sid) sids.add(sidOf(s));
      if (k) natives.set(k, !s.sid || !!natives.get(k));
    };
    const panes = new Map();
    // Of two panes listing one conversation (a resume still leaving its old pane), one not from a stale sample, else the newer run.
    const fresher = (x, y) => (!x.stale - !y.stale) || liveCreatedMs(x) - liveCreatedMs(y);
    for (const a of agents) {
      if (!a) continue;
      const system = isSystemPane(a);
      if (system || isCalicoOwned(a)) addSess(a);
      if (a.is_agent) pick(a);
      if (system) continue;
      const k = sideKey(a, "pane"), was = panes.get(k);
      if (!was || fresher(a, was) > 0) panes.set(k, a);
    }
    for (const h of hist) {
      if (isCalicoHist(h)) addSess(h);
    }
    const isCalicoExternal = (e) => {
      if (!e) return false;
      const k = sessionKey(e);
      if (k && ownedSessions.has(k)) return true;
      const t = String(e.title || "").trim();
      if (t.startsWith("[calico]") || t.startsWith("You are worker ")) return true;
      return false;
    };
    // An outside row of a conversation a pane runs is that pane (/api/external, polled apart, may list it from before).
    const visibleExt = [];
    for (const e of ext) {
      if (!e?.id || e.archived || isCalicoExternal(e) || picked(e)) continue;
      visibleExt.push(e);
      pick(e);
    }
    // An ended record whose conversation shows as a pane or outside row is that row. Of the rest that list (not
    // Calico's, a sid's newest), in hist's order: of one whole native session's, the last ended, unless both have a sid.
    const { bySid } = getHistIndex();
    const rows = [], newest = new Map(), endedMs = (h) => +new Date(h.ended) || 0;
    for (const h of hist) {
      if (!h?.id || h.archived || isCalicoHist(h) || (h.sid && bySid.get(sidOf(h)) !== h)) continue;
      const k = nativeKey(h);
      if (picked(h, k)) continue;
      rows.push([h, k]);
      const n = k && newest.get(k);
      if (k && (!n || endedMs(h) >= endedMs(n))) newest.set(k, h);
    }
    const visibleHist = [];
    for (const [h, k] of rows) {
      const n = k && newest.get(k);
      if (!n || n === h || (h.sid && n.sid)) visibleHist.push(h);
    }
    return { visibleAgents: [...panes.values()], visibleExt, visibleHist, isCalicoExternal, isCalicoHist };
  }
  // Workers ended longer ago than the Hub lists (12h): asked for as a search in the sidebar wants them, and again only once
  // later ones may have left its list. For searches alone: whose a session is (workerIds) goes by those the Hub lists.
  var olderWorkers = { list: null, at: 0, load: null, failed: false };
  const hasOlderWorkers = () => (!olderWorkers.list || Date.now() - olderWorkers.at >= 12 * 3600e3) && !!sup?.ended_workers_truncated;
  function loadOlderWorkers() {
    if (olderWorkers.load || !hasOlderWorkers()) return;
    const mine = olderWorkers;
    const at = Date.now();
    mine.failed = false;
    mine.load = api("/api/super?workers=all").then((r) => { mine.list = r.workers.filter((w) => w.ended); mine.at = at; }).catch(() => { mine.failed = true; }).then(() => {
      mine.load = null;
      if (mine !== olderWorkers) return; // signed out meanwhile
      renderSessions();
      if (superSearchOpen) window.__calicoRefreshSearchResults?.();
    });
  }
  function resetOlderWorkers() {
    olderWorkers = { list: null, at: 0, load: null, failed: false };
  }
  function searchableWorkers() {
    const ws = allKnownWorkers();
    if (!olderWorkers.list) return ws;
    // A name used again is another worker; an index entry tells the time to the second.
    const key = (w) => `${w.name || ""}|${Math.floor(parseCreatedMs(w.created_at) / 1000)}`;
    const seen = new Set(ws.map(key));
    return ws.concat(olderWorkers.list.filter((w) => !seen.has(key(w))));
  }
  function collectSearchableTasks(wtMap = null, allEntries = null) {
    const entries = allEntries || chatEntries();
    const workers = searchableWorkers();
    const many = (state?.machines || []).length > 1;
    const { visibleAgents, visibleExt, visibleHist, isCalicoHist } = buildCalicoSessionFilter();

    const out = [];
    // An ended worker a live row already shows: the one its pane runs, or any under a handle a pane of Calico's has.
    const liveWorkers = new Set();
    const liveWorkerNames = new Set();
    const matchedHistIds = new Set();

    for (const a of visibleAgents) {
      const w = findWorkerForAgent(a);
      const isCalico = isCalicoOwned(a);
      if (w) liveWorkers.add(w);
      if (isCalico && a.name) liveWorkerNames.add(a.name);
      const liveArch = w?.session ? archiveForWorker(w) : (a.sid ? getHistIndex().bySid.get(sidOf(a)) : null);
      if (liveArch?.id) matchedHistIds.add(liveArch.id);
      const effStatus = effectiveAgentStatus(a);
      const displayTitle = a.is_agent ? title(a) : (a.workspace_label || base(tilde(a.cwd)));
      const linked = a.is_agent && wtMap ? (wtMap.get(a.name) || null) : null;
      const sum = a.is_agent ? agentTaskSummary(a, w, linked, entries) : { short: "", full: "" };
      const goal = w?.task ? extractGoalFromTask(w.task) : { goal: "", full: "" };
      const rawBrief = sum.full || sum.short || goal.full || goal.goal || (w?.note ? firstCleanThreadLine(w.note) : "") || (a.topic && a.topic !== a.name ? a.topic : "") || "";
      const aBadge = renderEngineModelBadge({ kind: w?.kind || a.kind || "", run: resolveWorkerRunTuple(a, w, null), machine: a.machine ?? w?.machine ?? "", omitIcon: true });
      const subFallback = [aBadge.text || aBadge.engineName || "", many && a.machine ? machineName(a.machine) : "", a.cwd ? base(tilde(a.cwd)) : ""].filter(Boolean).join(" · ");
      const briefText = rawBrief && rawBrief !== displayTitle ? rawBrief : "";
      const rawSearchBrief = [rawBrief, w?.task || "", w?.note || "", w?.last_report || "", a.topic || "", subFallback].filter(Boolean).join(" ");
      let stateBucket = "active";
      let dotCls = "active";
      let stateLabel = tx("search.taskStatusActive", "进行中");
      let isAttn = false;
      const offDuty = isOffDuty(a), stop = stopKind(effStatus, a, w);
      if (offDuty) {
        stateBucket = "ended";
        dotCls = "ended";
        stateLabel = STATUS_LABEL[effStatus] || effStatus;
      } else if (effStatus === "blocked") {
        stateBucket = "blocked";
        isAttn = stop !== "router";
        dotCls = isAttn ? "blocked" : "active";
        stateLabel = blockedWorkerLabel(a, tx("search.taskStatusBlocked", "等我处理"), w);
      } else if (effStatus === "error") {
        stateBucket = "active";
        dotCls = "blocked";
        stateLabel = stopKindLabel(stop) || STATUS_LABEL[effStatus] || tx("search.taskStatusActive", "进行中");
        isAttn = true;
      } else if (effStatus === "done" || effStatus === "gone" || w?.ended) {
        stateBucket = "ended";
        dotCls = "ended";
        stateLabel = effStatus === "done" ? tx("st.done", "已完成") : tx("search.taskStatusEnded", "已结束");
      }
      const timeMs = parseCreatedMs(a.updated || w?.updated_at || w?.created_at || a.started || a.created_at);
      const startedMs = liveCreatedMs(a) || parseCreatedMs(w?.created_at || a.started || a.created_at);
      out.push({
        key: "p:" + (a.pane_id || a.name || ""),
        source: "live-agent",
        displayTitle,
        matchSlug: a.name || w?.name || "",
        briefText: briefText || subFallback,
        subText: briefText || subFallback,
        rawSearchBrief,
        stateBucket,
        dotCls,
        effStatus,
        stop,
        stateLabel,
        isAttn,
        timeMs,
        startedMs,
        kind: a.kind || "agent",
        glyphHtml: glyph(a),
        // Calico's, never offered as a personal session; it opens as a worker only when it runs one (else its pane).
        action: isCalico
          ? { kind: "worker", worker: w && !w.ended ? w.name : "", paneId: a.pane_id || "", histId: "" }
          : { kind: "pane", paneId: a.pane_id || "" },
        src: a,
      });
    }

    const seenEndedWorker = new Set();
    const endedWorkerItems = [];
    for (const w of workers) {
      if (!w || (!w.ended && w.status !== "gone") || isSystemAgentName(w.name)) continue;
      if (liveWorkers.has(w) || (w.name && liveWorkerNames.has(w.name))) continue;
      const wKey = `${w.name || ""}|${w.created_at || w.ended_at || ""}`;
      if (seenEndedWorker.has(wKey)) continue;
      seenEndedWorker.add(wKey);
      const h = archiveForWorker(w);
      const histId = h?.id || "";
      if (histId) matchedHistIds.add(histId);
      const displayTitle = workerLabelOf(w) || (h ? histName(h) : "") || w.name || "";
      const goal = w.task ? extractGoalFromTask(w.task) : { goal: "", full: "" };
      const briefText = goal.full || goal.goal || (w.note ? firstCleanThreadLine(w.note) : "") || (w.last_report ? firstCleanThreadLine(w.last_report) : "") || "";
      const timeMs = parseCreatedMs(w.ended_at) || parseCreatedMs(h?.ended) || Math.max(parseCreatedMs(w.updated_at), parseCreatedMs(w.report_at), parseCreatedMs(w.created_at));
      const kind = w.kind || h?.kind || "agent";
      const machine = w.machine || h?.machine || "";
      const wBadge = renderEngineModelBadge({ kind, run: resolveWorkerRunTuple(null, w, h), machine, omitIcon: true });
      const subFallback = [wBadge.text || wBadge.engineName || "", many && machine ? machineName(machine) : ""].filter(Boolean).join(" · ");
      const rawSearchBrief = [briefText, w.task || "", w.note || "", w.last_report || "", h?.title || "", subFallback].filter(Boolean).join(" ");
      const isAborted = w.status !== "failed" && w.status !== "error" && isWorkerAborted(w, h);
      const stateLabel = w.status === "failed"
        ? tx("st.execFailed", "执行失败")
        : w.status === "error"
          ? tx("st.error", "出错")
          : isAborted
            ? tx("dispatch.stopped", "已中止")
            : tx("search.taskStatusEnded", "已结束");
      const entry = {
        key: "w:" + wKey,
        source: "ended-worker",
        isArchivedWorker: false,
        isCalicoEnded: true,
        displayTitle,
        matchSlug: w.name || "",
        briefText: briefText || subFallback,
        subText: briefText || subFallback,
        rawSearchBrief,
        stateBucket: "ended",
        dotCls: "ended",
        effStatus: "gone",
        stateLabel,
        isAttn: false,
        timeMs,
        kind,
        glyphHtml: engineGlyph(kind),
        action: { kind: "worker", worker: w.name || "", paneId: "", histId },
      };
      out.push(entry);
      // Its conversation, else the Hub, machine and agent it ran as: a record elsewhere or of another agent is never it.
      const id = { hub: w.hub, machine: machineOfPane(w), kind: w.kind, session: "" };
      endedWorkerItems.push({
        entry,
        key: w.session ? transcriptKey({ ...id, session: w.session }) : "",
        scope: transcriptKey(id),
        name: w.name || "",
        title: String(displayTitle || "").trim().toLowerCase(),
        timeMs,
      });
    }

    for (const e of visibleExt) {
      if (!e || !e.id) continue;
      const displayTitle = extName(e);
      const timeMs = parseCreatedMs(e.updated || e.started);
      const startedMs = parseCreatedMs(e.started || e.created_at || e.updated);
      const subText = [e.app || KIND_LABEL[e.kind] || e.kind, many && shownMachine(e.machine) ? machineName(e.machine) : ""].filter(Boolean).join(" · ");
      const rawSearchBrief = [e.app || "", e.cwd || "", e.kind || "", subText].filter(Boolean).join(" ");
      const stateBucket = e.status === "blocked" ? "blocked" : extOnDuty(e) ? "active" : "ended";
      out.push({
        key: "x:" + e.id,
        source: "ext",
        displayTitle,
        matchSlug: e.id || "",
        briefText: subText,
        subText,
        rawSearchBrief,
        stateBucket,
        dotCls: stateBucket,
        effStatus: e.live ? (e.status || "unknown") : "gone",
        stateLabel: stateBucket === "blocked"
          ? tx("search.taskStatusBlocked", "等我处理")
          : stateBucket === "active"
            ? tx("search.taskStatusActive", "进行中")
            : tx("search.taskStatusEnded", "已结束"),
        isAttn: stateBucket === "blocked",
        timeMs,
        startedMs,
        kind: e.kind || "agent",
        glyphHtml: engineGlyph(e.kind),
        liveExt: !!e.live,
        extStatus: e.status || "unknown",
        action: { kind: "ext", extId: e.id },
        src: e,
      });
    }

    // Calico's ended runs no ended worker above already stands for (its archives).
    for (const h of hist) {
      if (!h?.id || isSystemAgentName(h.name) || matchedHistIds.has(h.id) || !isCalicoHist(h)) continue;
      const displayTitle = histName(h);
      const timeMs = parseCreatedMs(h.ended);
      const hScope = transcriptKey({ ...h, session: "" });
      const hTitleLow = String(displayTitle || "").trim().toLowerCase();
      const dupEnded = endedWorkerItems.find((ew) => {
        if (h.session && ew.key) return ew.key === transcriptKey(h);
        if (ew.scope !== hScope) return false;
        if (h.name && ew.name && h.name === ew.name && (!ew.timeMs || !timeMs || Math.abs(ew.timeMs - timeMs) <= 5 * 60e3)) return true;
        return !!(hTitleLow && ew.title === hTitleLow && ew.timeMs > 0 && timeMs > 0 && Math.abs(ew.timeMs - timeMs) <= 2 * 60e3);
      });
      if (dupEnded) {
        if (!dupEnded.entry.action.histId) dupEnded.entry.action.histId = h.id;
        continue;
      }
      const kind = h.kind || "agent";
      const subText = [KIND_LABEL[kind] || kind, many && shownMachine(h.machine) ? machineName(h.machine) : "", h.cwd ? base(tilde(h.cwd)) : ""].filter(Boolean).join(" · ");
      const topic = cleanLabel(h.topic || "");
      const briefText = topic || subText;
      const rawSearchBrief = [topic, h.label || "", h.title || "", h.name || "", h.cwd || "", kind, KIND_LABEL[kind] || "", h.model || "", subText].filter(Boolean).join(" ");
      out.push({
        key: "aw:" + h.id,
        source: "archived-worker",
        isArchivedWorker: true,
        isCalicoEnded: true,
        displayTitle,
        matchSlug: h.name || "",
        briefText,
        subText: topic ? `${topic} · ${subText}` : subText,
        rawSearchBrief,
        stateBucket: "ended",
        dotCls: "archived",
        effStatus: "gone",
        stateLabel: h.reason === "aborted" ? tx("dispatch.stopped", "已中止") : tx("search.taskStatusArchived", "已归档"),
        isAttn: false,
        timeMs,
        kind,
        glyphHtml: engineGlyph(kind),
        action: { kind: "worker", worker: h.name || "", paneId: "", histId: h.id, archiveOnly: true },
      });
    }
    // The personal ended ones as the selection lists them: each conversation once, by its newest record.
    for (const h of visibleHist) {
      if (matchedHistIds.has(h.id)) continue;
      const displayTitle = histName(h);
      const timeMs = parseCreatedMs(h.ended);
      const hBadge = renderEngineModelBadge({ kind: h.kind, model: h.model, effort: h.effort, machine: h.machine || "", omitIcon: true });
      const subText = [hBadge.text || hBadge.engineName || "", many && shownMachine(h.machine) ? machineName(h.machine) : ""].filter(Boolean).join(" · ");
      const topic = cleanLabel(h.topic || "");
      const briefText = topic || subText;
      const rawSearchBrief = [topic, h.name || "", h.cwd || "", h.kind || "", subText].filter(Boolean).join(" ");
      out.push({
        key: "h:" + h.id,
        source: "hist",
        displayTitle,
        matchSlug: h.name || "",
        briefText,
        subText: topic ? `${topic} · ${subText}` : subText,
        rawSearchBrief,
        stateBucket: "ended",
        dotCls: "ended",
        effStatus: "gone",
        stateLabel: tx("search.taskStatusEnded", "已结束"),
        isAttn: false,
        timeMs,
        kind: h.kind || "agent",
        glyphHtml: engineGlyph(h.kind),
        action: { kind: "hist", histId: h.id },
        src: h,
      });
    }

    return out;
  }
  // Main-chat @-references name one of the human's own sessions by native id:
  // `#/s/<kind>/<session>[@machine][?cwd=<dir>]` (same grammar as the hub's
  // sessionRefTokenRe). Peer-hub sessions are left out: the hub cannot read them.
  const SESSION_REF_TARGET_RE = /^\/s\/([a-z0-9][a-z0-9_-]{0,31})\/([A-Za-z0-9][\w.:-]{0,127})(?:@([a-z0-9][a-z0-9-]{0,63}))?(?:\?cwd=([~\w./-]{1,240}))?$/;
  // A clicked reference opens wherever the session is now: live pane, external row, or ended record;
  // listed nowhere, it stays `#/s/` (cwd dropped) and opens read-only by its exact kind, full id and machine.
  function sessionCiteRoute(hash) {
    const m = String(hash || "").slice(1).match(SESSION_REF_TARGET_RE);
    if (m) {
      // One agent under either of its names (agy / antigravity) is one session.
      const same = (x) => !!x && !x.hub && normTranscriptKind(x.kind) === normTranscriptKind(m[1]) && x.session === m[2] && (x.machine || "") === (m[3] || "");
      const a = (state?.agents || []).find(same);
      if (a?.pane_id) return "#/p/" + encodeURIComponent(a.pane_id);
      const e = ext.find(same);
      if (e?.id) return "#/x/" + encodeURIComponent(e.id);
      const h = hist.find(same);
      if (h?.id) return "#/h/" + encodeURIComponent(h.id);
      const target = sessionCiteTarget({ kind: m[1], session: m[2], machine: m[3] });
      if (target) return "#" + target;
    }
    toast(tx("calico.sessionCiteGone", "找不到这个会话了，可能记录已被清理或所在电脑不在线"), "attn");
    return "#/calico";
  }
  // A `#w59` / `#s456` link: the hub says where it is. A worker run opens in
  // its drawer (one a newer run replaced, only as its own archive); a session
  // goes through the `#/s/` route, which selects its sidebar row, at once when
  // a loaded message already carries the reference.
  async function openRef(id) {
    const r = (id[0] === "s" && allKnownEntries().flatMap((e) => e?.session_refs || []).find((x) => x?.id === id))
      || await api("/api/super/ref/" + encodeURIComponent(id)).catch(() => null);
    if (id[0] === "w" && r?.worker) {
      openWorkerFromAnywhere({ worker: r.worker, histId: r.hist || "", archiveOnly: !!r.hist });
    } else if (id[0] === "s" && r?.session) {
      const h = `#/s/${r.kind}/${r.session}${r.machine ? "@" + r.machine : ""}`;
      if (location.hash === h) route();
      else location.hash = h;
    } else {
      toast(tx("calico.sessionCiteGone", "找不到这个会话了，可能记录已被清理或所在电脑不在线"), "attn");
    }
  }
  // ── a log's read, shared: /api/transcript as a view asks it (grouped or plain, its cwd and machine; a project's on this
  // Hub alone) goes out once per link (routeReq's) and exact query while on its way; views asking the same then share it.
  // Each passes its own read's signal: once all have let go and none asks again in the same turn, it is cancelled. One
  // asked on another link of that Hub or sign-in, or on its way 10s, is asked anew. No signal (a prefetch): kept to its end.
  // An answer (or error) lands only while its read is still the one asked here on its link and sign-in. One overtaken
  // (its Hub linked again elsewhere, asked anew at 10s) gets the views waiting a fresh ask on that Hub's link now, kept
  // while they wait; a prefetch alone gets one only on its own link. Another sign-in, a Hub let go, a prefetch alone of
  // a link since replaced or nobody waiting: nothing lands.
  const TRANSCRIPT_REUSE_MS = 10000;
  const transcriptReads = new Map(); // routed URL → { link, login, at, users (views), kept (by a prefetch), ctl, p }
  // The link a read goes by: this Hub (null), else its Hub's entry, which only linking it elsewhere replaces (01's loadHubs).
  const transcriptLink = (to) => to.hub && remote.get(to.hub.key);
  function readTranscript(q, { hub = null, local = false, signal = null } = {}) {
    const path = "/api/transcript?" + q, to = routeReq(path, undefined, hub, local), now = performance.now(), link = transcriptLink(to);
    let e = transcriptReads.get(to.url);
    if (!e || e.link !== link || e.login !== loginSeq || now - e.at >= TRANSCRIPT_REUSE_MS) {
      const cur = e = { link, login: loginSeq, at: now, users: 0, kept: false, ctl: new AbortController(), p: null };
      cur.drop = () => { if (transcriptReads.get(to.url) === cur) transcriptReads.delete(to.url); };
      const land = (ok) => (v) => {
        const mine = transcriptReads.get(to.url) === cur, r = transcriptLink(to);
        cur.drop();
        if (mine && cur.link === r && cur.login === loginSeq) { if (ok) return v; throw v; }
        if (cur.ctl.signal.aborted || cur.login !== loginSeq || (to.hub && !r) || (!cur.users && cur.link !== r)) {
          throw Object.assign(new Error("aborted"), { name: "AbortError", aborted: true });
        }
        cur.kept = false; // views waiting hold the fresh ask, a prefetch along no longer
        return readTranscript(q, { hub: r && r.hub, local, signal: cur.users ? cur.ctl.signal : null });
      };
      cur.p = api(path, { hub, local, signal: cur.ctl.signal }).then(land(true), land(false));
      transcriptReads.set(to.url, cur);
    }
    const cur = e;
    if (!signal) cur.kept = true;
    else {
      cur.users++;
      signal.addEventListener("abort", () => {
        if (--cur.users <= 0 && !cur.kept) Promise.resolve().then(() => { if (cur.users <= 0 && !cur.kept) { cur.drop(); cur.ctl.abort(); } });
      }, { once: true });
    }
    return cur.p;
  }
  // ── project sessions: read-only preview drawer + owner menu (#/projects)
  // The drawer is non-modal so the list stays clickable. Nothing here sends, launches or marks
  // read: the transcript is asked by kind + session + machine only (a cwd is never sent).
  // seq drops a transcript answer once another session (or none) is shown, read lets its request go; busy holds sessions
  // with a POST in flight; undo is the latest change's way back ({ s, was, side }). side: opened from the
  // sidebar (07f), over any page; hash: the route it opened over, which it closes on leaving (02). parts: what
  // the drawer last showed but its log (projPvParts).
  const projPv = { s: null, rows: [], seq: 0, read: null, log: null, parts: null, from: null, side: false, hash: "", menuS: null, menuBtn: null, menuShut: null, busy: new Set(), undo: null, undoTimer: 0 };
  const projPvDlg = $("#proj-preview"), projOwnMenu = $("#proj-owner-menu"), projUndoBar = $("#proj-undo");
  const PROJ_PV_MSGS = 12, PROJ_PV_CHARS = 600;
  // The drawer's parts but its log, in document order (projPvParts): title, steps, each fact (PROJ_PV_FACTS), foot.
  const PROJ_PV_PARTS = ".proj-pv-ttl, .proj-pv-nav, .proj-pv-meta > dd, .proj-pv-foot";
  const PROJ_PV_FACTS = [["projects.pvDevice", "设备"], ["projects.pvStatus", "状态"], ["projects.pvCwd", "工作目录"], ["projects.pvProject", "所属项目"]];
  // The list's row for this session now (a load, a move or a live status may have replaced it; 07e projRowOf), else s.
  const projSessNow = (s) => projRowOf(s) || s;
  const projNameOf = (id) => (id ? (projUI.list || []).find((p) => p.id === id)?.name || id : tx("projects.pvUnsorted", "未归类"));
  const projPvIcon = (act, key, fb, d) => `<button type="button" class="icon-btn" data-pv="${act}" aria-label="${esc(tx(key, fb))}" title="${esc(tx(key, fb))}"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="${d}"/></svg></button>`;
  // Where a project row's own session opens: one just started from a project (07g), still without its native ID, where
  // its conversation (sid) shows now; else its #/s/ reference (exact kind, session and computer); "" when it has neither.
  function projSessHref(s) {
    if (!s?.session) return sidRoute(s);
    const route = `/s/${String(s.kind || "").toLowerCase()}/${s.session}${s.machine ? "@" + s.machine : ""}`;
    return SESSION_REF_TARGET_RE.test(route) ? "#" + route : "";
  }
  // A project row's click (sidebar tree, session list, activity): its session opens here, in this tab, where
  // sessionCiteRoute finds it now (live pane, outside row, ended record, else read-only by #/s/), and its own route
  // marks it read as anywhere else. Resolved first, so the hidden status list is not revealed; nothing is sent or
  // resumed. The read-only preview stays the list's eye (projOpenSession). Both take the row as listed now.
  function projEnterSession(s) {
    let h = projSessHref(projSessNow(s));
    if (h.startsWith("#/s/")) h = sessionCiteRoute(h);
    if (typeof splitFocusSession === "function" && splitFocusSession(h)) return;
    if (h && location.hash !== h) location.hash = h;
  }
  // What the drawer shows of s but its log, each part's inner HTML in PROJ_PV_PARTS' order.
  function projPvParts(s) {
    const k = projSessKey(s), i = projPv.rows.findIndex((x) => projSessKey(x) === k), n = projPv.rows.length;
    const m = projMachineOf(projMachines(), s.machine || ""), title = projTitle(s), auto = s.automatic || "";
    const how = s.manual ? tx("projects.pvManual", "手动调整，自动归属为「{name}」", { name: projNameOf(auto) })
      : auto ? tx("projects.pvAuto", "按工作目录自动归属") : tx("projects.pvAutoNone", "工作目录不属于任何项目");
    // Just started from a project (07g): no native session yet, so no transcript or owner change; it opens by pane.
    const pending = !s.session, href = projSessHref(s);
    const open = href ? `<a class="btn small" href="${esc(href)}">${esc(pending ? tx("projects.launchOpen", "打开会话") : tx("projects.pvOpen", "打开原会话"))}</a>` : "";
    const prev = projPvIcon("prev", "projects.pvPrev", "上一个会话", "M15 18l-6-6 6-6"), next = projPvIcon("next", "projects.pvNext", "下一个会话", "M9 6l6 6-6 6");
    return [
      `<small>${esc(engineDisplayName(s.kind))}</small><h2 id="proj-pv-title" title="${esc(title)}">${esc(title)}</h2>`,
      `${i > 0 ? prev : prev.replace("<button", "<button disabled")}<span>${i + 1} / ${n}</span>`
        + `${i >= 0 && i < n - 1 ? next : next.replace("<button", "<button disabled")}${projPvIcon("close", "projects.pvClose", "关闭预览", "M6 6l12 12M18 6L6 18")}`,
      `<span class="proj-dot${m.online ? " is-on" : ""}"></span>${esc([m.name, projWhere(m)].filter(Boolean).join(" · "))}`,
      esc([s.status ? projStatusLabel(s.status) : "", s.updated ? ago(s.updated) : ""].filter(Boolean).join(" · ")),
      `<span class="mono" title="${esc(s.cwd || "")}">${esc(s.cwd || "—")}</span>${s.branch ? `<small class="proj-pv-br">${PROJ_BRANCH_SVG}${esc(projBranch(s))}</small>` : ""}`,
      `<span class="proj-pv-own"><b>${esc(projNameOf(s.project || ""))}</b><small>${esc(how)}</small></span>`
        + (pending ? "" : `<button type="button" class="btn small" data-pv="owner" aria-haspopup="menu" aria-expanded="false">${esc(tx("projects.pvChange", "更改归属"))}</button>`),
      `<small>${esc(tx("projects.pvReadonly", "只读预览，不会发送消息或标记已读"))}</small>${open}`,
    ];
  }
  // Latest page as plain escaped text: user and assistant words only, each cut short.
  function projPvLogHTML(s, r) {
    const all = Array.isArray(r?.messages) ? r.messages : [];
    const said = all.filter((m) => (m?.kind === "user" || m?.kind === "assistant") && typeof m.text === "string" && m.text.trim());
    const msgs = said.slice(-PROJ_PV_MSGS);
    if (!msgs.length) return `<p class="proj-pv-note">${esc(tx("projects.pvEmpty", "这个会话还没有可显示的消息"))}</p>`;
    const cut = (t) => (t.length > PROJ_PV_CHARS ? t.slice(0, PROJ_PV_CHARS).replace(/[\ud800-\udbff]$/, "") + "…" : t);
    const who = (m) => (m.kind === "user" ? tx("projects.pvYou", "你") : engineDisplayName(s.kind));
    return (r.earlier || said.length > msgs.length ? `<p class="proj-pv-note">${esc(tx("projects.pvEarlier", "只显示最近的消息"))}</p>` : "")
      + msgs.map((m) => `<div class="proj-pv-msg is-${m.kind}"><b>${esc(who(m))}</b><p>${esc(cut(m.text.trim()))}</p></div>`).join("");
  }
  const projPvFocus = (act) => (projPvDlg.querySelector?.(`[data-pv="${act}"]:not([disabled])`) || projPvDlg.querySelector?.('[data-pv="close"]'))?.focus?.();
  // The whole drawer, for a session newly shown. focus: move focus into it (on open); otherwise only a focused drawer
  // button keeps it.
  function projPvPaint(focus = false) {
    const s = projPv.s;
    if (!projPvDlg || !s) return;
    const a = document.activeElement, keep = a && projPvDlg.contains?.(a) ? a.dataset?.pv || "close" : "";
    const p = projPv.parts = projPvParts(s), k = projSessKey(s);
    const log = !s.session ? `<p class="proj-pv-note">${esc(tx("projects.launchEmpty", "刚刚创建，还没有消息"))}</p>`
      : projPv.log?.k === k ? projPv.log.html : `<p class="proj-pv-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`;
    projPvDlg.innerHTML = `<header class="proj-pv-head"><div class="proj-pv-ttl">${p[0]}</div><div class="proj-pv-nav">${p[1]}</div></header>`
      + `<dl class="proj-pv-meta">${PROJ_PV_FACTS.map(([key, fb], i) => `<dt>${esc(tx(key, fb))}</dt><dd>${p[i + 2]}</dd>`).join("")}</dl>`
      + `<section class="proj-pv-log"><h3>${esc(tx("projects.pvLog", "最近对话"))}</h3><div id="proj-pv-log">${log}</div></section>`
      + `<footer class="proj-pv-foot">${p[6]}</footer>`;
    projPvMark();
    if (typeof projSideSync === "function") projSideSync();
    if (keep || focus) projPvFocus(keep || "close");
  }
  // The same session shown anew (its row replaced: a load, a live status or title, an owner change): only the parts
  // that changed are rewritten, the log left as it is (its node, scroll and selection), a focused control in one
  // getting the keyboard back; a drawer not in its parts is painted whole. Its list row, maybe rewritten, is marked again.
  function projPvShow() {
    const was = projPv.parts, p = projPv.parts = projPvParts(projPv.s), diff = p.map((h, i) => h !== was?.[i]);
    if (diff.includes(true)) {
      const els = projPvDlg.querySelectorAll?.(PROJ_PV_PARTS) || [], a = document.activeElement;
      if (els.length !== p.length) return projPvPaint();
      let keep = "";
      diff.forEach((d, i) => {
        if (!d) return;
        if (els[i].contains(a)) keep = a.dataset?.pv || "close";
        els[i].innerHTML = p[i];
      });
      if (keep) projPvFocus(keep);
    }
    projPvMark();
  }
  // The list row shown in the drawer (07e numbers rows by projUI.rows) gets aria-current; none once closed.
  function projPvMark() {
    const box = $("#proj-sbody"), k = projPv.s && projSessKey(projPv.s);
    const i = k ? (projUI.rows || []).findIndex((x) => projSessKey(x) === k) : -1;
    for (const el of box?.querySelectorAll?.(".proj-sopen[aria-current]") || []) el.removeAttribute?.("aria-current");
    if (i >= 0) box?.querySelector?.(`.proj-sopen[data-proj-s="${i}"]`)?.setAttribute?.("aria-current", "true");
  }
  async function projPvLoad() {
    const s = projPv.s, k = projSessKey(s), seq = ++projPv.seq, gen = projUI.gen;
    projPv.read?.abort();
    projPv.read = null;
    if (!s.session) return;
    const q = new URLSearchParams({ kind: s.kind, session: s.session });
    if (s.machine) q.set("machine", s.machine);
    const read = projPv.read = new AbortController();
    let html;
    try {
      html = projPvLogHTML(s, await readTranscript(q, { local: true, signal: read.signal }));
    } catch (err) {
      // A live project-started pane (pane_id) has its id before its first message is written: empty, not gone.
      html = (s.pane_id && err?.status === 404 ? projPvLogHTML(s, {})
        : `<p class="proj-pv-note is-err" role="alert">${esc(err?.message || tx("projects.pvLoadFailed", "对话记录加载失败"))}</p>`)
        + `<button type="button" class="btn small" data-pv="retry">${esc(tx("projects.retry", "重试"))}</button>`;
    }
    if (seq !== projPv.seq || gen !== projUI.gen || !projPv.s || projSessKey(projPv.s) !== k) return;
    projPv.log = { k, html };
    const box = projPvDlg?.querySelector?.("#proj-pv-log");
    if (box) box.innerHTML = html;
  }
  // Open (or switch) the drawer; rows is the list as filtered now, for previous / next. side: from the
  // sidebar (07f), on any page, its route and contents left as they are.
  function projOpenSession(s, rows, side) {
    if (!projPvDlg || !s) return;
    s = projSessNow(s);
    const k = projSessKey(s), now = Array.isArray(rows) ? rows.map(projSessNow) : [];
    projMenuClose();
    if (!projPvDlg.open) projPv.from = document.activeElement;
    projPv.rows = now.some((x) => projSessKey(x) === k) ? now : [s];
    projPv.s = s;
    projPv.side = side === true;
    if (projPv.side) projPv.hash = location.hash;
    if (!projPvDlg.open) projPvDlg.show();
    projPvPaint(true);
    projPvLoad();
  }
  function projPvStep(d) {
    const rows = projPv.rows, i = rows.findIndex((x) => projSessKey(x) === projSessKey(projPv.s));
    if (i >= 0 && rows[i + d]) projOpenSession(rows[i + d], rows, projPv.side);
  }
  // The rows changed (07e: a load, the session store's statuses and titles): the drawer follows its session's row as
  // listed now, nothing done while that row is the same; the same session shows only what changed (projPvShow), one
  // only now with its native ID is shown and read anew. The other rows of its steps are taken as listed now when
  // stepped to (projOpenSession).
  function projPvFollow() {
    const s = projPv.s, now = s && projSessNow(s);
    if (!now || now === s) return;
    projPv.s = now;
    if (projSessKey(now) === projSessKey(s)) return projPvShow();
    const i = projPv.rows.findIndex((x) => projSessKey(x) === projSessKey(s));
    if (i >= 0) projPv.rows[i] = now;
    projPvPaint();
    projPvLoad();
  }
  // Leaving the page, switching project or signing out clears all; the drawer's own close
  // (button, Escape) passes keepUndo === true so a just-offered undo stays.
  function projCloseSession(keepUndo) {
    const back = projPvDlg?.open && projPvDlg.contains?.(document.activeElement) ? projPv.from : null;
    keepUndo = keepUndo === true;
    projMenuClose();
    if (!keepUndo) projUndoHide();
    projPv.seq++;
    projPv.read?.abort();
    projPv.read = null;
    const shown = projPv.s;
    projPv.s = null;
    projPv.side = false;
    if (shown) { projPvMark(); if (typeof projSideSync === "function") projSideSync(); }
    projPv.rows = [];
    projPv.log = projPv.parts = projPv.from = null;
    if (projPvDlg?.open) projPvDlg.close?.();
    for (const el of [projPvDlg, projOwnMenu, keepUndo ? null : projUndoBar]) if (el) el.innerHTML = "";
    if (back?.isConnected) back.focus?.();
  }
  // Closes the drawer only when it came from the sidebar, keeping the undo just offered (07f, on its own moves).
  // 02's route passes the hash it was asked for: the drawer stays while that is the route it opened over.
  function projCloseSidePreview(hash) {
    if (projPv.side && hash !== projPv.hash) projCloseSession(true);
  }

  function projMenuClose() {
    if (projOwnMenu?.matches?.(":popover-open")) projOwnMenu.hidePopover();
    projPv.menuS = null;
  }
  // Archive, then every real project, Unsorted (manual) and back to automatic (naming where that lands); an archived one
  // only comes back.
  function projMenuHTML(s) {
    const cur = s.manual ? s.project || "" : null;
    const busy = !s.archived && (s.status === "work" || s.status === "confirm") && !paneOfSession(s);
    const beside = typeof splitCanOpen === "function" && splitCanOpen(projSessHref(s))
      ? `<button type="button" role="menuitem" data-beside><span>${esc(tx("split.beside", "在另一栏打开"))}</span></button>` : "";
    const away = beside + `<button type="button" role="menuitem" data-archive${busy ? " disabled" : ""}><span>${esc(s.archived ? tx("side.unarchive", "取消归档") : tx("side.archive", "归档会话"))}</span>`
      + (busy ? `<small>${esc(tx("side.archiveBusy", "正在别处运行，结束后才能归档"))}</small>` : "") + `</button>`;
    if (s.archived) return `<div role="menu">${away}</div>`;
    const item = (attr, label, on, hint = "") => `<button type="button" role="menuitemradio" aria-checked="${on}" ${attr}><span>${esc(label)}</span>${hint ? `<small>${esc(hint)}</small>` : ""}</button>`;
    return `<div role="menu">${away}<hr role="separator"><p>${esc(tx("projects.pvProject", "所属项目"))}</p>` + (projUI.list || []).map((p) => item(`data-own="${esc(p.id)}"`, p.name, cur === p.id)).join("")
      + (projUI.list?.length ? '<hr role="separator">' : "")
      + item('data-own=""', tx("projects.ownerUnsorted", "移出到未归类"), cur === "")
      + item("data-own-auto", tx("projects.ownerAuto", "恢复自动归属"), cur === null, projNameOf(s.automatic || "")) + "</div>";
  }
  // From a row's More button (the list's, the sidebar's) or the drawer's Change button; a second click on it closes.
  function projChooseOwner(s, button) {
    if (!projOwnMenu || !s?.session) return;
    const shut = projPv.menuShut;
    projMenuClose();
    if (button && shut?.b === button && Date.now() - shut.t < 300) return;
    projPv.menuS = projSessNow(s);
    projPv.menuBtn = button || null;
    projOwnMenu.innerHTML = projMenuHTML(projPv.menuS);
    // Touch layouts keep the row's shortcuts in More. Use the same commands
    // and labels so a pin still targets the exact session shown in the row.
    const tools = button?.closest?.(".entry")?.querySelectorAll?.(".ps-pin, .mini-eye");
    if (tools?.length) projOwnMenu.firstElementChild.prepend(...Array.from(tools, (tool) => {
      const item = document.createElement("button");
      item.type = "button";
      item.setAttribute("role", "menuitem");
      item.textContent = tool.title;
      item.disabled = tool.disabled;
      // A live update can replace the row while the menu stays open.
      const { ps: key, psA: action } = tool.dataset;
      item.onclick = () => {
        projMenuClose();
        if (action === "pin") projSidePin(key, tool);
        else projSidePeek(key);
      };
      return item;
    }));
    projOwnMenu.showPopover();
    button?.setAttribute?.("aria-expanded", "true");
    const r = button?.getBoundingClientRect?.();
    if (r) {
      const w = projOwnMenu.offsetWidth || 0, h = projOwnMenu.offsetHeight || 0, vh = window.innerHeight || 0;
      projOwnMenu.style.left = Math.max(8, Math.min(r.right - w, (window.innerWidth || 0) - w - 8)) + "px";
      const top = r.bottom + 4 + h > vh && r.top - 4 - h > 0 ? r.top - 4 - h : r.bottom + 4;
      projOwnMenu.style.top = Math.max(8, Math.min(top, vh - h - 8)) + "px";
    }
    const checked = !tools?.length && projOwnMenu.querySelector?.('[aria-checked="true"]');
    (checked || projOwnMenu.querySelector?.("button:not([disabled])"))?.focus?.();
    if (tools?.length) projOwnMenu.scrollTop = 0;
  }
  // POST one session's owner: a project ID, "" for Unsorted, null for automatic again. One write
  // per session at a time; a failure keeps the old value; answers after sign-out are dropped.
  // undo: the change being undone. One made from the sidebar (its rows, tree, or the preview it opened) offers its undo
  // on any page, else only while the projects page is open.
  async function projSetOwner(s, project, undo = null, tree = false) {
    s = projSessNow(s);
    const k = projSessKey(s), gen = projUI.gen, was = s.manual ? s.project || "" : null;
    const side = undo ? undo.side : tree || (projPv.side && projSessKey(projPv.s) === k);
    if (projPv.busy.has(k)) return false;
    if (was === project) return true;
    projPv.busy.add(k);
    let fail = null;
    try {
      await projApi("/api/super/project-sessions", { kind: s.kind, machine: s.machine || "", session: s.session, project });
    } catch (err) { fail = err; }
    projPv.busy.delete(k);
    if (gen !== projUI.gen) return false;
    if (fail) {
      if (!fail.authRevoked) toast(fail.message || tx("projects.ownerFailed", "更改归属失败，请重试"), "attn");
      return false;
    }
    const manual = project !== null, to = manual ? project : s.automatic || "";
    projSessionChanged(s, to, manual);
    const now = { ...projSessNow(s), project: to, manual };
    if (projPv.s && projSessKey(projPv.s) === k) { projPv.s = now; projPvShow(); }
    if (!side && !location.hash.startsWith("#/projects")) return true;
    projUndoShow(undo ? null : { s: now, was, side }, undo ? tx("projects.ownerUndone", "已撤销")
      : manual ? tx("projects.ownerMoved", "已移到「{name}」", { name: projNameOf(to) })
      : tx("projects.ownerRestored", "已恢复自动归属「{name}」", { name: projNameOf(to) }));
    return true;
  }
  function projUndoShow(undo, msg) {
    if (!projUndoBar) return;
    clearTimeout(projPv.undoTimer);
    projPv.undo = undo;
    projUndoBar.innerHTML = `<span>${esc(msg)}</span>` + (undo ? `<button type="button" class="btn small" data-undo>${esc(tx("projects.dirUndo", "撤销"))}</button>` : "");
    if (!projUndoBar.matches?.(":popover-open")) projUndoBar.showPopover();
    projPv.undoTimer = setTimeout(projUndoHide, undo ? 6000 : 2500);
  }
  function projUndoHide() {
    clearTimeout(projPv.undoTimer);
    projPv.undo = null;
    if (projUndoBar?.matches?.(":popover-open")) projUndoBar.hidePopover();
  }
  async function projUndo() {
    const u = projPv.undo;
    if (!u) return;
    projPv.undo = null;
    if (!await projSetOwner(u.s, u.was, u) && !projPv.undo) projPv.undo = u;
  }

  projPvDlg?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-pv]"), act = b?.dataset?.pv;
    if (act === "close") projCloseSession(true);
    else if (act === "prev" || act === "next") projPvStep(act === "prev" ? -1 : 1);
    else if (act === "owner" && projPv.s) projChooseOwner(projPv.s, b);
    else if (act === "retry" && projPv.s) projPvLoad();
    // From the sidebar, opening the session this page already shows changes no route (02 would close it): close here.
    else if (projPv.side && !(e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
      && e.target?.closest?.("a[href]")?.getAttribute?.("href") === location.hash) projCloseSidePreview();
  });
  projPvDlg?.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && !e.defaultPrevented) { e.preventDefault(); projCloseSession(true); }
  });
  // close is queued: a drawer reopened before it fires is open again and stays.
  projPvDlg?.addEventListener("close", () => { if (projPv.s && !projPvDlg.open) projCloseSession(true); });
  projOwnMenu?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-own], [data-own-auto], [data-archive], [data-beside]"), s = projPv.menuS;
    if (!b || !s) return;
    const own = b.dataset.ownAuto !== undefined ? null : b.dataset.own;
    projMenuClose();
    if (b.dataset.beside !== undefined) { openSplit(projSessHref(projSessNow(s))); return; }
    if (b.dataset.archive !== undefined) { void archiveSession(s, !s.archived, projTitle(s)); return; }
    projSetOwner(s, own, null, !!projPv.menuBtn?.closest?.("#proj-side-tree, #proj-side-head"));
  });
  projOwnMenu?.addEventListener("keydown", (e) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    const items = [...projOwnMenu.querySelectorAll("button:not([disabled])")], i = items.indexOf(document.activeElement);
    e.preventDefault();
    items[(i + (e.key === "ArrowDown" ? 1 : items.length - 1) + items.length) % items.length]?.focus();
  });
  // Light dismiss runs on pointerdown, before the opener's click: note it so that click doesn't reopen.
  projOwnMenu?.addEventListener("beforetoggle", (e) => {
    if (e.newState !== "closed") return;
    const b = projPv.menuBtn, inside = projOwnMenu.contains?.(document.activeElement);
    b?.setAttribute?.("aria-expanded", "false");
    projPv.menuShut = { b, t: Date.now() };
    if (inside && b?.isConnected) b.focus?.();
  });
  projUndoBar?.addEventListener("click", (e) => { if (e.target?.closest?.("[data-undo]")) projUndo(); });

  // ── archive: a session put out of this page's lists until it is restored or goes on (session_archive.go); nothing of
  // it is touched. s is any of this Hub's rows for it. One in a pane is closed too, asked first (20's closeLiveSession).
  const paneOfSession = (s) => (state?.agents || []).find((a) => a?.pane_id && !a.hub && a.session === s.session
    && normTranscriptKind(a.kind) === normTranscriptKind(s.kind) && (a.machine || "") === (s.machine || ""));
  const archiving = new Set();
  async function archiveSession(s, on, name) {
    const pane = on && paneOfSession(s), k = projSessKey(s);
    if (pane) return closeLiveSession({ pane, archive: true });
    if (archiving.has(k)) return false;
    archiving.add(k);
    try {
      await api("/api/super/session-archive", { local: true, body: { kind: s.kind, machine: s.machine || "", session: s.session, archived: on } });
    } catch (err) {
      if (!err?.authRevoked) toast(err?.message || tx("side.archiveFailed", "归档失败，请重试"), "attn");
      return false;
    } finally { archiving.delete(k); }
    sessionArchived(s, on, name);
    return true;
  }
  // Done: the drawer showing it closes, the lists are read anew, and archiving offers its undo.
  function sessionArchived(s, on, name) {
    if (projPv.s && projSessKey(projPv.s) === projSessKey(s)) projCloseSession(true);
    projSessionArchived(s);
    void refreshLocalList("ext");
    void refreshLocalList("hist");
    if (on) toast(tx("side.archived", "已归档「{name}」", { name }), "", { action: { label: tx("common.undo", "撤销"), run: () => archiveSession(s, false, name) } });
    else toast(tx("side.unarchived", "已取消归档「{name}」", { name }));
  }
  function taskMatchesStatus(task, filter) {
    if (filter === "archived") return !!task.isCalicoEnded;
    return !filter || task.stateBucket === filter;
  }
  function scoreAndFilterTasks(pool, rawQuery) {
    const { statusFilter, textQuery } = parseTaskStatusPrefix(rawQuery);
    const terms = splitSearchTerms(textQuery).map((t) => t.toLowerCase());
    if (!statusFilter && !terms.length) return [];
    const matched = [];
    for (const t of pool) {
      if (!taskMatchesStatus(t, statusFilter)) continue;
      const titleL = String(t.displayTitle || "").toLowerCase();
      const slugL = String(t.matchSlug || "").toLowerCase();
      const briefL = String(t.rawSearchBrief || "").toLowerCase();
      let score = 0;
      let ok = true;
      for (const term of terms) {
        const inTitle = titleL.includes(term);
        const inSlug = !inTitle && slugL.includes(term);
        const inBrief = briefL.includes(term);
        if (!inTitle && !inSlug && !inBrief) {
          ok = false;
          break;
        }
        if (inTitle) score += titleL.startsWith(term) ? 130 : 120;
        else if (inSlug) score += 90;
        else if (inBrief) score += 30;
      }
      if (!ok) continue;
      if (t.stateBucket === "blocked") score += 50;
      else if (t.stateBucket === "active") score += 25;
      matched.push({
        ...t,
        score,
        highlightQuery: textQuery,
        briefSnippet: snippetAroundTerms(t.briefText, textQuery, 78),
      });
    }
    matched.sort((a, b) => (b.score - a.score) || ((b.timeMs || 0) - (a.timeMs || 0)));
    return matched;
  }
  function searchTasksLocal(q, workerHits = []) {
    const pool = collectSearchableTasks();
    const local = scoreAndFilterTasks(pool, q);
    if (!workerHits?.length) return local;
    const { statusFilter, textQuery } = parseTaskStatusPrefix(q);
    const byWorker = new Map(), byArchive = new Map();
    for (const task of pool) {
      const action = task.action;
      if (action.kind !== "worker") continue;
      if (!action.archiveOnly) byWorker.set(action.worker, task);
      if (action.histId) byArchive.set(action.histId, task);
    }
    const matches = new Map(local.map((task) => [task.key, task]));
    for (const hit of workerHits) {
      if (hit?.kind !== "worker") continue;
      const route = hit.route || {};
      const worker = route.worker || hit.id;
      if (!worker || isSystemAgentName(worker)) continue;
      // Its conversation is one agent's (agent_kind; kind is the hit's) on this Hub's machine.
      const archive = route.session ? getHistIndex().bySession.get(transcriptKey({ hub: hit.hub, machine: route.machine, kind: route.agent_kind, session: route.session })) : null;
      const known = byWorker.get(worker) || byArchive.get(archive?.id);
      const status = route.status;
      const ended = route.ended ?? ["gone", "stopped", "failed"].includes(status);
      const stateBucket = ended || status === "done" ? "ended" : status === "blocked" ? "blocked" : "active";
      const isAborted = status !== "failed" && status !== "error" && (!!route.aborted || isWorkerAborted(null, archive));
      const stateLabel = status === "failed" ? tx("st.execFailed", "执行失败")
        : status === "error" ? tx("st.error", "出错")
        : isAborted ? tx("dispatch.stopped", "已中止")
        : ended ? tx("search.taskStatusArchived", "已归档")
        : status === "done" ? tx("st.done", "已完成")
        : status === "blocked" ? blockedWorkerLabel(getAgentByName().get(worker), tx("search.taskStatusBlocked", "等我处理"))
        : tx("search.taskStatusActive", "进行中");
      const task = known || {
        key: "indexed-worker:" + worker,
        displayTitle: hit.title || worker,
        matchSlug: worker,
        stateBucket,
        stateLabel,
        dotCls: ended ? "archived" : status === "error" ? "blocked" : stateBucket,
        isArchivedWorker: ended,
        isCalicoEnded: ended,
        isAttn: stateBucket === "blocked" || status === "error",
        timeMs: toValidTs(route.ended_at) || toValidTs(hit.at),
        startedMs: toValidTs(route.created_at),
        action: { kind: "worker", worker },
      };
      if (!taskMatchesStatus(task, statusFilter)) continue;
      matches.set(task.key, {
        ...task,
        highlightQuery: textQuery,
        briefSnippet: hit.snippet || matches.get(task.key)?.briefSnippet || "",
      });
    }
    return [...matches.values()];
  }
  function collectArchivedWorkerTasks() {
    return collectSearchableTasks()
      .filter((t) => t.isCalicoEnded)
      .sort((a, b) => (b.timeMs || 0) - (a.timeMs || 0))
      .map((t) => ({
        ...t,
        highlightQuery: "",
        briefSnippet: snippetAroundTerms(t.briefText, "", 78),
      }));
  }
  let recentFindOpen = false;
  let recentFindQuery = "";
  let recentGroupOpen = store.get("recentGroupOpen", true) !== false;
  function syncRecentGroupOpen() {
    const toggleBtn = $("#recent-toggle");
    const listEl = $("#recent-list");
    if (toggleBtn) {
      const wantExp = String(recentGroupOpen);
      if (toggleBtn.getAttribute("aria-expanded") !== wantExp) toggleBtn.setAttribute("aria-expanded", wantExp);
    }
    if (listEl) {
      const wantHid = !(recentGroupOpen || (recentFindOpen && recentFindQuery.trim()));
      if (listEl.hidden !== wantHid) listEl.hidden = wantHid;
    }
  }
  function setRecentGroupOpen(next, opts = {}) {
    const open = !!next;
    const changed = open !== recentGroupOpen;
    const snap = opts.animate && changed ? gmSnap([$("#shell-group")]) : null;
    recentGroupOpen = open;
    if (opts.persist) store.set("recentGroupOpen", recentGroupOpen);
    syncRecentGroupOpen();
    if (opts.animate && changed) {
      if (recentGroupOpen || recentFindOpen) gmIn($("#recent-list"), "is-gm-item-in", 1);
      gmFlip(snap, $(".side-scroll"));
    }
  }
  function syncRecentFindUI() {
    syncRecentGroupOpen();
    const titleEl = $("#live-title");
    const findBtn = $("#recent-find-btn");
    const addBtn = $("#recent-add-btn");
    const inlineEl = $("#recent-inline");
    if (!inlineEl) return;
    if (titleEl && titleEl.hidden !== recentFindOpen) titleEl.hidden = recentFindOpen;
    if (findBtn) {
      if (findBtn.hidden !== recentFindOpen) findBtn.hidden = recentFindOpen;
      const wantExp = String(recentFindOpen);
      if (findBtn.getAttribute("aria-expanded") !== wantExp) findBtn.setAttribute("aria-expanded", wantExp);
    }
    if (addBtn && addBtn.hidden !== recentFindOpen) addBtn.hidden = recentFindOpen;
    const wantInlineHid = !recentFindOpen;
    if (inlineEl.hidden !== wantInlineHid) inlineEl.hidden = wantInlineHid;
    const summary = inlineEl.parentElement;
    if (summary && summary.tabIndex !== (recentFindOpen ? -1 : 0)) summary.tabIndex = recentFindOpen ? -1 : 0;
  }
  function openRecentFind() {
    $("#live-group > summary")?.setAttribute?.("data-find-toggled", "1");
    recentFindOpen = true;
    syncRecentFindUI();
    const inp = $("#recent-find-input");
    if (inp) {
      inp.value = recentFindQuery;
      inp.focus({ preventScroll: true });
      if (recentFindQuery) inp.select?.();
    }
    renderSessions();
  }
  function closeRecentFind(opts = {}) {
    $("#live-group > summary")?.setAttribute?.("data-find-toggled", "1");
    recentFindOpen = false;
    recentFindQuery = "";
    const inp = $("#recent-find-input");
    if (inp) {
      inp.value = "";
      if (document.activeElement === inp) inp.blur();
    }
    const cntEl = $("#recent-inline-cnt");
    if (cntEl) {
      cntEl.hidden = true;
      cntEl.textContent = "";
    }
    syncRecentFindUI();
    renderSessions();
    if (opts.refocusBtn) $("#recent-find-btn")?.focus({ preventScroll: true });
  }
  {
    const toggleBtn = $("#recent-toggle");
    const findBtn = $("#recent-find-btn");
    const findInput = $("#recent-find-input");
    const findClear = $("#recent-find-clear");
    toggleBtn?.addEventListener("click", (e) => {
      e.preventDefault();
      setRecentGroupOpen(!recentGroupOpen, { persist: true, animate: true });
    });
    syncRecentGroupOpen();
    findBtn?.addEventListener("click", (e) => {
      e.preventDefault();
      openRecentFind();
    });
    findClear?.addEventListener("click", (e) => {
      e.preventDefault();
      closeRecentFind({ refocusBtn: false });
    });
    // The search sits in 上班喵's <summary>: while it is open nothing there folds the group — not a
    // click in the field or the row around it, nor Space/Enter, which a summary turns into a click.
    // Empty, it gives the header back once focus leaves it, and the press on the header that took
    // the focus away doesn't fold the group on release either. With a query it stays for its matches.
    const liveSummary = $("#live-group > summary"), inlineEl = $("#recent-inline");
    let pressedWhileOpen = false;
    liveSummary?.addEventListener("pointerdown", () => { pressedWhileOpen = recentFindOpen; });
    liveSummary?.addEventListener("click", (e) => {
      const guard = recentFindOpen || pressedWhileOpen;
      pressedWhileOpen = false;
      if (!guard || e.target.closest("button")) return;
      e.preventDefault();
      if (recentFindOpen) findInput?.focus({ preventScroll: true });
    });
    // Its icon, count and × keep the field focused.
    inlineEl?.addEventListener("mousedown", (e) => { if (e.target !== findInput) e.preventDefault(); });
    inlineEl?.addEventListener("focusout", (e) => {
      if (recentFindOpen && !findInput?.value.trim() && !inlineEl.contains(e.relatedTarget)) closeRecentFind();
    });
    if (findInput) {
      const recentFindIme = trackIME(findInput);
      findInput.addEventListener("input", () => {
        if (recentFindIme.composing) return;
        recentFindQuery = findInput.value;
        renderSessions();
      });
      findInput.addEventListener("compositionend", () => {
        recentFindQuery = findInput.value;
        renderSessions();
      });
      findInput.addEventListener("keydown", (e) => {
        if (isIMEComposing(e, recentFindIme)) return;
        if (isPostCompositionSafariEnter(e, recentFindIme)) { e.preventDefault(); return; }
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          closeRecentFind({ refocusBtn: true });
          return;
        }
        if (e.key === "Enter") {
          e.preventDefault();
          if (!recentFindQuery.trim()) return;
          const first = $("#recent-list a.item");
          if (first) first.click();
        }
      });
    }
  }
  const LIVE_N = 8;
  let liveAll = store.get("liveAll", false), liveRevealTarget = null;
  const liveGroup = $("#live-group"), workerGroup = $("#worker-group");
  liveGroup.open = store.get("liveGroupOpen", true);
  liveGroup.addEventListener("toggle", () => store.set("liveGroupOpen", liveGroup.open));
  let extAll = store.get("extAll", false);
  const EXT_STATE_ZH = { working: "在干活", waiting: "在等后台任务", idle: "开着，在等你", blocked: "等电脑那边确认" };
  const EXT_STATE = new Proxy(EXT_STATE_ZH, { get(t, p) { return typeof p === "string" && Object.prototype.hasOwnProperty.call(t, p) ? tx("ext.st." + p, t[p]) : t[p]; } });
  const LIVE_BUSY_STATUS = new Set(["working", "waiting", "starting", "retrying"]);
  function busyCountText(list) {
    const total = list.length;
    const busy = list.filter((s) => LIVE_BUSY_STATUS.has(s.pane_id ? effectiveAgentStatus(s) : s.status)).length;
    return !total ? ""
      : busy === total ? tx("side.liveAllRunning", "{n} 个在跑", { n: total })
      : busy > 0 ? tx("side.liveBusyRatio", "{busy}/{total} 在跑", { busy, total })
      : `${total}`;
  }
  const LIVE_KEY_COLLATOR = typeof Intl !== "undefined" && Intl.Collator
    ? new Intl.Collator("en", { numeric: true })
    : null;
  function parseCreatedMs(v) {
    if (typeof v === "number") return Number.isFinite(v) ? v : 0;
    if (!v) return 0;
    const ms = Date.parse(v);
    return Number.isFinite(ms) ? ms : 0;
  }
  function liveCreatedMs(s) {
    if (!s) return 0;
    if (s.pane_id) {
      const direct = parseCreatedMs(s.created_at);
      if (direct) return direct;
      const w = findWorkerForAgent(s);
      return parseCreatedMs(w && !w.ended ? w.created_at : 0) || parseCreatedMs(s.started);
    }
    return parseCreatedMs(s.created_at) || parseCreatedMs(s.started);
  }
  // compareLiveSession's tiebreak: where a row shows (its pane, else its outside row), never its conversation.
  function liveStableKey(s) {
    if (!s) return "";
    return s.pane_id ? "p:" + s.pane_id : "x:" + (s.id || s.name || "");
  }
  // A status row's stable key: its conversation on its Hub (01's sidOf), the same whichever pane, outside row or ended
  // record shows it, so a pane that moves on (/new) is another row and one resumed in another pane the same row.
  // Without one, where it shows: a pane in this run (its start: a reused pane id or handle is another run), an
  // outside row, a record. Hub-tagged ids never meet another Hub's.
  function sideKey(o, kind = o?.pane_id ? "pane" : "ext") {
    if (!o) return "";
    const k = sidOf(o);
    return k ? "s:" + k : kind === "pane" ? `p:${o.pane_id}@${o.created_at || ""}` : (kind === "hist" ? "h:" : "x:") + o.id;
  }
  // The session you last sent a message to comes first, else the newest; its own output never moves a row.
  // A send time wins over a created time, which after a Hub restart may only be when it was first seen again.
  const liveOrderMs = (s) => parseCreatedMs(s?.sent_at) || liveCreatedMs(s);
  // When a 下班喵 row last worked, as that list orders them: an own pane off duty, a session outside herdr.
  const offPaneMs = (a) => toValidTs(findWorkerForAgent(a)?.ended_at) || toValidTs(a.updated) || liveCreatedMs(a) || 0;
  const offExtMs = (e) => toValidTs(e.updated || e.started) || 0;
  function compareLiveSession(a, b) {
    const ta = liveOrderMs(a), tb = liveOrderMs(b);
    if (tb !== ta) return tb - ta;
    const ka = liveStableKey(a), kb = liveStableKey(b);
    if (ka === kb) return 0;
    if (LIVE_KEY_COLLATOR) {
      const c = LIVE_KEY_COLLATOR.compare(ka, kb);
      if (c !== 0) return c;
    }
    return ka < kb ? -1 : 1;
  }
  function renderExt() { renderSessions(); if (todayOpen) _todayApi?.drawToday(); }
  // ── the status sidebar: which sessions list (buildCalicoSessionFilter), in which group and order (sideGroups), which
  // rows show (capRows, revealLive); renderSideLists only draws them, each row under its sideKey.
  // A managed worker by its Hub's grouping: "hidden" (read or idle) drops out, "recent" (seen, or an error superseded)
  // goes to 下班喵, else 喵小弟; the pane open here or in the drawer stays in 喵小弟 until it is closed.
  function sideWorkerGroup(a) {
    const g = a.hub ? "" : a.worker_group;
    if (g !== "hidden" && g !== "recent") return "";
    if (view === "pane" && current && a.pane_id === current) return "";
    return drawerShell().matchesWorker({ worker: a.name, paneId: a.pane_id }) ? "" : g;
  }
  // A question waits first, then an unread error.
  const sidePin = (a) => { const st = effectiveAgentStatus(a); return st === "blocked" ? 0 : st === "error" ? 1 : 2; };
  // The groups, each in its order: workers (喵小弟, the waiting first), blocked and errs (pinned atop 上班喵; a personal
  // session's seen error unpinned), live (上班喵: panes and outside sessions on duty, by compareLiveSession), recent
  // (下班喵: off duty or ended, by when each last worked, as { kind, o, key, t }). This Hub's personal sessions go to
  // 下班喵 once it puts them off duty, open or not; linked Hubs' agents keep full rows.
  function sideGroups({ visibleAgents, visibleExt, visibleHist }) {
    const workers = [], blocked = [], errs = [], live = [], recent = [];
    const off = (kind, o, t) => recent.push({ kind, o, t, key: sideKey(o, kind) });
    for (const a of visibleAgents) {
      const st = effectiveAgentStatus(a), group = sideWorkerGroup(a);
      // "hidden" was judged on the pane's display; a newer effective status (e.g. /api/super error) keeps the row.
      if (group === "hidden" && st === hubDisplayStatus(a)) continue;
      if (group === "recent" || isOffDuty(a)) off("pane", a, offPaneMs(a));
      else if (a.worker_group && !a.hub) workers.push(a);
      else if (st === "blocked") blocked.push(a);
      else if (st === "error" && !(a.duty && !a.hub && a.seen)) errs.push(a);
      else live.push(a);
    }
    for (const e of visibleExt) {
      if (extOnDuty(e)) live.push(e);
      else off("ext", e, offExtMs(e));
    }
    for (const h of visibleHist) off("hist", h, toValidTs(h.ended) || 0);
    workers.sort((a, b) => sidePin(a) - sidePin(b) || compareLiveSession(a, b));
    for (const list of [blocked, errs, live]) list.sort(compareLiveSession);
    recent.sort((x, y) => y.t - x.t);
    return { workers, blocked, errs, live, recent };
  }
  // Whether status row o (a pane, ext or hist one) is the session this tab shows.
  const sideHere = (kind, o) => (kind === "pane" ? view === "pane" && !!current && o.pane_id === current
    : view === "ext" && !!extCur && extCur === (kind === "hist" ? "h:" : "") + o.id);
  const liveHere = (s) => sideHere(s.pane_id ? "pane" : "ext", s);
  // A capped list's rows: the first n unless all show, and the one this tab shows wherever it sits.
  function capRows(rows, n, all, here) {
    if (all || rows.length <= n) return rows;
    for (let i = n; i < rows.length; i++) if (here(rows[i])) return [...rows.slice(0, n), rows[i]];
    return rows.slice(0, n);
  }
  // The route's session (02's liveRevealTarget) once listed: its worker opens 喵小弟, else its row 上班喵 (openLive, set
  // once the layout is read), all of it when the row sits past the first LIVE_N. One not listed yet waits.
  function revealLive(g) {
    const id = liveRevealTarget, out = { worker: "", openLive: false };
    if (!id) return out;
    if (g.workers.some((a) => a.pane_id === id)) {
      workerGroup.open = true;
      liveRevealTarget = null;
      out.worker = id;
      return out;
    }
    const i = g.live.findIndex((s) => (s.pane_id || s.id) === id);
    if (i < 0) return out;
    liveRevealTarget = null;
    if (!liveGroup.open) {
      out.openLive = true;
      store.set("liveGroupOpen", true);
    }
    if (i >= LIVE_N && !liveAll) {
      liveAll = true;
      store.set("liveAll", true);
    }
    return out;
  }
  // The session store's one selection, drawn by the status sidebar (its pane open here read, markPaneSeen), then
  // projected onto the project rows (projLive).
  function renderSessions(workerThreadMap = null, allEntries = null) {
    const f = buildCalicoSessionFilter();
    renderSideLists(f, workerThreadMap, allEntries);
    if (typeof projSideSyncSource === "function") projSideSyncSource(f);
    projLive(f);
  }
  function renderSideLists(f, workerThreadMap, allEntries) {
    const entries = allEntries || chatEntries();
    const wtMap = workerThreadMap || computeWorkerThreadMap(null, entries);
    const many = (state.machines || []).length > 1;
    const extSpec = (e, rowOpts = null) => {
      const name = extName(e);
      const engName = engineDisplayName(e.kind);
      const grouped = !!(rowOpts && rowOpts.grouped);
      // This Hub's countdown to 下班喵 on a settled one takes its dot's place, as on its own sessions (itemSpec).
      const duty = grouped ? null : dutyOf(e);
      // 下班喵: when it last worked, to the minute. 上班喵: a resting one's last send only, none while its countdown
      // shows, never how long it has run.
      const endTs = grouped ? toValidTs(e.updated || e.started) : 0;
      const sentTs = grouped || duty || extGoing(e) ? 0 : toValidTs(e.sent_at);
      const metaTip = endTs ? fullTime(endTs) : sentTs ? tx("side.sentAgoTip", "上次发送 · {time}", { time: fullTime(sentTs) }) : "";
      const metaHtml = metaTip ? `<time class="item-time"${endTs ? "" : " data-sent"} datetime="${esc(new Date(endTs || sentTs).toISOString())}" title="${esc(metaTip)}">${esc(endTs ? formatHHMM24(endTs) : ago(sentTs))}</time>` : "";
      // Its second line names the app it runs in, else its engine; the machine and path are in the hover.
      const src = e.app || engName;
      const tip = [name, engName, src !== engName ? src : "", many && shownMachine(e.machine) ? machineName(e.machine) : "", tilde(e.cwd), metaTip].filter(Boolean).join(" · ");
      const dot = e.live ? `<span class="dot ${esc(e.status || "unknown")}" title="${esc(EXT_STATE[e.status] || tx("ext.st.running", "正在运行"))}"></span>` : "";
      const card = `<a class="item ${e.live ? "" : "ended"}${metaHtml ? " has-time" : ""}" href="#/x/${encodeURIComponent(e.id)}" title="${esc(tip)}">
        <span class="glyph"${engName ? ` title="${esc(engName)}"` : ""}>${engineGlyph(e.kind)}</span>
        <span class="body"><div class="name"><span class="nm">${esc(name)}</span>${remindBellHTML(e)}${metaHtml}</div><div class="sub">${esc(src)}</div></span>${dot}</a>`;
      // Whether this tab holds it follows the route (syncSideClock), off the signature.
      const html = duty ? `<li class="duty-row">${card}${dutyButtonHTML(duty, name)}</li>` : `<li>${card}</li>`;
      return { key: sideKey(e, "ext"), sig: sentSig(duty ? `<li class="duty-row">${card}\x1f${e.away}\x1f${e.off_at}` : html), html };
    };
    const histRow = (h) => {
      const name = histName(h);
      const hBadge = renderEngineModelBadge({ kind: h.kind, model: h.model, effort: h.effort, machine: h.machine || "", omitIcon: true, className: "eng-meta-sm" });
      const ts = toValidTs(h.ended);
      const hm = ts ? formatHHMM24(ts) : "";
      const full = ts ? fullTime(ts) : "";
      const timeHtml = hm ? `<time class="item-time" datetime="${esc(new Date(ts).toISOString())}" title="${esc(full)}">${esc(hm)}</time>` : "";
      const tailParts = [many ? machineName(shownMachine(h.machine)) : ""].filter(Boolean);
      const subParts = [hBadge.text, ...tailParts].filter(Boolean);
      const subText = subParts.join(" · ") || hBadge.engineName || "";
      const subHtml = hBadge.html
        ? `${hBadge.html}${tailParts.length ? `<span class="eng-sep" aria-hidden="true"> · </span>${esc(tailParts.join(" · "))}` : ""}`
        : esc(subText);
      const tip = [name, hBadge.tip, ...tailParts, full].filter(Boolean).join(" · ");
      return `<li><a class="item ended${hm ? " has-time" : ""}" href="#/h/${encodeURIComponent(h.id)}" title="${esc(tip)}">
        <span class="glyph"${hBadge.engineName ? ` title="${esc(hBadge.engineName)}"` : ""}>${engineGlyph(h.kind)}</span>
        <span class="body"><div class="name"><span class="nm">${esc(name)}</span>${remindBellHTML(h)}${timeHtml}</div><div class="sub"${hBadge.tip ? ` title="${esc(hBadge.tip)}"` : ""}>${subHtml}</div></span></a></li>`;
    };

    // A pane's row (02's itemSpec) under its stable key.
    const paneSpec = (a, opts = null) => ({ ...itemSpec(a, wtMap, entries, opts), key: sideKey(a, "pane") });

    const g = sideGroups(f), reveal = revealLive(g);
    const liveCountText = busyCountText([...g.blocked, ...g.errs, ...g.live]);
    const statusTip = (s, st) => {
      const lastErr = st === "error" ? effectiveAgentLastError(s) : "";
      return `${st === "blocked" ? blockedWorkerLabel(s) : stopKindLabel(stopKind(st, s)) || STATUS_LABEL[st] || st}${lastErr ? `：${lastErr}` : ""}`;
    };
    const workerItems = g.workers.map((a) => {
      const st = effectiveAgentStatus(a) || "idle";
      const label = agentLabelOf(a) || (a.topic !== a.name && cleanLabel(a.topic)) || extractGoalFromTask(findWorkerForAgent(a)?.task).goal || a.name;
      const dot = workerLinkStatus(null, a), status = statusTip(a, st), stop = stopKind(st, a);
      const tip = `${label}${label !== a.name ? ` (${a.name})` : ""} · ${status}`;
      const html = `<li><a class="worker-link ps-kid" href="#/p/${encodeURIComponent(a.pane_id)}" data-open-worker="${esc(a.name)}" data-worker-status="${esc(dot)}" title="${esc(tip)}">`
        + `<span class="ps-glyph" title="${esc(engineDisplayName(a.kind))}">${engineGlyph(a.kind)}</span><span class="ps-name">${esc(label)}</span>`
        + `<span class="ps-st"><span class="dot ${esc(dot)}${stop ? ` is-${esc(stop)}` : ""}" role="img" aria-label="${esc(status)}"></span></span></a></li>`;
      return { key: "w:" + sideKey(a, "pane"), sig: html, html };
    });

    const liveShown = capRows(g.live, LIVE_N, liveAll, liveHere);
    // Blocked & unread terminal-error rows stay pinned in full above the 8-row cap.
    const liveItems = [...g.blocked.map((a) => paneSpec(a)), ...g.errs.map((a) => paneSpec(a)),
      ...liveShown.map((s) => (s.pane_id ? paneSpec(s) : extSpec(s)))];
    const liveRest = Math.max(0, g.live.length - liveShown.length);
    if (g.live.length > LIVE_N) {
      const moreHtml = `<li><button type="button" class="more-row" data-act="live-more" aria-expanded="${liveAll}">${esc(liveAll ? tx("common.collapse", "收起") : tx("side.liveMore", "展开其余 {n} 个", { n: liveRest }))}</button></li>`;
      liveItems.push({ key: "__live_more__", sig: moreHtml, html: moreHtml });
    }
    if (!liveItems.length) {
      const emptyHtml = `<li class="empty-hint">${esc(tx("side.liveEmpty", "暂无进行中的个人任务"))}</li>`;
      liveItems.push({ key: "__live_empty__", sig: emptyHtml, html: emptyHtml });
    }

    // 下班喵 (sideGroups' recent, newest first) or a search's matches in its place: HTML only for the rows shown.
    const activeRecentQuery = recentFindOpen ? recentFindQuery.trim() : "";
    const recentShown = activeRecentQuery ? [] : capRows(g.recent, RECENT_PLAN_A_N, extAll, (x) => sideHere(x.kind, x.o));
    let recentSpecs;
    let recentMatchCount = 0;
    const pushDayHeaderSpec = (specs, seenKeys, prefix, tsMs) => {
      const dayKey = localCalendarDayKey(tsMs) || "unknown";
      const dayLabel = formatSubtleDayLabel(tsMs) || tx("mem.bucketEarlier", "更早");
      const n = (seenKeys.get(dayKey) || 0) + 1;
      seenKeys.set(dayKey, n);
      const key = n === 1 ? `${prefix}${dayKey}` : `${prefix}${dayKey}:${n}`;
      const html = `<li class="side-day-head" role="presentation" data-day="${esc(dayKey)}">${esc(dayLabel)}</li>`;
      specs.push({ key, sig: html, html });
    };
    if (activeRecentQuery) {
      const pool = collectSearchableTasks(wtMap, entries);
      const matches = scoreAndFilterTasks(pool, activeRecentQuery);
      const parsedFind = parseTaskStatusPrefix(activeRecentQuery);
      // Words search the tasks ended long ago too; a status alone offers them at the end of its list.
      if (parsedFind.textQuery && !olderWorkers.failed) loadOlderWorkers();
      const olderBusy = !!olderWorkers.load;
      const older = olderBusy || (hasOlderWorkers() && (olderWorkers.failed || parsedFind.statusFilter === "ended"));
      recentMatchCount = matches.length;
      if (!matches.length && !olderBusy) {
        const emptyHtml = `<li class="empty-hint">${esc(tx("side.recentFindEmpty", "没有匹配的任务"))}<button type="button" class="recent-empty-clear" data-act="recent-find-clear">${esc(tx("side.recentFindClear", "清空"))}</button></li>`;
        recentSpecs = [{ key: "__recent_find_empty__", sig: emptyHtml, html: emptyHtml }];
      } else {
        const groupFindByDay = !parsedFind.textQuery && (parsedFind.statusFilter === "ended" || parsedFind.statusFilter === "archived");
        recentSpecs = [];
        const seenFindDays = new Map();
        let lastFindDay = "";
        for (const t of matches) {
          const isEnded = t.stateBucket === "ended" && !t.liveExt;
          const isLiveRow = t.stateBucket === "active" || t.stateBucket === "blocked";
          if (groupFindByDay) {
            const dk = localCalendarDayKey(t.timeMs) || "unknown";
            if (dk !== lastFindDay) {
              lastFindDay = dk;
              pushDayHeaderSpec(recentSpecs, seenFindDays, "__rfday:", t.timeMs);
            }
          }
          let metaHtml = "", metaCls = "", metaTip = "";
          // A running match shows its state, never its age (as 上班喵).
          if (!isLiveRow) {
            const ts = toValidTs(t.timeMs);
            const tStr = ts ? (groupFindByDay ? formatHHMM24(ts) : formatCalendarTimeCompact(ts)) : "";
            if (tStr) {
              metaTip = fullTime(ts);
              metaHtml = `<time class="item-time" datetime="${esc(new Date(ts).toISOString())}" title="${esc(metaTip)}">${esc(tStr)}</time>`;
              metaCls = " has-time";
            }
          }
          const stopCls = t.stop ? ` is-${t.stop}` : "";
          const itemCls = `item${isEnded ? " ended" : ""}${t.stateBucket === "blocked" ? ` is-blocked${stopCls}` : ""}${metaCls}`;
          let href = "#/calico";
          let attrs = "";
          if (t.action.kind === "worker") {
            href = t.action.paneId
              ? `#/p/${encodeURIComponent(t.action.paneId)}`
              : (!t.action.archiveOnly && t.action.histId ? `#/h/${encodeURIComponent(t.action.histId)}` : "#/calico");
            attrs = `${t.action.worker ? ` data-side-worker="${esc(t.action.worker)}"` : ""}${t.action.paneId ? ` data-pane-id="${esc(t.action.paneId)}"` : ""}${t.action.histId ? ` data-hist-id="${esc(t.action.histId)}"` : ""}${t.action.archiveOnly ? ' data-archive-only="1"' : ""}`;
          } else if (t.action.kind === "pane") {
            href = `#/p/${encodeURIComponent(t.action.paneId)}`;
          } else if (t.action.kind === "ext") {
            href = `#/x/${encodeURIComponent(t.action.extId)}`;
          } else if (t.action.kind === "hist") {
            href = `#/h/${encodeURIComponent(t.action.histId)}`;
          }
          const dotHtml = t.stateBucket === "blocked"
            ? `<span class="dot blocked${stopCls}" title="${esc(t.stateLabel)}" aria-hidden="true"></span>`
            : t.stateBucket === "active"
              ? `<span class="dot ${esc(t.effStatus === "retrying" ? "working" : (t.effStatus || "working"))}" title="${esc(t.stateLabel)}" aria-hidden="true"></span>`
              : (t.liveExt ? `<span class="dot ${esc(t.extStatus || "idle")}" title="${esc(EXT_STATE[t.extStatus] || tx("ext.st.running", "正在运行"))}" aria-hidden="true"></span>` : "");
          const subRaw = t.briefSnippet || t.subText || "";
          const rowTip = metaTip ? `${t.displayTitle} · ${metaTip}` : t.displayTitle;
          const html = `<li><a class="${itemCls}" href="${href}"${attrs} title="${esc(rowTip)}">
        <span class="glyph">${t.glyphHtml}</span>
        <span class="body"><div class="name"><span class="nm">${highlightTermsHTML(t.displayTitle, t.highlightQuery)}</span>${metaHtml}</div><div class="sub">${highlightTermsHTML(subRaw, t.highlightQuery)}</div></span>${dotHtml}</a></li>`;
          recentSpecs.push({ key: "rf:" + t.key, sig: html, html });
        }
      }
      if (older) {
        const label = olderBusy ? tx("side.olderLoading", "正在找更早结束的任务…")
          : olderWorkers.failed ? tx("side.olderFailed", "更早结束的任务没读到，点这里重试")
          : tx("side.olderLoad", "加载更早结束的任务");
        const html = `<li><button type="button" class="more-row" data-act="older-tasks"${olderBusy ? ' disabled aria-busy="true"' : ""}>${esc(label)}</button></li>`;
        recentSpecs.push({ key: "__older_tasks__", sig: html, html });
      }
    } else {
      // Retired error workers stay quietly reviewable here (neutral row + small red dot + full error in tooltip/drawer).
      recentSpecs = [];
      const seenRecentDays = new Map();
      let lastRecentDay = "";
      for (const x of recentShown) {
        const dk = localCalendarDayKey(x.t) || "unknown";
        if (dk !== lastRecentDay) {
          lastRecentDay = dk;
          pushDayHeaderSpec(recentSpecs, seenRecentDays, "__rday:", x.t);
        }
        const spec = x.kind === "pane" ? paneSpec(x.o, { inRecent: true }) : x.kind === "ext" ? extSpec(x.o, { grouped: true }) : null;
        const html = spec ? spec.html : histRow(x.o);
        recentSpecs.push({ ...spec, key: "rc:" + x.key, sig: spec ? spec.sig : html, html });
      }
      const recentRest = Math.max(0, g.recent.length - RECENT_PLAN_A_N);
      if (g.recent.length > RECENT_PLAN_A_N) {
        const moreLabel = extAll
          ? tx("side.recentCollapseExtra", "收起多余历史")
          : tx("side.recentExpandMore", "展开更多（{n}）", { n: recentRest });
        const moreHtml = `<li><button type="button" class="more-row" data-act="recent-expand" aria-expanded="${extAll}" title="${esc(moreLabel)}">${esc(moreLabel)}</button></li>`;
        recentSpecs.push({ key: "__recent_more__", sig: moreHtml, html: moreHtml });
      }
    }

    // Each list compared row by row (key and signature, 01's keyedListChanged) before any DOM write; the group layout
    // is read only when a change can move the groups below (FLIP), never on an unchanged tick.
    const liveBox = $("#live-list");
    const recentBox = $("#recent-list");
    const recGrp = $("#recent-group");
    const wasHid = !!recGrp?.hidden;
    const sideScrollHydrating = !!$(".side-scroll")?.classList?.contains("is-side-hydrating");
    const liveWillFlip = !sideScrollHydrating && !!liveBox?._kR && !liveBox.hidden && keyedListChanged(liveBox, liveItems);
    const recentStructWillFlip = !sideScrollHydrating && !!recentBox?._kR && (recentGroupOpen || recentFindOpen) && keyedKeysChanged(recentBox, recentSpecs);
    if (reveal.openLive) liveGroup.open = true;
    const grpB = (!sideScrollHydrating && (liveWillFlip || wasHid))
      ? gmSnap([recGrp, $("#shell-group")])
      : recentStructWillFlip
        ? gmSnap([$("#shell-group")])
        : new Map();

    // Patch #live-list before writing #live-count so patchKeyedList's internal
    // gmSnap(nodeMap.values()) also runs before any DOM mutation in renderSessions.
    patchKeyedList(liveBox, liveItems, 2);
    setText($("#live-count"), liveCountText);
    // 喵小弟 sits above both views' lists: how many, and how many wait on you (pinned first: a question or an unread error).
    const wantWorkerHid = !workerItems.length, workerNeed = g.workers.filter((a) => sidePin(a) < 2).length, needEl = $("#worker-need");
    if (workerGroup.hidden && !wantWorkerHid) workerGroup.open = true;
    if (workerGroup.hidden !== wantWorkerHid) workerGroup.hidden = wantWorkerHid;
    patchKeyedList($("#worker-list"), workerItems, 1);
    setText($("#worker-count"), g.workers.length ? String(g.workers.length) : "");
    if (needEl.hidden !== !workerNeed) needEl.hidden = !workerNeed;
    setText(needEl, workerNeed ? tx("side.workersNeed", "{n} 待查看", { n: workerNeed }) : "");
    // Its list scrolls on its own: the pane just opened shows there.
    if (reveal.worker) revealSideRow("#/p/" + encodeURIComponent(reveal.worker));
    // Active pane settles straight into read-done on completion.
    if (view === "pane" && current) markPaneSeen(current);
    syncPaneView();

    // Collapsed 54px Icon Rail: restrained vertical monogram + status dot strip for active agents (#t12760)
    const railLiveEl = $("#rail-live");
    const railSepEl = $("#rail-live-sep");
    if (railLiveEl) {
      const railItems = [...g.workers, ...g.blocked, ...g.errs, ...g.live].sort(compareLiveSession).slice(0, 10);
      const wantSepHid = railItems.length === 0;
      if (railSepEl && railSepEl.hidden !== wantSepHid) railSepEl.hidden = wantSepHid;
      const monoOf = (str) => {
        const s = String(str || "").replace(/^[^A-Za-z0-9\u4e00-\u9fff]+/, "").trim();
        const ch = Array.from(s)[0] || "•";
        return /[a-z]/.test(ch) ? ch.toUpperCase() : ch;
      };
      const railSpecs = railItems.map((s) => {
        if (s.pane_id) {
          const lbl = title(s);
          const rw = liveWorkerOf(s);
          const st = effectiveAgentStatus(s) || "idle";
          const railSt = st === "retrying" ? "working" : st;
          // todo (working) and last error (error) never coexist.
          const todoTxt = (st === "working" || st === "retrying") ? (formatSidebarTodo(s.todo)?.text || "") : "";
          const tip = `${lbl}${s.name && lbl !== s.name ? ` (${s.name})` : ""} · ${statusTip(s, railSt)}${todoTxt ? ` · ${todoTxt}` : ""}`;
          const stop = stopKind(st, s);
          const cls = `sr-agent${railSt === "error" || stop === "quota" ? " is-error" : railSt === "blocked" && !stop ? " is-blocked" : ""}`;
          const html = `<a class="${cls}" role="listitem" href="#/p/${encodeURIComponent(s.pane_id)}" data-rail-pane="${esc(s.pane_id)}"${rw ? ` data-rail-worker="${esc(rw.name)}"` : ""} title="${esc(tip)}" aria-label="${esc(tip)}"><span class="sr-mono" aria-hidden="true">${esc(monoOf(lbl))}</span><span class="sr-dot ${esc(railSt)}${stop ? ` is-${esc(stop)}` : ""}" aria-hidden="true"></span></a>`;
          return { key: "r:" + sideKey(s, "pane"), sig: html, html };
        }
        const lbl = extName(s);
        const st = s.status || "unknown";
        // One only counting down to 下班喵 isn't running.
        const tip = `${lbl} · ${s.live ? EXT_STATE[st] || tx("ext.st.running", "正在运行") : tx("ext.lastActive", "上次活动 {ago} · {app}", { ago: ago(s.updated || s.started), app: s.app || engineDisplayName(s.kind) })}`;
        const html = `<a class="sr-agent" role="listitem" href="#/x/${encodeURIComponent(s.id)}" title="${esc(tip)}" aria-label="${esc(tip)}"><span class="sr-mono" aria-hidden="true">${esc(monoOf(lbl))}</span><span class="sr-dot ${esc(st)}" aria-hidden="true"></span></a>`;
        return { key: "r:" + sideKey(s, "ext"), sig: html, html };
      });
      patchKeyedList(railLiveEl, railSpecs, 1, $(".sr-mid"));
    }

    // A search shows its matches in 下班喵's list, right under 上班喵's header, in place of both lists.
    $(".side-scroll")?.classList.toggle("is-finding", !!activeRecentQuery);
    const recentCntEl = $("#recent-inline-cnt");
    if (activeRecentQuery) {
      syncRecentFindUI();
      if (recentCntEl) {
        if (recentCntEl.hidden) recentCntEl.hidden = false;
        setText(recentCntEl, String(recentMatchCount));
      }
      if (recGrp && recGrp.hidden !== false) recGrp.hidden = false;
    } else {
      syncRecentFindUI();
      if (recentCntEl) {
        if (!recentCntEl.hidden) recentCntEl.hidden = true;
        setText(recentCntEl, "");
      }
      if (recGrp && recGrp.hidden !== false) recGrp.hidden = false;
    }

    patchKeyedList(recentBox, recentSpecs, 3);
    const lf = liveBox?._kF, rf = recentBox?._kF;
    if (!sideScrollHydrating && (lf || rf || (grpB.size && wasHid !== !!recGrp?.hidden))) {
      const fl = [...grpB, ...(lf || [])];
      if (rf) for (const [e, t] of rf) fl.push([e, t, recGrp]);
      gmFlip(fl, $(".side-scroll"));
    }
    // The status rows shown (search results keep none; workers, live or retired, belong to no project) take their
    // project tags, as [href, native object].
    const paneRow = (a) => ["#/p/" + encodeURIComponent(a.pane_id), a];
    projSideTags([
      ...g.blocked.map(paneRow), ...g.errs.map(paneRow),
      ...liveShown.map((s) => (s.pane_id ? paneRow(s) : ["#/x/" + encodeURIComponent(s.id), s])),
      ...recentShown.filter((x) => x.kind !== "pane" || isOffDuty(x.o)).map((x) => (x.kind === "pane" ? paneRow(x.o) : [(x.kind === "ext" ? "#/x/" : "#/h/") + encodeURIComponent(x.o.id), x.o])),
    ], !!activeRecentQuery);
    syncSideActive({ skipBadge: true });
  }
  // ── project tags on personal status rows (07e's projTagOf): a small name after the row's title, only for
  // a project it belongs to. A tag is written only when it changes. The last rows are kept for repaints after the
  // project lists change (07d projRepaint).
  let projSideRows = [], projSideFind = false, projSideOn = false;
  function projSideTags(rows = projSideRows, finding = projSideFind) {
    projSideRows = rows;
    projSideFind = finding;
    const want = new Map();
    for (const [href, o] of rows) {
      const t = projTagOf(o);
      if (t) want.set(href, t);
    }
    if (!want.size && !projSideOn) return;
    projSideOn = want.size > 0;
    for (const box of [$("#live-list"), finding ? null : $("#recent-list")]) {
      for (const a of box?.querySelectorAll?.("a.item") || []) {
        const at = a.querySelector(".nm"), old = a.querySelector(".ps-project");
        const t = (at && want.get(a.getAttribute("href"))) || "";
        if (!t) { old?.remove(); continue; }
        if (old?.textContent === t) continue;
        const el = old || document.createElement("span");
        el.className = "ps-project";
        el.textContent = el.title = t;
        if (!old) at.after(el);
      }
    }
  }
  // ── what the project rows (07e projLiveSet) take from the session store's selection: this Hub's personal panes (none
  // of Calico's) and outside sessions with a conversation or native session, each with its status as the Hub classes it
  // (candidateStatus; an outside one not running now is read), its title as the status sidebar has it (a pane's label,
  // else its topic; an outside one's own; none while untitled), and 上班喵 / 下班喵 as those lists split them (on duty:
  // what orders it there, compareLiveSession, and its countdown, dutyOf; else when it last worked). ready once this
  // Hub's state and its outside list both landed (07f guesses nothing off duty before). 01's markPaneSeen calls it bare
  // once opening a finished pane reads it, so its row reads at once.
  const PROJ_LIVE_ST = { working: "work", waiting: "work", starting: "work", retrying: "work", blocked: "confirm", done: "done", error: "error" };
  function projLive({ visibleAgents, visibleExt } = buildCalicoSessionFilter()) {
    const facts = [], st = (x) => PROJ_LIVE_ST[x] || "read";
    const put = (o, s, duty, t, name) => {
      const d = duty && dutyOf(o);
      facts.push({ o, st: s, name, duty, t, sig: duty ? liveOrderMs(o) + "\t" + liveStableKey(o) + "\t" + (d ? d.since + "\t" + d.end : "") : "-" + t });
    };
    for (const a of visibleAgents) {
      if (!a.is_agent || a.hub || isCalicoOwned(a) || !(a.session || a.sid)) continue;
      const duty = !isOffDuty(a);
      put(a, st(effectiveAgentStatus(a)), duty, duty ? 0 : offPaneMs(a), cleanLabel(a.label) || cleanLabel(a.topic));
    }
    for (const e of visibleExt) {
      if (e.hub || !(e.session || e.sid)) continue;
      const duty = extOnDuty(e);
      put(e, e.live ? st(e.status) : "read", duty, duty ? 0 : offExtMs(e), cleanLabel(e.title));
    }
    projLiveSet(facts, !!(state.ok || state.error) && !!_lastExtSig);
  }
  // Show a clicked @-reference's row: open its group, clear a search hiding it, and scroll its list
  // only when it is not fully visible.
  function revealSideRow(href) {
    if (href === location.hash) {
      const active = $(".side-full .ps-kid.is-current");
      if (active) { active.scrollIntoView({ block: "nearest" }); return; }
    }
    if (!/^#\/[pxh]\//.test(href)) return;
    const sel = `:is(.side-scroll, #worker-list) :is(a.item, a.worker-link)[href="${CSS.escape(href)}"]`;
    const finding = recentFindOpen && !!recentFindQuery.trim();
    let row = $$(sel).find((r) => !(finding && r.closest("#live-list")));
    if (!row && (view === "ext" || view === "pane") && finding) {
      let listed = view === "pane" && !!find(current);
      if (view === "ext") {
        const { visibleExt, visibleHist } = buildCalicoSessionFilter();
        listed = extCur.startsWith("h:") ? visibleHist.some((h) => h.id === extCur.slice(2)) : visibleExt.some((e) => e.id === extCur);
      }
      if (listed) {
        closeRecentFind();
        row = $(sel);
      }
    }
    if (!row) return;
    const group = row.closest("details");
    if (group && !group.open) group.open = true;
    if (row.closest("#recent-list")?.hidden) setRecentGroupOpen(true, { persist: true });
    const sc = row.closest("#worker-list, .side-scroll"), r = row.getBoundingClientRect();
    const top = sc.getBoundingClientRect().top + sc.clientTop;
    if (r.top < top || r.bottom > top + sc.clientHeight) row.scrollIntoView({ block: "nearest" });
  }
  // Look up the open session again in a moment (a few times at most).
  let extSoonT = null, extSoonN = 0;
  function extSoon() {
    if (extSoonT || extSoonN >= 15) return;
    extSoonN++;
    extSoonT = setTimeout(() => { extSoonT = null; if (view === "ext") loadExternal(); }, 1500);
  }
  function extWorking(gone) {
    const box = $("#x-working");
    const e = !gone && !extCur?.startsWith("h:") && ext.find((x) => x.id === extCur);
    const st = e && e.live ? e.status : "";
    const text = { working: tx("ext.stillRunningThere", "{app}里还在跑…", { app: (e && e.app) || tx("ext.otherTerm", "另一个终端") }), blocked: tx("ext.st.blocked", "等电脑那边确认") }[st] || "";
    const prev = box.hidden ? "" : box.textContent;
    if (!text) { box.hidden = true; return; }
    if (text === prev) return;
    const was = nearBottom($("#x-thread"));
    box.className = "working-row " + st;
    box.innerHTML = `<span class="dot ${st}"></span>${esc(text)}`;
    box.hidden = false;
    stick($("#x-thread"), was);
  }
  // The session open here the human can set a reminder about, live or ended: where its actions say remind.
  function extRemindSrc() {
    const h = extCur?.startsWith("h:") && hist.find((x) => x.id === extCur.slice(2));
    if (h) return actsOf(h).remind ? { src: h, title: histName(h) } : null;
    const e = ext.find((x) => x.id === extCur);
    return actsOf(e).remind ? { src: e, title: extName(e) } : null;
  }
  // Its archive button (#x-archive): for the sessions a reminder can name, not one at work, and one only its reference
  // opens (#/s/, no list has it any more) while archived.
  function extArchiveSrc() {
    const at = sessionRefOf(extCur), s = at ? projUI.archived.find((x) => projSessKey(x) === projSessKey(at)) : extRemindSrc()?.src;
    return s && !s.hub ? { s, name: at ? projTitle(s) : extRemindSrc().title } : null;
  }
  function syncExtArchive() {
    const b = $("#x-archive"), a = extArchiveSrc();
    if (!b) return;
    b.hidden = !a || (!a.s.archived && extGoing(a.s));
    b.title = a?.s.archived ? tx("side.unarchive", "取消归档") : tx("side.archive", "归档会话");
    b.setAttribute("aria-label", b.title);
    b.classList.toggle("on", !!a?.s.archived);
  }
  $("#x-archive")?.addEventListener("click", () => {
    const a = extArchiveSrc();
    if (a) void archiveSession(a.s, !a.s.archived, a.name);
  });
  // ── session reminders: 好了叫我 (once) / 每次好了都叫我 (always) per session, kept by the Hub, plus 定时提醒….
  // A session is its kind + session + machine; the Hub takes the /api/super/ref fields (remindRefOf).
  const remindMenu = $("#remind-menu");
  const sessReminders = new Map(); // remindKey -> "once" | "always"
  let sessRemindSeq = 0, sessRemindAt = 0, sessRemindPending = 0, sessRemindStale = false, sessRemindWrites = Promise.resolve();
  let lastRemindEntry = "", remindMenuSrc = null, remindMenuBtn = null, remindMenuShut = null;
  function remindKey(r) { return `${String(r?.kind || "").toLowerCase()}\n${r?.session || ""}\n${r?.machine || ""}`; }
  function sessRemindMode(src) { return sessReminders.size && src?.session ? sessReminders.get(remindKey(src)) || "" : ""; }
  // Header renders reach this at boot, so no clipCiteLabel here (its consts come later): a plain 80-character cap.
  function remindRefOf(s) {
    const m = s ? sessionCiteTarget(s.src).match(SESSION_REF_TARGET_RE) : null;
    return m ? { kind: m[1], session: m[2], machine: m[3] || "", cwd: m[4] || "", title: [...String(s.title || "").replace(/\s+/g, " ").trim()].slice(0, 80).join("") } : null;
  }
  // The human's own session open in front of them, if any; on the projects page, the one previewed.
  function currentRemindSrc() {
    return view === "pane" ? paneRemindSrc(find(current)) : view === "ext" ? extRemindSrc()
      : view === "projects" && projPv.s ? { src: projPv.s, title: projPv.s.title } : null;
  }
  function remindBellSvg() {
    return '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/></svg>';
  }
  function remindTip(mode) {
    return mode === "always" ? tx("remind.onTipAlways", "每次好了都会叫你") : mode === "once" ? tx("remind.onTipOnce", "好了会叫你") : "";
  }
  // A sidebar row's bell while its session has a reminder.
  function remindBellHTML(src) {
    const mode = sessRemindMode(src);
    return mode ? `<span class="item-bell" data-mode="${mode}" role="img" title="${esc(remindTip(mode))}" aria-label="${esc(remindTip(mode))}">${remindBellSvg()}</span>` : "";
  }
  async function loadSessionReminders(minMs = 0) {
    if (minMs && Date.now() - sessRemindAt < minMs) return;
    const seq = ++sessRemindSeq;
    sessRemindAt = Date.now();
    const r = await api("/api/super/session-reminder", { local: true }).catch(() => null);
    if (seq !== sessRemindSeq || sessRemindPending || !Array.isArray(r?.items)) return;
    const next = new Map(r.items.filter((it) => it?.mode === "once" || it?.mode === "always").map((it) => [remindKey(it), it.mode]));
    if (next.size === sessReminders.size && [...next].every(([k, m]) => sessReminders.get(k) === m)) return;
    sessReminders.clear();
    for (const [k, m] of next) sessReminders.set(k, m);
    remindRepaint();
  }
  // A reminder just posted in the main chat may have used up a 好了叫我: read them again.
  function syncRemindersFromEntries(entries) {
    for (let i = (entries?.length || 0) - 1, n = 0; i >= 0 && n < 20; i--, n++) {
      const e = entries[i];
      if (e?.kind !== "reminder") continue;
      if (e.id !== lastRemindEntry) { lastRemindEntry = e.id; loadSessionReminders(); }
      return;
    }
  }
  // On the seen beat in front: a 好了叫我 can be used up quietly while you watch it, and another page may change any.
  function refreshSessionReminders() {
    loadSessionReminders([...sessReminders.values()].includes("once") ? 0 : 120e3);
  }
  // mode "" turns it off. Shown at once; writes go one at a time in click order, and a read answering
  // while one is out or begun before it landed is dropped. A failed write reads the Hub again once all are done.
  async function setSessionRemind(ref, mode) {
    const k = remindKey(ref);
    if ((sessReminders.get(k) || "") === mode) return;
    if (mode) sessReminders.set(k, mode); else sessReminders.delete(k);
    remindRepaint();
    sessRemindPending++;
    const write = sessRemindWrites.then(() => api("/api/super/session-reminder", { body: { ...ref, mode }, local: true }));
    sessRemindWrites = write.catch(() => {});
    try {
      await write;
    } catch (err) {
      if (!err?.authRevoked) {
        sessRemindStale = true;
        toast(tx("remind.failed", "提醒没设上，请重试"), "attn");
      }
    }
    sessRemindSeq++;
    if (--sessRemindPending || !sessRemindStale) return;
    sessRemindStale = false;
    loadSessionReminders();
  }
  function remindRepaint() {
    renderSide();
    if (typeof projSidePaint === "function") projSidePaint();
    if (view === "pane") syncRemindBell($("#d-remind"), paneRemindSrc(find(current)));
    else if (view === "ext") syncRemindBell($("#x-remind"), extRemindSrc());
  }
  // A session header's bell: shown for the human's own sessions, lit while one is set.
  function syncRemindBell(btn, s) {
    if (btn) {
      const ref = remindRefOf(s), mode = ref ? sessReminders.get(remindKey(ref)) || "" : "";
      btn.hidden = !ref;
      btn.classList.toggle("on", !!mode);
      btn.title = remindTip(mode) || tx("remind.btn", "提醒我");
    }
    syncSeenView();
  }
  function remindMenuHTML(mode) {
    const item = (m, label, sub) => `<button type="button" aria-pressed="${mode === m}" data-remind="${m}"><span>${esc(label)}</span><small>${esc(sub)}</small></button>`;
    return item("once", tx("remind.once", "好了叫我"), tx("remind.onceSub", "本轮结束或需要你处理时提醒一次"))
      + item("always", tx("remind.always", "每次好了都叫我"), tx("remind.alwaysSub", "每轮都提醒，再点一次关闭"))
      + `<hr><button type="button" data-remind="timer"><span>${esc(tx("remind.timer", "定时提醒…"))}</span></button>`;
  }
  // From a header bell; a second click on it closes.
  function openRemindMenu(btn, s) {
    const shut = remindMenuShut, ref = remindRefOf(s);
    if (remindMenu?.matches?.(":popover-open")) remindMenu.hidePopover();
    if (!remindMenu || !ref || (shut?.b === btn && Date.now() - shut.t < 300)) return;
    remindMenuSrc = s;
    remindMenuBtn = btn;
    remindMenu.innerHTML = remindMenuHTML(sessReminders.get(remindKey(ref)) || "");
    remindMenu.showPopover();
    btn.setAttribute("aria-expanded", "true");
    const r = btn.getBoundingClientRect(), w = remindMenu.offsetWidth || 0;
    remindMenu.style.left = Math.max(8, Math.min(r.right - w, innerWidth - w - 8)) + "px";
    remindMenu.style.top = r.bottom + 4 + "px";
    (remindMenu.querySelector('[aria-pressed="true"]') || remindMenu.querySelector("button"))?.focus();
  }
  remindMenu?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-remind]"), s = remindMenuSrc, ref = remindRefOf(s);
    if (!b || !ref) return;
    remindMenu.hidePopover();
    const m = b.dataset.remind;
    if (m === "timer") openSessionTimer(s);
    else setSessionRemind(ref, sessReminders.get(remindKey(ref)) === m ? "" : m);
  });
  remindMenu?.addEventListener("keydown", (e) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    const items = [...remindMenu.querySelectorAll("button")], i = items.indexOf(document.activeElement);
    e.preventDefault();
    items[(i + (e.key === "ArrowDown" ? 1 : items.length - 1) + items.length) % items.length]?.focus();
  });
  // Light dismiss runs on pointerdown, before the bell's click: note it so that click doesn't reopen.
  remindMenu?.addEventListener("beforetoggle", (e) => {
    if (e.newState !== "closed") return;
    const b = remindMenuBtn, inside = remindMenu.contains(document.activeElement);
    b?.setAttribute("aria-expanded", "false");
    remindMenuShut = { b, t: Date.now() };
    if (inside && b?.isConnected) b.focus();
  });
  addEventListener("focus", () => { if (booted && !cachePreAuth && !isLoginVisible()) loadSessionReminders(15000); });
  // 定时提醒…: a one-off reminder form with the session linked beside its plain text.
  // The latest click wins: an earlier one answering late never reopens the form over it.
  let remindSeq = 0;
  async function openSessionTimer(s) {
    const ref = remindRefOf(s);
    if (!ref) return;
    const seq = ++remindSeq;
    ref.title = clipCiteLabel(s.title) || ref.title;
    // The panel loads meanwhile, so the form opens right after this check, never for an older click.
    let failed = null;
    const [r] = await Promise.all([
      api("/api/super/ref", { body: ref, local: true }).catch(() => null),
      ensureAppPanelsLoaded().catch((err) => { failed = err; }),
    ]);
    if (seq !== remindSeq) return;
    if (failed) { toast(lazyFailText(failed, tx("common.panelLoadFailed", "面板组件加载失败，请重试")), "attn"); return; }
    openTimerModal({ link: insertCiteTokenIntoValue("", 0, 0, ref.title, r?.id || sessionCiteTarget(s.src)).token });
  }
  // Where a message goes, as its actions say (via, with send "external"); none said, no hint.
  function extSendHint(e) {
    const via = actsOf(e).via;
    if (via === "inbox") return tx("ext.viaInbox", "经会话收件箱送达");
    if (via === "agy") return tx("ext.viaAgy", "经 Antigravity 送达");
    if (via === "app") return tx("ext.viaCodexApp", "经 Codex App 送达");
    return via === "daemon" || via === "bg" ? tx("ext.viaCodexBg", "经 Codex 后台送达") : "";
  }
  // An unlisted session reference supplies no trusted directory. The Hub's project
  // list matches it by kind, machine and full session id and can land after the log.
  function outsideReplySession() {
    const row = fileContextSession();
    if (!extCur?.startsWith("s:") || !row) return row;
    // While an archive moves between lists, keep the preview, never review rights.
    const last = $("#x-thread")?._replySession;
    return replyProjectSession(row) || (last?.page === extCur && projSessKey(last.row) === projSessKey(row) ? last.row : null);
  }
  function syncReplyReference(th) {
    if (!th?._msgs?.length) return;
    const row = outsideReplySession();
    if (th._threadCwd !== (row?.cwd || "") || th._threadMachine !== (row ? machineOfPane(row) : undefined)) th._redraw?.();
  }
  function renderExtHead(gone) {
    extWorking(gone);
    syncQuotaContext();
    const ref = sessionRefOf(extCur);
    if (ref || extCur?.startsWith("h:")) return renderHistHead(extCur.slice(2), ref);
    xComposer?.syncScope(); // the list may have just named its conversation
    $("#x-tag").textContent = tx("ext.readonly", "只读");
    xInput.syncMode?.();
    xInput.placeholder = tx("ext.inputPh", "发消息给它，它会在原来的窗口里接着做…");
    $("#x-resume-hint").hidden = true;
    $("#x-hint").hidden = false;
    syncResumePicks(null);
    $("#x-takeover").textContent = tx("ext.takeover", "一键接管");
    $("#x-takeover").className = "btn ghost small";
    $("#x-composer").hidden = true;
    syncRemindBell($("#x-remind"), extRemindSrc());
    syncExtArchive();
    const e = ext.find((x) => x.id === extCur);
    // The transcript can arrive before its machine and directory are listed.
    syncReplyReference($("#x-thread"));
    if (!e) {
      $("#x-status").textContent = gone ? tx("st.gone", "已退出") : tx("ext.connectingMachine", "正在连接那台电脑…");
      $("#x-status").className = "status " + (gone ? "ended" : "unknown");
      $("#x-takeover").disabled = true;
      if (!gone) extSoon();
      return;
    }
    $("#x-name").textContent = extName(e);
    const xKindEl = $("#x-kind");
    if (xKindEl) {
      const eb = renderEngineModelBadge({ kind: e.kind, model: e.model, effort: e.effort, machine: e.machine || "", allowCatalogDefault: false, className: "eng-meta-sm" });
      xKindEl.classList.add("is-eng-badge");
      xKindEl.innerHTML = eb.html;
      xKindEl.title = eb.tip || engineDisplayName(e.kind);
    }
    $("#x-status").textContent = gone ? tx("st.gone", "已退出") : tx("ext.runningApp", "正在运行 · {app}", { app: e.app || tx("ext.otherTerm", "另一个终端") });
    $("#x-status").className = "status " + (gone ? "ended" : "unknown");
    $("#x-cwd").textContent = (shownMachine(e.machine) ? machineName(e.machine) + " · " : "") + tilde(e.cwd);
    const app = e.app || tx("ext.otherTerm", "另一个终端");
    // What it takes from here: messages where it runs, or a takeover into a herdr pane (stopping what runs it first).
    const acts = actsOf(e), canSend = acts.send === "external";
    if (!e.live && !gone) {
      // A desktop app's conversation that is not running right now.
      $("#x-tag").textContent = canSend ? tx("ext.chatable", "可对话") : tx("ext.readonly", "只读");
      $("#x-status").textContent = tx("ext.lastActive", "上次活动 {ago} · {app}", { ago: ago(e.updated || e.started), app });
      $("#x-status").className = "status ended";
      $("#x-takeover").hidden = !acts.takeover;
      $("#x-takeover").disabled = false;
      $("#x-takeover").textContent = tx("ext.continueInHerdr", "在 herdr 里继续");
      $("#x-takeover").className = "btn ghost small";
      $("#x-composer").hidden = !canSend;
      if (canSend) $("#x-hint").textContent = extSendHint(e);
      $("#x-note").textContent = canSend ? ""
        : (e.read_only || "") + (acts.takeover ? tx("ext.canContinueHint", "。也可以在 herdr 里用同一个会话继续，之后就能在这里对话。") : "");
      return;
    }
    $("#x-takeover").hidden = !acts.takeover;
    $("#x-note").textContent = gone ? tx("ext.processExited", "这个进程已经退出了。")
        : !e.session ? tx("ext.noSessionYet", "它跑在 {app} 里，还没有会话记录，所以没法接管。", { app })
        : acts.takeover
          ? tx("ext.readonlyTakeoverNote", "它跑在 {app} 里，Calico 只能看，不能往里面打字。接管会先结束那边的进程（相当于按 Ctrl-C），再在 herdr 里接着同一个会话继续，之后就能在这里和它对话。", { app })
          : tx("ext.readonlyOnlyNote", "它跑在 {app} 里，Calico 目前只能查看。", { app });
    $("#x-takeover").disabled = !!gone || !acts.takeover;
    if (e.status && !gone) {
      $("#x-status").textContent = `${{ working: tx("ext.st.runningShort", "正在跑"), waiting: tx("ext.st.waiting", "在等后台任务"), idle: tx("ext.st.idlePrompt", "空闲，等你发话"), blocked: tx("ext.st.blocked", "等电脑那边确认") }[e.status] || tx("ext.st.running", "正在运行")} · ${app}`;
      $("#x-status").className = "status " + e.status;
    }
    if (canSend && !gone) {
      // It takes messages where it runs: no need to take it over.
      $("#x-tag").textContent = tx("ext.chatable", "可对话");
      $("#x-composer").hidden = false;
      $("#x-takeover").className = "btn ghost small";
      $("#x-hint").textContent = extSendHint(e);
      $("#x-note").textContent = "";
    } else if (!gone && e.read_only) {
      // Only a takeover that ends what runs it says so; one that just reopens it doesn't.
      $("#x-note").textContent = e.read_only + (acts.takeover === "stop"
        ? tx("ext.takeoverSuffix", "。接管会先结束那边的进程（相当于按 Ctrl-C），再在 herdr 里接着同一个会话继续。")
        : "");
    }
  }
  $("#x-remind")?.addEventListener("click", (e) => openRemindMenu(e.currentTarget, extRemindSrc()));
  // The page's conversation's draft (extDraftScope), shared with its pane's (01's sessionDrafts). key: the page it
  // was sent from (beforeSend, with its row as listed then), wherever the user is once its files are up; a send that
  // fails comes back to the conversation it was written for, never resent anywhere else.
  // op: the message's delivery (00b), taken as the user sent it; a note (a held message's own word) shows as ever.
  // Its session links go by ID to an agent of this Hub (withSessionIDs).
  const xInput = composerEditor($("#x-input"), { want: () => actsOf(currentHistory()).send === "resume" });
  xComposer = bindComposer($("#x-composer"), xInput, async (text, { h, e, op, picks }) => {
    if (h) return withSessionIDs(text, (t) => resumeHist(h, t, op, picks), h);
    if (!e) throw new Error(tx("ext.sessionEndedErr", "这个会话已经结束了"));
    if (actsOf(e).send !== "external") throw new Error(tx("detail.cantSend", "这个会话现在不能从这里发送；草稿会保留"));
    const r = await withSessionIDs(text, (t) => sessionCommand(extCmd(e), "external-send", { text: t }, op), e);
    if (r.note) toast(r.note, "attn");
  }, () => { // files go to the computer it runs (or ran) on, its linked Hub's tagged so (loadHubList)
    const e = currentHistory() || ext.find((x) => x.id === extCur);
    return e?.machine || "";
  }, { drafts: sessionDrafts, scope: () => (view === "ext" && extCur ? extDraftScope(extCur) : ""),
    beforeSend: () => {
      if (view !== "ext" || !extCur) return false;
      const h = currentHistory();
      return extCur.startsWith("h:") ? { h: asSent(h), picks: resumePicks(h), op: newOpId() }
        : { e: asSent(ext.find((x) => x.id === extCur)), op: newOpId() };
    } });
  function closeExt() { leaveChatFeed($("#x-thread")); histRead?.abort(); histRead = null; }
  const handleSideWorkerClick = (ev) => {
    if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || ev.button !== 0) return;
    if (ev.target.closest(".item-th-btn, .item-close-btn")) return;
    const link = ev.target.closest("a.worker-link");
    const item = !link && (ev.target.closest("a.item[data-side-worker]") || ev.target.closest("a.item[data-archive-only]"));
    const target = link ? extractWorkerTargetFromEl(link) : item && {
      worker: item.dataset.sideWorker || "",
      paneId: item.dataset.paneId || "",
      histId: item.dataset.histId || "",
      archiveOnly: item.dataset.archiveOnly === "1",
    };
    if (!target) return;
    ev.preventDefault();
    openWorkerFromAnywhere(target);
    // Opening the worker drawer counts as viewing the pane: settle its herd cue while keeping it highlighted until closed.
    if (target.paneId) {
      markPaneSeen(target.paneId);
      renderSessions();
    }
  };
  $("#worker-list").addEventListener("click", handleSideWorkerClick);
  // ── 上班喵's countdown to 下班喵 on this Hub's own settled personal sessions, and on the sessions outside herdr it
  // lists ("x:"+id): a fixed button in a status row's dot place on its title line (02's itemSpec, extSpec) and in a
  // tree row's (07f). A small clock while it runs; none while this tab shows the session (its beats hold the
  // clock). Hovering the row turns it into a moon; only the button clocks out, and hovered or
  // focused it shows a tip beside it. Clocking out navigates nowhere and leaves what is open; its toast offers the
  // undo for as long as the Hub takes it, and the state stream, or for an outside one the session list, moves the
  // row on every device either way.
  const UNDO_CLOCK_OUT_MS = 6000;
  const dutyIcon = (cls, d, size) => `<svg class="${cls}" viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${d}</svg>`;
  const DUTY_CLOCK = dutyIcon("clock", '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>', 15);
  const DUTY_MOON = dutyIcon("moon", '<path d="M20.9 13A9.2 9.2 0 0 1 11 3.1 9 9 0 1 0 20.9 13Z"/>', 16);
  let dutyTipEl = null, dutyTipFor = null;
  // The countdown o (a pane, or a session outside herdr) runs, or null: { pane, since, from, end }. since is the
  // Hub's own start, sent back verbatim to clock out of exactly that countdown. A stale sample's clock stands still
  // at the Hub, its session maybe at work again: none to show or clock out of.
  function dutyOf(o) {
    if (!o || o.hub || o.stale || o.duty !== "on") return null;
    const herd = o.pane_id ? herdStateOf(o) : "";
    const settled = o.pane_id ? herd === "read-done" || (herd === "error" && o.seen) : !extGoing(o);
    const end = settled ? toValidTs(o.off_at) : 0, from = end ? toValidTs(o.away) : 0;
    return from ? { pane: o.pane_id || "x:" + o.id, since: o.away, from, end } : null;
  }
  // The session this tab shows, whose countdown its beats hold (01's syncPaneView).
  function dutyViewing() {
    return view === "pane" ? current || "" : view === "ext" && extCur && !extCur.startsWith("h:") ? "x:" + extCur : "";
  }
  // The button's text is its aria-label; is-viewing hides its clock (syncSideClock keeps it with the route).
  function dutyButtonHTML(d, name) {
    return `<button type="button" class="duty${d.pane === dutyViewing() ? " is-viewing" : ""}" data-duty-pane="${esc(d.pane)}" data-since="${esc(d.since)}" data-from="${d.from}" data-end="${d.end}"`
      + ` data-name="${esc(name)}" aria-label="${esc(tx("side.dutyEarlyAria", "提前下班「{name}」", { name }))}" aria-describedby="duty-tip">${DUTY_CLOCK}${DUTY_MOON}</button>`;
  }
  // The sidebar's clock: each idle row's send time ("38 分钟前", off its row's signature) and which countdown this tab
  // holds, as the route and the time have them: on route changes and list paints (02's syncSideActive) and every
  // 10 seconds. With none shown it returns before touching this file's state.
  function syncSideClock() {
    const live = $("#live-list"), sent = [...(live?.querySelectorAll?.("time[data-sent]") || [])];
    const btns = [live, $("#proj-side-tree")].flatMap((box) => [...(box?.querySelectorAll?.(".duty") || [])]);
    for (const t of sent) {
      const text = ago(t.getAttribute("datetime"));
      if (t.textContent !== text) t.textContent = text;
    }
    if (!btns.length) return;
    const viewing = dutyViewing();
    for (const b of btns) b.classList.toggle("is-viewing", b.dataset.dutyPane === viewing);
  }
  // A view report's reply (01's reportPaneView) names the countdown the Hub runs for pane now: rows still holding an
  // earlier one take it, for the tip and to clock out of, ahead of the state stream or the session list. A later
  // round's, already newer, stays.
  function adoptDuty(pane, v) {
    const from = toValidTs(v?.away), end = toValidTs(v?.off_at);
    if (!from || !end) return;
    for (const b of document.querySelectorAll("#live-list .duty, #proj-side-tree .duty")) {
      if (b.dataset.dutyPane !== pane || Number(b.dataset.from) >= from) continue;
      Object.assign(b.dataset, { since: v.away, from, end });
    }
  }
  setInterval(() => {
    syncSideClock();
    if (dutyTipFor && !dutyTipFor.isConnected) hideDutyTip();
    else if (dutyTipFor) showDutyTip(dutyTipFor);
  }, 10e3);
  async function clockOutEarly(btn) {
    const pane = btn.dataset.dutyPane || "", name = btn.dataset.name || pane;
    hideDutyTip();
    btn.disabled = true;
    const sent = performance.now();
    const relist = () => { if (pane.startsWith("x:")) void loadExternal(); };
    let r;
    try {
      // This tab's views move countdowns: of what it shows on each beat, of what it leaves as it goes. Ask for the
      // one the Hub runs now on what it shows, and wait for every report still on its way: their replies hand the
      // row the countdown to clock out of (adoptDuty).
      if (pane === dutyViewing()) reportPaneView(pane);
      await viewReports;
      r = await api("/api/off-duty", { body: { pane, since: btn.dataset.since || "" } });
    } catch {
      btn.disabled = false;
      relist();
      toast(tx("side.dutyEarlyFail", "没能提前下班，倒计时已变化"), "attn");
      return;
    }
    relist();
    const undo = async () => {
      try { await api("/api/off-duty", { body: { pane, undo: r.early } }); btn.disabled = false; relist(); }
      catch { toast(tx("side.dutyUndoFail", "没能撤销，已超时或状态已变化"), "attn"); }
    };
    // The Hub takes the undo within 6 seconds and before the countdown's own deadline, whichever comes first.
    const undoFor = Math.min(UNDO_CLOCK_OUT_MS - (performance.now() - sent), Number(btn.dataset.end) - Date.now());
    const msg = tx("side.dutyEarlyDone", "「{name}」已提前下班", { name });
    if (r?.early && undoFor > 0) toast(msg, "", { icon: DUTY_MOON, ttl: undoFor, action: { label: tx("common.undo", "撤销"), run: undo } });
    else toast(msg, "", { icon: DUTY_MOON });
  }
  // A wait of n minutes, in hours and minutes.
  function dutyWaitText(n) {
    const part = (n, unit) => tx("timer.durUnit", "{n} {unit}", { n, unit });
    const h = Math.floor(n / 60), m = n % 60;
    return [h ? part(h, tx("timer.unitHour", "小时")) : "", m ? part(m, tx("timer.unitMin", "分钟")) : ""].filter(Boolean).join(" ");
  }
  // 提前下班, over when the Hub would clock it out: shown, the clock is held while you look, so leaving starts it;
  // otherwise the time left, in minutes rounded up, and the local time.
  function showDutyTip(btn) {
    if (!dutyTipEl) {
      dutyTipEl = document.createElement("div");
      dutyTipEl.id = "duty-tip";
      dutyTipEl.className = "duty-tip";
      dutyTipEl.setAttribute("role", "tooltip");
      document.body.appendChild(dutyTipEl);
    }
    dutyTipFor = btn;
    const end = Number(btn.dataset.end), n = Math.max(1, Math.ceil((end - Date.now()) / 60e3));
    const info = btn.dataset.dutyPane === dutyViewing() ? tx("side.dutyViewingTip", "正在查看，离开 {wait}后自动下班", { wait: dutyWaitText(Math.round((end - Number(btn.dataset.from)) / 60e3)) })
      : tx("side.dutyTip", "{wait}后自动下班（{time}）", { wait: dutyWaitText(n), time: formatHHMM24(end) });
    dutyTipEl.innerHTML = `<b>${esc(tx("side.dutyEarly", "提前下班"))}</b><span class="info">${esc(info)}</span>`;
    dutyTipEl.hidden = false;
    const r = btn.getBoundingClientRect();
    dutyTipEl.style.top = `${Math.round(r.top + r.height / 2 - dutyTipEl.offsetHeight / 2)}px`;
    dutyTipEl.style.left = `${Math.round(r.right + 11)}px`;
  }
  function hideDutyTip() {
    dutyTipFor = null;
    if (dutyTipEl) dutyTipEl.hidden = true;
  }
  // Status rows and tree rows alike.
  for (const box of [$("#live-list"), $("#proj-side-tree")]) {
    for (const type of ["pointerover", "focusin"]) {
      box?.addEventListener(type, (ev) => { const b = ev.target.closest?.(".duty"); if (b) showDutyTip(b); });
    }
    for (const type of ["pointerout", "focusout"]) {
      box?.addEventListener(type, (ev) => {
        const b = ev.target.closest?.(".duty");
        if (b && !b.contains(ev.relatedTarget)) hideDutyTip();
      });
    }
    box?.addEventListener("click", (ev) => {
      const b = ev.target.closest?.(".duty");
      if (!b) return;
      ev.preventDefault();
      ev.stopPropagation();
      if (!b.disabled) void clockOutEarly(b);
    });
  }
  $(".side-scroll")?.addEventListener("scroll", hideDutyTip, { passive: true });
  document.addEventListener("keydown", (ev) => { if (ev.key === "Escape" && dutyTipFor) hideDutyTip(); });
  $("#live-list").addEventListener("click", (ev) => {
    const closeBtn = ev.target.closest(".item-close-btn");
    if (closeBtn) {
      ev.preventDefault();
      ev.stopPropagation();
      void closeLiveSession({
        paneId: closeBtn.dataset.sideClosePane || "",
        worker: closeBtn.dataset.sideCloseWorker || "",
        workspaceId: closeBtn.dataset.sideCloseWs || "",
      });
      return;
    }
    if (ev.target.closest("[data-act=live-more]")) {
      ev.preventDefault();
      liveRevealTarget = null;
      liveAll = !liveAll;
      store.set("liveAll", liveAll);
      renderSessions();
      return;
    }
    handleSideWorkerClick(ev);
  });
  $("#rail-live")?.addEventListener("click", (ev) => {
    if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || ev.button !== 0) return;
    const a = ev.target.closest("a.sr-agent[data-rail-pane]");
    if (!a) return;
    const worker = a.dataset.railWorker || "";
    const paneId = a.dataset.railPane || "";
    if (!worker && !paneId) return;
    ev.preventDefault();
    // Rail click also marks the pane seen.
    if (paneId) markPaneSeen(paneId);
    openWorkerFromAnywhere({ worker, paneId });
  });
  $("#recent-add-btn")?.addEventListener("click", (e) => {
    e.preventDefault();
    e.stopPropagation();
    drawerShell().closeSidebarOverlay();
    projLaunchOpen(); // 07g: pick a computer and an agent, then a blank chat
  });
  $("#shell-add-btn")?.addEventListener("click", (e) => {
    e.preventDefault();
    e.stopPropagation();
    drawerShell().closeSidebarOverlay();
    openLauncher({ mode: "shell" });
  });
  $("#recent-list").addEventListener("click", (ev) => {
    if (ev.target.closest("[data-act=older-tasks]")) {
      ev.preventDefault();
      loadOlderWorkers();
      renderSessions();
      return;
    }
    if (ev.target.closest("[data-act=recent-expand]")) {
      ev.preventDefault();
      extAll = !extAll; store.set("extAll", extAll);
      renderExt();
      return;
    }
    if (ev.target.closest("[data-act=recent-find-clear]")) {
      ev.preventDefault();
      closeRecentFind({ refocusBtn: false });
      return;
    }
    handleSideWorkerClick(ev);
  });
  async function openExt(id, restore = null) {
    closeExt();
    const ref = sessionRefOf(id);
    if (ref || id.startsWith("h:")) return openHist(id.slice(2), restore, ref);
    const el = $("#x-thread");
    el._msgs = null;
    el._workSteps = null; el._workURL = null; // its stream's messages: no collapsed runs to read
    // Its tail: an outside session runs on that computer, its steps saying so; listed no longer live, it ended.
    el._live = () => idleLiveCtx(!ext.find((x) => x.id === id)?.live);
    el._restore = restore && !restore.atBottom ? restore : null;
    clearSessCard(sessCardOf(el)); // what it drew (from the cache too) is this session's
    openSessCard(sessCardOf(el), `/api/external/${encodeURIComponent(id)}/overview`, () => !ext.find((x) => x.id === id)?.live); // ended as listed, its tail too
    primeThread(el, "x:" + id);
    resetEarlier(el, (c) => `/api/external/${encodeURIComponent(id)}/earlier?before=${c}`);
    extSoonN = 0;
    if (!ext.some((e) => e.id === id)) void loadExternal();
    renderExtHead();
    const mine = () => view === "ext" && extCur === id;
    const chat = {}; // its view on the session's feed (11-chat-feed), which reconnects keeping what shows
    const here = () => mine() && el._chatView === chat;
    let received = false;
    const show = (msgs) => {
      keepThread("x:" + id, msgs);
      drawThread(msgs, el, tx("ext.noMsgsYet", "这个会话还没有消息。"));
      extWorking();
    };
    // Finite snapshot read while remote stream warms up.
    const fallback = setTimeout(async () => {
      if (received || !here()) return;
      if (el.querySelector(".thread-skel")) el.innerHTML = `<div class="thread-empty">${esc(tx("ext.readingRemote", "正在读取远端会话记录…"))}</div>`;
      try {
        const p = await api(`/api/external/${encodeURIComponent(id)}/snapshot`, { timeout: 12000 });
        if (!received && here() && Array.isArray(p.msgs)) chatFeedSnapshot(el, p);
      } catch {
        if (!received && here() && !el._msgs) el.innerHTML = `<div class="thread-empty">${esc(tx("ext.waitingStream", "暂时读不到会话记录，正在等待实时连接…"))}</div>`;
      }
    }, 4000);
    el._redraw = () => { if (mine()) show(threadMsgs(el)); }; // given up on, it still shows what it read
    chat.draw = (msgs) => { if (here()) show(msgs !== null ? msgs : threadMsgs(el)); };
    chat.meta = (m) => {
      if (!here()) return;
      extSoonN = 0;
      if (!ext.some((e) => e.id === id)) loadExternal();
      if (!m?.structured) {
        received = true;
        clearTimeout(fallback);
        el.innerHTML = `<div class="thread-empty">${esc(tx("ext.notFoundRec", "还没有找到这个会话的记录。"))}</div>`;
      }
    };
    chat.applied = () => {
      received = true;
      clearTimeout(fallback);
    };
    chat.gone = () => {
      if (!here()) return;
      clearTimeout(fallback);
      if (el.querySelector(".thread-skel")) el.innerHTML = `<div class="thread-empty">${esc(tx("ext.endedEmpty", "这个会话已经结束了。"))}</div>`;
      closeExt();
      renderExtHead(true);
    };
    // Its connection closed: retried sooner than a pane's, and given up after 20 tries in a row.
    chat.lost = (tries) => {
      if (!here()) return;
      if (tries > 20) { closeExt(); renderExtHead(true); return; }
      if (!el._msgs && !el.querySelector(".msg")) el.innerHTML = `<div class="thread-empty">${esc(tx("ext.retryingConn", "连不上那台电脑，正在重试…"))}</div>`;
      return Math.min(1000 * tries, 5000);
    };
    joinChatFeed(el, `/api/external/${encodeURIComponent(id)}/chat`, chat, ext.find((x) => x.id === id)?.binding);
  }
  $("#x-takeover").addEventListener("click", async () => {
    if (extCur?.startsWith("h:")) return continueHist(extCur.slice(2));
    const e = ext.find((x) => x.id === extCur), how = actsOf(e).takeover, c = how && extCmd(e);
    if (!how || c.hub === false) return;
    // "stop": something runs it, which the takeover ends first, so ask.
    const stop = how === "stop", app = e.app || tx("ext.otherTerm", "另一个终端");
    if (stop && !await askUser({ icon: "term", danger: true, title: tx("ext.takeoverConfirm", "接管「{name}」？", { name: extName(e) }),
      text: [tx("ext.takeoverNote", "会先结束 {app} 里的这个 {kind} 进程（相当于按 Ctrl-C），然后在 herdr 里用同一个会话继续。{app} 那边会回到命令行。", { app, kind: KIND_LABEL[e.kind] || e.kind })],
      ok: tx("ext.takeoverOk", "结束并接管") })) return;
    const b = $("#x-takeover");
    const prevLabel = b.textContent;
    b.disabled = true; b.textContent = stop ? tx("ext.takingOver", "接管中…") : tx("common.starting", "启动中…");
    try {
      const r = await sessionCommand(c, "takeover");
      noteLaunch(r, e.hub); // its pane is this conversation's at once, with the draft written here
      toast(stop ? tx("ext.takenOverToast", "已在 herdr 里接管") : tx("ext.continuedToast", "已在 herdr 里继续"));
      const k = sidOf(e); // every row of that conversation: its pane lists it now
      ext = ext.filter((x) => x.id !== e.id && !(k && sidOf(x) === k));
      renderExt();
      replaceHash("#/p/" + encodeURIComponent(r.pane_id));
      route();
    } catch (err) {
      toast(err.message, "attn");
      b.disabled = false;
    } finally { b.textContent = prevLabel; }
  });
