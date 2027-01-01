  // ───────────────────────────── sessions: every Hub's lists
  // The page shows sessions from projections: localState (this Hub's state), state (with each linked Hub's), ext and
  // hist (outside herdr, ended; every Hub's). They are made of one record per Hub and scope (state, ext, hist): this
  // Hub's in localSessions, a linked Hub's in its remote entry (01's connectHub, 11a's loadHubList). A record keeps the
  // Hub's last word as it came (fact); this Hub's carries its version (stream, revision), which lands only from the
  // network and together with its ETag. What the page does on its own (a read, a close, a takeover, a cached copy)
  // changes the projections alone, never a fact a delta builds on, until the Hub's next word.
  let state = { ok: false, agents: [], shells: [] };
  let localState = state; // this Hub's own; state adds the linked Hubs'
  let ext = [], hist = [];
  // Side chats' rows: their source's panel alone shows them (12e), no list of the page; a side chat's own page keeps them.
  const isSideRow = (r) => !SIDE_PAGE && !!r?.forked_from?.side;
  const sideRows = { agents: [], hist: [], started: new Map() }; // started: by sid, one's row as its launch told it, till the state lists it
  const newSessionScope = () => ({ fact: null, trusted: null, stream: "", revision: 0 });
  const localSessions = { state: newSessionScope(), ext: newSessionScope(), hist: newSessionScope() };
  const isSessionRevision = (v) => Number.isSafeInteger(v) && v > 0;
  const isVersionedSessions = (d) => !!d && typeof d === "object" && typeof d.stream === "string" && !!d.stream && isSessionRevision(d.revision);
  const isSessionId = (v) => typeof v === "string" && !!v;
  // Live sessions share a route, chat stream and composer. For a run without a terminal, only the page's
  // projection uses its id in the old pane_id slot. The Hub's facts and command targets keep the two distinct.
  function liveSessionId(a) {
    return a?.backend ? a.id : a?.pane_id;
  }
  function liveSessionView(a) {
    return a?.backend && !a.pane_id && a.id ? { ...a, pane_id: a.id } : a;
  }
  // This Hub's full state as its Go writes it: versioned, saying whether it holds (ok), each agent on its own route.
  function isWholeSessionState(d) {
    if (!isVersionedSessions(d) || typeof d.ok !== "boolean" || !Array.isArray(d.agents)) return false;
    const ids = new Set();
    for (const a of d.agents) {
      const id = liveSessionId(a);
      if (!isSessionId(id) || ids.has(id)) return false;
      ids.add(id);
    }
    return true;
  }

  // A full list from the network may replace this Hub's: versioned, of a transport still current (a frame of the open
  // stream; a REST answer no newer frame, answer or sign-in overtook) and, on the same stream, not older than the one
  // landed. Another stream (the Hub or its broadcaster started anew) comes whole.
  function sessionSnapshotFresh(kind, scope, d, meta) {
    if (!isVersionedSessions(d)) return false;
    if (meta.source === "sse") {
      if (meta.sseConnId !== snapshotActiveSseConnId) return false;
    } else if (!isSnapshotRestTicketFresh(kind, meta.ticket)) return false;
    return d.stream !== scope.stream || d.revision >= scope.revision;
  }
  // The caller commits its channel (ETag, request order) in the same turn.
  function landSessionFact(scope, fact) {
    scope.fact = fact;
    scope.stream = fact.stream;
    scope.revision = fact.revision;
    if (fact.ok !== false) scope.trusted = fact;
  }
  // A sidebar patch names the request's exact base. Each changed array is its
  // new order: whole rows and [start, count] runs of unchanged rows. Never
  // patch what the page is showing (live overlays, local moves, linked Hubs).
  function applyListDelta(kind, base, d) {
    if (!isVersionedSessions(base) || !isVersionedSessions(d) || d.stream !== base.stream || d.base !== base.revision
      || d.revision !== d.base + 1 || !d.patch || typeof d.patch !== "object" || Array.isArray(d.patch)) return null;
    const next = { ...base, revision: d.revision };
    for (const [field, value] of Object.entries(d.patch)) {
      if (!Object.hasOwn(base, field) || field === "stream" || field === "revision") return null;
      const old = base[field];
      if (!Array.isArray(old)) {
        next[field] = value;
        continue;
      }
      if (!Array.isArray(value)) return null;
      const rows = [], used = new Uint8Array(old.length);
      for (const part of value) {
        if (!Array.isArray(part)) {
          if (!part || typeof part !== "object" || (kind !== "sidebar" && !isSessionId(part.id))) return null;
          rows.push(part);
          continue;
        }
        const [start, count] = part;
        if (part.length !== 2 || !Number.isInteger(start) || !Number.isInteger(count) || start < 0 || count < 1 || start + count > old.length) return null;
        for (let i = start; i < start + count; i++) {
          if (used[i]) return null;
          used[i] = 1;
          rows.push(old[i]);
        }
      }
      next[field] = rows;
    }
    return next;
  }
  // This Hub's ext or hist from its GET: lands with its version and ETag, or not at all (failed, a row of no id).
  function receiveSessionList(field, d) {
    const kind = field === "ext" ? "external" : "history", scope = localSessions[field];
    const ticket = getSnapshotRestTicket(kind, d);
    if (!ticket || d.ok === false || !Array.isArray(d.sessions) || !d.sessions.every((e) => isSessionId(e?.id))
      || !sessionSnapshotFresh(kind, scope, d, { ticket })) return false;
    landSessionFact(scope, d);
    commitSnapshotRestTicket(kind, ticket);
    return true;
  }
  // A state_delta onto this Hub's state, as the full state it makes: only onto the very version it names (stream and
  // base) of a list that held, forward, holding still (meta ok: true), each pane named once, its members and order
  // whole; null for any other, which then reloads in full.
  function applySessionDelta(scope, d) {
    const f = scope.fact;
    if (!f || f.ok === false || !d || d.stream !== scope.stream || d.base !== scope.revision || !isSessionRevision(d.revision)
      || d.revision <= d.base || !Array.isArray(d.upsert) || !Array.isArray(d.remove) || !Array.isArray(d.order)
      || !d.meta || typeof d.meta !== "object" || Array.isArray(d.meta) || d.meta.ok !== true) return null;
    const rows = new Map(f.agents.map((a) => [liveSessionId(a), a])), named = new Set();
    for (const id of d.remove) {
      if (!rows.delete(id)) return null;
      named.add(id);
    }
    for (const a of d.upsert) {
      const id = liveSessionId(a);
      if (!isSessionId(id) || named.has(id)) return null;
      named.add(id);
      rows.set(id, a);
    }
    if (d.order.length !== rows.size || new Set(d.order).size !== d.order.length) return null;
    const agents = d.order.map((id) => rows.get(id));
    return agents.includes(undefined) ? null : { ...d.meta, agents, stream: d.stream, revision: d.revision };
  }
  // ok: false says the terminal list failed. Keep its last members for reading only. The Hub still lists
  // its own terminal-free sessions in full, including their actions.
  function stateWithLastPanes(f, trusted) {
    if (f.ok !== false) return f;
    const kept = (a) => ({ ...a, stale: true, actions: a.actions?.read ? { read: true } : null });
    const panes = (trusted?.agents || []).filter((a) => !a.backend).map(kept);
    return { ...f, agents: panes.concat(f.agents.filter((a) => a.backend)), shells: (trusted?.shells || []).map(kept) };
  }
  // This Hub's state as shown. Its agents are the page's own copies, one per row the Hub sent: what a read marks on one
  // stays off the fact, and on the row until the Hub says anew of it.
  const shownSessionRows = new WeakMap();
  function shownSessionRow(a) {
    let s = shownSessionRows.get(a);
    if (!s) shownSessionRows.set(a, (s = { ...a, pane_id: liveSessionId(a) }));
    return s;
  }
  function localStateView(scope) {
    const f = stateWithLastPanes(scope.fact, scope.trusted);
    return { ...f, agents: f.agents.map(shownSessionRow) };
  }

  // A linked Hub's ext or hist: its rows as its list gave them (ids tagged), whether they went stale (its list failing,
  // the Hub away) and the one request that may still land on them (load). Its entry's ext or hist shows them, with
  // their actions.
  function hubList(r, field) {
    const lists = r.lists || (r.lists = {});
    return lists[field] || (lists[field] = { rows: r[field] || [], stale: false, load: null });
  }
  // What a list still waits for lands nowhere: cancelled, its place free for the next request.
  function dropHubLoad(l) {
    l.load?.ctl.abort();
    l.load = null;
  }
  // ext or hist as shown: this Hub's rows, then each linked Hub's in hubs' order, each row on its own Hub. A linked
  // Hub's rows get their actions here (peerActions): stale ones reading only, an ended one by this Hub's peer_resume.
  function composeSessionRows(field) {
    const resume = localSessions.hist.fact?.peer_resume || null, own = localSessions[field].fact?.sessions || [];
    if (field === "hist") sideRows.hist = own.filter(isSideRow);
    return own.concat(...hubs.map((h) => {
      const r = remote.get(h.key);
      if (!r) return [];
      const l = hubList(r, field);
      return (r[field] = l.rows.map((e) => ({ ...e, actions: peerActions(field, l.stale ? { ...e, stale: true } : e, resume) })));
    })).filter((e) => !isSideRow(e));
  }
  // Signed out, or another account: no list stays, nor any link to another Hub, nor what the lists showed, timed or
  // taught (11a's resetSessionListViews); what is still on its way lands nowhere (its sign-in or its entry gone).
  function resetSessionStore() {
    for (const [k, r] of remote) releaseHub(k, r);
    hubs = [];
    for (const scope of Object.values(localSessions)) Object.assign(scope, newSessionScope());
    localState = state = { ok: false, agents: [], shells: [] };
    ext = [];
    hist = [];
    resetSessionListViews();
  }
