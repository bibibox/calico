  // ───────────────────────────── project pages (#/projects/<id>, #/projects/inbox)
  // GET /api/super/project-sessions: this hub's personal sessions (newest first) with the project each
  // belongs to, plus every bound directory's Git facts (roots) and recorded: the last facts of sessions a
  // project once had but can't list now (07h's Activity only), and archived, those put away by hand (07f lists them on
  // request, nothing else does). Its own scope, deeper than the status lists:
  // loaded with the project list on page entry, after a directory change is saved, on retry, and when the
  // session store lists a session the rows can't place or a launched row's native ID (projAsk); never polled. The hub's rows are never
  // written to: projUI.sessions shows each with what the session store lists live of it now (projLiveRows).
  // Calico's workers (worker: true) belong to no project: 喵小弟 lists them, so their rows and records stay
  // out of every project, uncategorized, count and tag here.
  // Each status as the status sidebar draws it (02's herd dots, their CSS): work in progress, confirm amber, done (unread)
  // blue, error red, read a hollow ring. Unknown ones get no dot.
  const PROJ_DOT = { work: "working", confirm: "blocked", error: "error", done: "unread-done", read: "read-done" };
  const PROJ_INBOX = "inbox", PROJ_STATUSES = Object.keys(PROJ_DOT);
  const PROJ_ST_TEXT = { work: ["projects.stWork", "进行中"], confirm: ["projects.stConfirm", "待确认"], error: ["projects.stError", "出错"], done: ["projects.stDone", "已完成"], read: ["projects.stRead", "已读"] };
  // Waiting and retrying share the work filter, but have their own indicator on a session row.
  const projWorkPhase = (st) => st === "waiting" || st === "retrying" ? st : undefined;
  function projDotHTML(st, a11y = ' aria-hidden="true"', sidebar = false) {
    const dot = PROJ_STATUSES.includes(st) ? PROJ_DOT[st] : projWorkPhase(st);
    const mark = sidebar && (dot === "working" || dot === "retrying") ? "<calico-purr></calico-purr>" : "";
    return dot ? `<span class="dot ${dot}"${a11y}>${mark}</span>` : "";
  }
  const PROJ_BACK_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14.5 6.5L9 12l5.5 5.5"/></svg>`;
  const PROJ_SEARCH_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6"/><path d="M20 20l-4.5-4.5"/></svg>`;
  const PROJ_FILTER_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 6.5h16M7 12h10M10 17.5h4"/></svg>`;
  const PROJ_MORE_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6" cy="12" r="1.5"/><circle cx="12" cy="12" r="1.5"/><circle cx="18" cy="12" r="1.5"/></svg>`;
  // Shared with session navigation (11a): kind is compared lowercased. A session started from a project
  // (07g) is listed by the conversation its launch named (sid) until its native session shows up, so pending
  // rows stay apart.
  const projSessKey = (s) => [String(s?.kind || "").toLowerCase(), s?.machine || "", s?.session || (s?.sid ? "sid:" + s.sid : "")].join("\n");
  const projLaunchBtn = () => `<button type="button" class="btn primary" data-proj-launch>＋ ${esc(tx("projects.launch", "新建会话"))}</button>`;
  const projKindName = (k) => (k && (typeof engineDisplayName === "function" ? engineDisplayName(k) : KIND_LABEL[k])) || k || "";
  // A row's title is its agent's own; the hub sends none until the agent gives one (as the sidebar's title()), and the
  // session store's newer one replaces it once listed there (projLiveRows).
  const projTitle = (s) => s?.title || tx("side.newSession", "新会话");
  // Sessions of the open page ("" = uncategorized), or null until they land.
  const projScope = () => {
    const id = projUI.at === PROJ_INBOX ? "" : projUI.at;
    return projUI.sessions ? projUI.sessions.filter((s) => (s.project || "") === id) : null;
  };
  function projStatusLabel(st) {
    const t = PROJ_ST_TEXT[st];
    return t ? tx(...t) : projWorkPhase(st) ? STATUS_LABEL[st] : String(st || "");
  }
  function projQueryReset() {
    projUI.q = "";
    projUI.kinds.clear();
    projUI.sts.clear();
    projUI.fOpen = false;
    projUI.limit = PROJ_PAGE;
    if (typeof paTabReset === "function") paTabReset();
  }

  // Router hook for #/projects[/<id>]. Inside the page the router returns early, so paint here.
  function projRoute(h) {
    let at = "";
    try { at = decodeURIComponent(h.slice("#/projects/".length)); } catch { at = ""; }
    if (at && at !== PROJ_INBOX && typeof loadProjectHome === "function") loadProjectHome();
    if (at === projUI.at) return;
    projUI.at = at;
    projUI.fresh = "";
    projQueryReset();
    if (view !== "projects") return projSideSync();
    projCloseSessionMenus();
    renderProjects();
    const body = $("#projects-body");
    if (body) body.scrollTop = 0;
  }

  // An answer whose talk times were still being read (pending) is asked again PROJ_PEND_WAIT later, at most
  // PROJ_PEND_MAX times in a row; an error, sign-out or any newer load stops that.
  const PROJ_PEND_WAIT = 3000, PROJ_PEND_MAX = 100;
  async function loadSessions() {
    // A first list learns the facts it was asked under, so what the store listed while it was on its way still asks (projAsk).
    const seq = ++projUI.sSeq, facts = projUI.sessions ? null : projUI.facts, sidebar = view !== "projects";
    clearTimeout(projUI.sTimer);
    projUI.sBusy = true;
    projUI.sDirty = false;
    try {
      const reply = await (sidebar
        ? api("/api/super/project-sessions?sidebar=1", { local: true, etagKey: "sidebar", listBase: projUI.sBase })
        : projApi("/api/super/project-sessions"));
      if (projUI.liveReady) await projUI.liveReady;
      if (seq !== projUI.sSeq) return;
      const r = reply?._notModified ? projUI.sBase : reply;
      projUI.sPend = r?.pending ? projUI.sPend + 1 : 0;
      if (projUI.sPend && projUI.sPend <= PROJ_PEND_MAX) projUI.sTimer = setTimeout(() => { if (seq === projUI.sSeq) loadSessions(); }, PROJ_PEND_WAIT);
      const keep = reply?._notModified && !projUI.sEdited && !projUI.sErr && !projUI.fresh && view !== "projects";
      if (sidebar && reply?.stream) commitSnapshotRestTicket("sidebar", getSnapshotRestTicket("sidebar", reply));
      projUI.sBase = sidebar ? r : null;
      projUI.sEdited = false;
      const own = (list) => (Array.isArray(list) ? list.filter((s) => s && typeof s === "object" && !s.worker) : []);
      if (!keep) projUI.sessions = own(r?.sessions);
      // A project created in another tab may still be missing even on a 304.
      if (projUI.list && !projUI.pBusy) {
        const ids = new Set(projUI.list.map((p) => p.id));
        if (projUI.sessions.some((s) => s.project && !ids.has(s.project))) loadProjects();
      }
      if (keep) {
        projUI.sBusy = false;
        return;
      }
      projAsk(facts || projUI.facts);
      if (facts && facts !== projUI.facts) projAsk(projUI.facts);
      projLiveRows();
      projUI.roots = Array.isArray(r?.roots) ? r.roots.filter(Boolean) : [];
      if (!sidebar || r?.recorded) projUI.recorded = own(r?.recorded);
      projUI.archived = own(r?.archived);
      projUI.sErr = "";
      // Route entry shares a request already in flight. If the sidebar response
      // lacks Activity records, paint its sessions now and ask for the full list.
      if (sidebar && view === "projects" && !r?.recorded) {
        projRepaint();
        return loadSessions();
      }
    } catch (err) {
      if (seq !== projUI.sSeq) return;
      projUI.sErr = err?.message || tx("projects.sessLoadFailed", "会话列表加载失败");
      if (projUI.sessions && view === "projects") toast(projUI.sErr, "attn");
    }
    projUI.sBusy = false;
    // The row started here (07g, fresh) is highlighted by the one paint it lands in; only search or
    // filters that would hide it are cleared.
    const fresh = view === "projects" && projUI.fresh ? (projScope() || []).find((s) => s.pane_id === projUI.fresh) : null;
    if (fresh && !projMatch([fresh]).some((g) => g.length)) projQueryReset();
    projRepaint();
    if (fresh) projUI.fresh = "";
  }

  // The index follows projUI.sessions: an array not made here is the hub's rows anew (a load), indexed under each
  // row's conversation (its sid as 01's sidOf knows it, as named, and the ids merged into it) and its native session,
  // with nothing live shown on it yet and its sessions to learn anew (projAsk).
  function projIndexed() {
    const rows = projUI.sessions;
    if (projUI.indexed === rows) return;
    const idx = rows && new Map();
    rows?.forEach((s, i) => {
      const sids = s.sid ? [sidOf(s), ...[s.sid, ...(s.sid_aliases || [])].map((x) => sidKey("", x))] : [];
      for (const k of [s.session && projSessKey(s), ...sids]) if (k && !idx.has(k)) idx.set(k, i);
    });
    Object.assign(projUI, { indexed: rows, idx, over: new Map(), seen: null });
  }
  // The index of o's listed row, -1 if none: o a listed row or the session store's (a pane, an outside session, an
  // ended record). By its conversation first (01's sidOf, or its sid as named), else kind + machine + full session;
  // never a linked hub's.
  function projAt(o) {
    projIndexed();
    if (!projUI.idx || !o || o.hub) return -1;
    for (const k of [o.sid && sidOf(o), o.sid && sidKey("", o.sid), o.session && projSessKey(o)]) {
      if (k && projUI.idx.has(k)) return projUI.idx.get(k);
    }
    return -1;
  }
  // o's listed row as shown now, else null (a click follows it, 11a).
  const projRowOf = (o) => { const i = projAt(o); return i < 0 ? null : projUI.sessions[i]; };

  // What the session store lists live of the rows (facts from 11a's projLive: { o, st, phase, name, duty, t, sig }, ready
  // once its state and outside lists landed), on the rows: each one a fact names (the first, projAt) shows its
  // status, and the last title it had there since the rows landed (an untitled one never blanks it); once it leaves,
  // the hub's status again. A changed row is a new object in a new projUI.sessions, the others stay as they were;
  // over keeps the hub's row under each one shown otherwise. projDuty splits them for 07f's tree as 上班喵 / 下班喵
  // do: on maps each one on duty (by its row's projSessKey) to its native row, off each one off duty to when it last
  // worked; sig what that grouping reads. Walks the facts only, never the rows. Returns the projects ("" uncategorized)
  // whose rows changed and whether the grouping moved.
  let projDuty = { on: new Map(), off: new Map(), ready: false, sig: "" };
  function projLiveRows(ready = projDuty.ready) {
    projIndexed();
    const rows = projUI.sessions, over = projUI.over, now = new Map(), on = new Map(), off = new Map(), hit = new Set();
    let sig = "", next = null;
    for (const x of rows ? projUI.facts : []) {
      const i = projAt(x.o);
      if (i < 0 || now.has(i)) continue;
      const k = projSessKey(rows[i]);
      now.set(i, x);
      if (x.duty) on.set(k, x.o); else off.set(k, x.t);
      sig += k + "\t" + x.sig + "\n";
    }
    const moved = ready !== projDuty.ready || sig !== projDuty.sig;
    projDuty = { on, off, ready, sig };
    for (const i of new Set([...over.keys(), ...now.keys()])) {
      const was = over.get(i), base = was?.base || rows[i], x = now.get(i), name = x?.name || was?.name || "";
      const status = x ? x.st : base.status, phase = x?.phase, title = name || base.title;
      if (x || name) over.set(i, { base, name }); else over.delete(i);
      if (rows[i].status === status && rows[i].phase === phase && rows[i].title === title) continue;
      (next ||= rows.slice())[i] = !phase && status === base.status && title === base.title ? base : { ...base, status, phase, title };
      hit.add(base.project || "");
    }
    if (next) projUI.sessions = projUI.indexed = next;
    return { hit, moved };
  }
  // 11a's projLive, each time the session store's selection is projected (and once a read marks a pane seen): the facts
  // land (a session the rows can't place asks first, projAsk), the rows show them; then the tree when its rows or
  // grouping moved, the open page's list (focus kept) or 07h's live part (follow-ups, activity) when its own rows
  // changed. Nothing loads, opens or is marked seen.
  function projLiveSet(facts, ready, redraw = false) {
    projUI.facts = facts;
    projAsk(facts);
    const { hit, moved } = projLiveRows(ready);
    if (!hit.size && !moved && !redraw) return;
    if (typeof projSideDraw === "function") projSideDraw();
    if (!hit.size) return;
    if (typeof syncReplyReference === "function") syncReplyReference();
    if (view === "projects" && projUI.at && hit.has(projUI.at === PROJ_INBOX ? "" : projUI.at)) {
      const box = $("#proj-sbody"), a = document.activeElement;
      if (box) {
        const f = box.contains?.(a) ? ["data-proj-s", "data-proj-menu", "data-proj-kind", "data-proj-st", "data-proj-clear", "data-proj-page"].find((n) => a.hasAttribute?.(n)) : "";
        projSessPaint(f ? [f, a.getAttribute(f)] : null);
      } else if (typeof paPaint === "function" && ($(".pa-activity") || $(".pa-follow"))) paPaint();
    }
  }
  // A native session the store lists that no row has yet (a new one, or the first native ID of a row its launch filed
  // by sid, 07g) asks the hub again; with the tree shown so does a listed one's status change (its talk time moved),
  // which by status only marks sDirty for the tree's next entry (projSideEnter). Each index learns its first pass
  // without asking (a first load's from the facts it was asked under, loadSessions), so only what changed after asks;
  // one session counts once a pass, so two rows of it never flap. Asks within PROJ_ASK_WAIT go as one load, which a
  // load begun after the last of them covers (projAskAt: the sSeq that one was seen under).
  const PROJ_ASK_WAIT = 1500;
  let projAskAt = -1;
  function projAsk(facts) {
    projIndexed();
    if (!projUI.idx) return;
    const seed = !projUI.seen, seen = projUI.seen ||= new Map(), once = new Set(), tree = $("#proj-side-tree")?.hidden === false;
    let ask = false;
    for (const { o } of facts) {
      const k = o.session && projSessKey(o);
      if (!k || once.has(k)) continue;
      once.add(k);
      const st = String(o.status || ""), was = seen.get(k);
      seen.set(k, st);
      if (seed || was === st) continue;
      if (was === undefined) ask ||= !projRowOf(o)?.session;
      else if (projAt(o) >= 0) { if (tree) ask = true; else projUI.sDirty = true; }
    }
    if (!ask) return;
    if (projAskAt < 0) {
      setTimeout(() => {
        const at = projAskAt;
        projAskAt = -1;
        if (projUI.idx && at === projUI.sSeq) loadSessions();
      }, PROJ_ASK_WAIT);
    }
    projAskAt = projUI.sSeq;
  }

  // A native row (pane, external, ended record) → its project id ("" uncategorized), undefined when not listed.
  const projOf = (o) => { const s = projRowOf(o); return s ? s.project || "" : undefined; };
  // A status row's small tag: the name of the project it belongs to, else "" (uncategorized, or not listed).
  function projTagOf(o) {
    const id = projOf(o);
    return id ? projUI.list?.find((p) => p.id === id)?.name || "" : "";
  }
  // Sidebar (07f) switch to the tree, or its retry: share what the page has; ask only for a list that
  // is missing or failed and not already in flight, or for sessions whose status changed by status
  // (sDirty, 11a): that reload clears the mark, so it runs once, and drops a GET that may predate it.
  function projSideEnter() {
    if ((!projUI.list || projUI.err) && !projUI.pBusy) loadProjects();
    if (projUI.sDirty || ((!projUI.sessions || projUI.sErr) && !projUI.sBusy)) loadSessions();
  }
  // Signed in (20, not awaited): with the tree shown both lists; by status the light project list
  // first and the attribution only when there are projects to tag with.
  async function projSideBoot() {
    if ($("#proj-side-tree")?.hidden === false) return projSideEnter();
    const gen = projUI.gen;
    if (!projUI.list && !projUI.pBusy) await loadProjects();
    if (gen === projUI.gen && projUI.list?.length) projSideEnter();
  }

  // After a manual move (project: id, "" = uncategorized) or a restore (project: null → automatic): the row is
  // replaced (the hub's under a live one too), keeping the live status, phase and title.
  function projSessionChanged(s, project, manual) {
    const i = projAt(s);
    if (i < 0) return;
    projUI.sEdited = true;
    const rows = projUI.sessions, was = projUI.over.get(i), base = was?.base || rows[i], k = projSessKey(base);
    const auto = project === null || project === undefined;
    const owner = { project: auto ? base.automatic || "" : String(project), manual: auto ? false : manual !== false };
    if (was) was.base = { ...base, ...owner };
    const next = rows.slice();
    next[i] = { ...rows[i], ...owner };
    projUI.sessions = projUI.indexed = next;
    // Its recorded rows (07h) are older facts wherever it went now. A GET still in flight may predate this
    // change: ask again (an older answer is dropped). The open page's outputs (07k) follow it too.
    projUI.recorded = projUI.recorded.filter((y) => projSessKey(y) !== k);
    if (projUI.sBusy) loadSessions();
    if (typeof projOutputsMoved === "function") projOutputsMoved();
    projRepaint();
  }

  // o was archived or restored (11a): it leaves the list it was in at once, and shows in the other with the hub's answer.
  function projSessionArchived(o) {
    if (!projUI.sessions) return;
    projUI.sEdited = true;
    const k = projSessKey(o), row = projRowOf(o);
    if (row) projUI.sessions = projUI.sessions.filter((s) => s !== row);
    projUI.archived = projUI.archived.filter((s) => projSessKey(s) !== k);
    loadSessions();
    projRepaint();
  }

  // 11a's lists landed: a session of this Hub's they have archived, or not, otherwise than the rows here (the Hub brought
  // it back, another page's choice) asks for these anew.
  function projArchiveCheck(list) {
    if (!projUI.sessions) return;
    const away = new Set(projUI.archived.map(projSessKey));
    if (list.some((x) => x?.session && !x.hub && (x.archived ? projAt(x) >= 0 : away.has(projSessKey(x))))) loadSessions();
  }

  // What a search word may hit: the title, agent, session ID, directory, branch or computer (ms: projMachines()).
  // Also the sidebar's full list (07f).
  function projHay(s, ms) {
    return [projTitle(s), s.kind, projKindName(s.kind), s.session, s.cwd, s.branch, s.machine, projMachineOf(ms, s.machine || "").name].join("\n").toLowerCase();
  }
  // Filtered sessions as [today, yesterday, earlier], each keeping the hub's order. Every search word must hit projHay.
  function projMatch(all) {
    const words = projUI.q.trim().toLowerCase().split(/\s+/).filter(Boolean), ms = projMachines();
    const now = new Date(), d0 = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
    const d1 = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1).getTime(), out = [[], [], []];
    for (const s of all) {
      if (projUI.kinds.size && !projUI.kinds.has(s.kind || "")) continue;
      if (projUI.sts.size && !projUI.sts.has(s.status || "")) continue;
      if (words.length) {
        const hay = projHay(s, ms);
        if (!words.every((w) => hay.includes(w))) continue;
      }
      const t = Date.parse(s.updated || "");
      out[t >= d0 ? 0 : t >= d1 ? 1 : 2].push(s);
    }
    return out;
  }
  function projWhen(t, day) {
    if (!Number.isFinite(t)) return "";
    const d = new Date(t), p2 = (n) => String(n).padStart(2, "0");
    if (day < 2) return p2(d.getHours()) + ":" + p2(d.getMinutes());
    return (d.getFullYear() === new Date().getFullYear() ? "" : d.getFullYear() + "/") + (d.getMonth() + 1) + "/" + d.getDate();
  }
  // The row and More button use its current index in projUI.rows.
  const PROJ_ROW_AT = ["data-proj-s", "data-proj-menu"], PROJ_ROW_IX = / data-proj-(?:s|menu)="\d+"/g;
  function projSessRowHTML(s, i, day, ms) {
    const title = projTitle(s), st = s.status || "", t = Date.parse(s.updated || ""), more = tx("projects.more", "更多操作");
    const where = [s.cwd || "", s.machine ? projMachineOf(ms, s.machine).name : ""].filter(Boolean).join(" · ");
    const isNew = s.pane_id && s.pane_id === projUI.fresh;
    return `<li class="proj-srow${isNew ? " is-new" : ""}"><button type="button" class="proj-sopen" data-proj-s="${i}">`
      + `<span class="proj-sg" title="${esc(projKindName(s.kind))}">${engineGlyph(s.kind || "")}</span>`
      + `<span class="proj-sm"><b title="${esc(title)}">${esc(title)}</b><small>`
      + (s.branch ? `<span class="proj-sbr">${PROJ_BRANCH_SVG}<span>${esc(projBranch(s))}</span></span>` : "")
      + `<span class="proj-swhere" title="${esc(where)}">${esc(where)}</span></small></span>`
      + (s.manual ? `<span class="proj-tag" title="${esc(tx("projects.manualTip", "手动调整过归属"))}">${esc(tx("projects.manual", "手动"))}</span>` : "")
      + `<span class="proj-sst" data-proj-status="${esc(st)}">${projDotHTML(st)}${esc(projStatusLabel(st))}</span>`
      + `<time class="proj-stime" datetime="${esc(s.updated || "")}"${Number.isFinite(t) ? ` title="${esc(new Date(t).toLocaleString())}"` : ""}>${esc(projWhen(t, day))}</time></button>`
      + `<button type="button" class="icon-btn proj-smore" data-proj-menu="${i}"${s.session ? "" : " disabled"} aria-haspopup="menu" title="${esc(more)}" aria-label="${esc(more + " · " + title)}">${PROJ_MORE_SVG}</button></li>`;
  }
  function projFilterHTML(all, nf) {
    const kinds = [...new Set([...all.map((s) => s.kind || ""), ...projUI.kinds])].filter(Boolean).sort();
    const chip = (key, v, label, icon) => {
      const on = (key === "kind" ? projUI.kinds : projUI.sts).has(v);
      return `<button type="button" class="proj-chip${on ? " is-on" : ""}" data-proj-${key}="${esc(v)}" aria-pressed="${on}">${icon}<span>${esc(label)}</span></button>`;
    };
    const agents = kinds.map((k) => chip("kind", k, projKindName(k), `<span class="proj-sg">${engineGlyph(k)}</span>`)).join("");
    return `<div class="proj-filter">`
      + `<div class="proj-frow"><span>${esc(tx("projects.fAgent", "Agent"))}</span><div>${agents || `<small>${esc(tx("projects.fNone", "暂无"))}</small>`}</div></div>`
      + `<div class="proj-frow"><span>${esc(tx("projects.fStatus", "状态"))}</span><div>${PROJ_STATUSES.map((st) => chip("st", st, projStatusLabel(st), projDotHTML(st))).join("")}</div></div>`
      + `<div class="proj-fend"><button type="button" class="btn small" data-proj-clear${nf ? "" : " disabled"}>${esc(tx("projects.fClear", "清空"))}</button></div></div>`;
  }
  // The list column under the search bar as keyed parts (top): filters (when open), then the rows by day in batches of
  // PROJ_PAGE, each day a title and its list (days: that list's keyed rows); sets projUI.rows.
  function projSessBody(all) {
    const nf = projUI.kinds.size + projUI.sts.size, q = projUI.q.trim();
    const top = projUI.fOpen ? [["_f", projFilterHTML(all || [], nf)]] : [], days = [];
    if (!all) {
      projUI.rows = [];
      top.push(["_e", projUI.sErr
        ? `<div class="proj-sempty" role="alert"><p>${esc(projUI.sErr)}</p><button type="button" class="btn small" data-proj-sretry>${esc(tx("projects.retry", "重试"))}</button></div>`
        : `<p class="proj-sempty" role="status">${esc(tx("projects.sessLoading", "正在加载会话…"))}</p>`]);
      return { top, days };
    }
    const groups = projMatch(all), rows = projUI.rows = groups.flat();
    if (!rows.length) {
      top.push(["_e", `<div class="proj-sempty">` + (q || nf
        ? `<p>${esc(tx("projects.noMatch", "没有匹配的会话"))}</p><button type="button" class="btn small" data-proj-clear="all">${esc(tx("projects.clearAll", "清除搜索和筛选"))}</button>`
        : `<p>${esc(projUI.at === PROJ_INBOX ? tx("projects.inboxNone", "没有未归类的会话") : tx("projects.sessNone", "还没有会话"))}</p>${projLaunchBtn()}`) + `</div>`]);
      return { top, days };
    }
    const ms = projMachines(), names = [tx("projects.today", "今天"), tx("projects.yesterday", "昨天"), tx("projects.earlier", "更早")];
    if (q || nf) top.push(["_c", `<p class="proj-found" role="status">${esc(tx("projects.found", "找到 {n} 个会话", { n: rows.length }))}</p>`]);
    let i = 0;
    groups.forEach((g, day) => {
      const n = Math.min(g.length, projUI.limit - i);
      if (n <= 0) return;
      top.push(["_d" + day, `<h3 class="proj-day">${esc(names[day])}</h3>`], ["_u" + day, `<ul class="proj-srows"></ul>`]);
      days.push(g.slice(0, n).map((s) => {
        const html = projSessRowHTML(s, i++, day, ms);
        return [projSessKey(s), html, html.replace(PROJ_ROW_IX, "")];
      }));
    });
    if (rows.length > i) top.push(["_m", `<button type="button" class="btn small proj-more-rows" data-proj-page>${esc(tx("projects.showMore", "查看更多（还有 {n} 个）", { n: rows.length - i }))}</button>`]);
    return { top, days };
  }
  // A real project's directories with Git facts from the same answer (no per-directory asks), else the way to add one.
  function projDirsHTML(p) {
    const dirs = p.directories || [], ms = projMachines();
    const info = new Map(projUI.roots.filter((r) => r.project === p.id).map((r) => [projDirKey(r.machine, r.path), r]));
    const lost = projUI.sErr || (projUI.sessions && !projUI.sBusy) ? { status: "error" } : null;
    const rows = dirs.map((d, i) => {
      const k = projDirKey(d.machine, d.path);
      const x = projDirParts(d, info.get(k) || lost, projMachineOf(ms, d.machine || ""), projUI.rootOpen.has(k), `data-proj-root="${i}"`, false);
      return `<li class="proj-dir is-ro">${x.info}${x.kind}${x.wts}</li>`;
    }).join("");
    return rows ? `<ul class="proj-dir-list">${rows}</ul>`
      : `<p>${esc(tx("projects.dirsNone", "还没有关联工作目录"))}</p><button type="button" class="btn small" data-proj-edit="${esc(p.id)}">${esc(tx("projects.sideDirAdd", "添加工作目录"))}</button>`;
  }
  // Right column of the session list: what uncategorized is, or a project's directories (without 07h's home).
  function projSideHTML(p) {
    if (!p) {
      return `<aside class="proj-side"><h2>${esc(tx("projects.inboxAbout", "关于未归类"))}</h2>`
        + `<p>${esc(tx("projects.inboxHelp1", "工作目录不在任何项目里的会话会出现在这里。"))}</p>`
        + `<p>${esc(tx("projects.inboxHelp2", "给项目添加工作目录后，相关会话会自动归入；也可以用「更多」把会话移到某个项目。"))}</p></aside>`;
    }
    return `<aside class="proj-side"><h2>${esc(tx("projects.sideDirs", "工作目录"))}<span class="proj-count">${(p.directories || []).length}</span></h2>${projDirsHTML(p)}</aside>`;
  }
  function projDetailHTML() {
    const inbox = projUI.at === PROJ_INBOX, list = projUI.list;
    const p = inbox ? null : (list || []).find((x) => x.id === projUI.at);
    const back = `<a class="proj-back" href="#/projects">${PROJ_BACK_SVG}<span>${esc(tx("projects.back", "全部项目"))}</span></a>`;
    if (!inbox && !p) {
      return `<div class="proj-page proj-detail">${back}` + (list ? `<div class="proj-empty"><b>${esc(tx("projects.errGone", "这个项目已不存在"))}</b></div>`
        : projUI.err ? `<div class="proj-empty" role="alert"><p>${esc(projUI.err)}</p><button type="button" class="btn" data-proj-retry>${esc(tx("projects.retry", "重试"))}</button></div>`
        : `<p class="proj-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`) + `</div>`;
    }
    const all = projScope();
    // A real project's home: its colored folder, name and actions over 07h's tabs (overview, resources, activity).
    const home = !inbox && typeof paDetail === "function" ? paDetail(p, all) : null;
    if (home) {
      return `<div class="proj-page proj-detail proj-home">${back}<header class="topline"><div class="lineup">`
        + `${projIco(p)}<h1 title="${esc(p.name)}">${esc(p.name)}</h1></div>`
        + `<div class="actions"><button type="button" class="btn" data-proj-edit="${esc(p.id)}">${esc(tx("projects.sideSettings", "项目设置"))}</button>${projLaunchBtn()}</div></header>`
        + home.tabs + home.body + `</div>`;
    }
    // Without what projSessPaint keeps: the list, the filter button's state; renderProjects sets the search's text.
    const ph = tx("projects.searchPh", "搜索会话");
    const name = inbox ? tx("projects.inbox", "未归类") : p.name;
    return `<div class="proj-page proj-detail">${back}<header class="proj-dhead"><div class="proj-head-l"><h1>${esc(name)}</h1>`
      + (p?.description ? `<p class="proj-sub">${esc(p.description)}</p>` : "") + `</div>`
      + `<div class="proj-actions">${inbox ? "" : `<button type="button" class="btn" data-proj-edit="${esc(p.id)}">${esc(tx("projects.edit", "编辑项目"))}</button>`}${projLaunchBtn()}</div></header>`
      + `<div class="proj-cols"><section class="proj-sess"><div class="proj-sbar"><h2>${esc(tx("projects.sessions", "会话"))}<span class="proj-count">${all ? all.length : ""}</span></h2>`
      + `<label class="proj-search">${PROJ_SEARCH_SVG}<input id="proj-q" type="search" placeholder="${esc(ph)}" aria-label="${esc(ph)}" autocomplete="off" spellcheck="false"></label>`
      + `<button type="button" id="proj-fbtn" class="btn small proj-fbtn" data-proj-filter aria-expanded="false" aria-controls="proj-sbody">`
      + `${PROJ_FILTER_SVG}<span>${esc(tx("projects.filter", "筛选"))}</span><b></b></button></div>`
      + `<div id="proj-sbody" class="proj-sbody"></div></section>${projSideHTML(p)}</div></div>`;
  }
  // Paints the list column by key (07d projPatch; the search box keeps focus and IME state): an unchanged row keeps
  // its node, each row's controls take its place in projUI.rows. The focused row control (by its session), else
  // focus = [attr, value], gets the keyboard back once its node was rewritten.
  function projSessPaint(focus) {
    const box = $("#proj-sbody");
    if (!box) return;
    const a = document.activeElement, at = box.contains?.(a) && PROJ_ROW_AT.find((n) => a.hasAttribute?.(n)), ix = at ? +a.getAttribute(at) : -1, was = projUI.rows[ix];
    const { top, days } = projSessBody(projScope());
    projPatch(box, top);
    const lists = box.querySelectorAll?.(".proj-srows") || [];
    days.forEach((rows, i) => projPatch(lists[i], rows));
    let i = 0;
    for (const ul of lists) {
      for (const li of ul.children) {
        const v = String(i++), [o, m] = li.children;
        if (o.getAttribute(PROJ_ROW_AT[0]) !== v) [o, m].forEach((b, j) => b.setAttribute(PROJ_ROW_AT[j], v));
      }
    }
    const f = $("#proj-fbtn"), n = projUI.kinds.size + projUI.sts.size;
    if (f) {
      f.setAttribute("aria-expanded", String(projUI.fOpen));
      f.classList?.toggle("is-on", n > 0);
      const b = f.querySelector?.("b");
      if (b) b.textContent = n || "";
    }
    if (document.activeElement === a) return;
    // Its row gone (archived, moved away): the one now in its place.
    const k = was && projSessKey(was), now = k ? projUI.rows.findIndex((s) => projSessKey(s) === k) : -1;
    const to = k ? [at, String(now < 0 ? Math.min(ix, projUI.rows.length - 1) : now)] : focus;
    if (to) [...(box.querySelectorAll?.(`[${to[0]}]`) || [])].find((el) => el.getAttribute(to[0]) === to[1])?.focus?.();
  }
  // Clicks on the project page; false leaves the rest (create / edit / retry) to 07d.
  function projPageClick(e) {
    const b = e.target?.closest?.("[data-proj-s], [data-proj-menu], [data-proj-filter], [data-proj-kind], [data-proj-st], [data-proj-clear], [data-proj-page], [data-proj-root], [data-proj-sretry], [data-proj-launch]");
    const d = b?.dataset;
    if (!d) return false;
    const toggle = (set, v) => set[set.has(v) ? "delete" : "add"](v);
    if (d.projS !== undefined) { const s = projUI.rows[+d.projS]; if (s) projEnterSession(s); }
    // A session still waiting for its native ID keeps its project (07g filed it) until it has one.
    else if (d.projMenu !== undefined) { const s = projUI.rows[+d.projMenu]; if (s?.session) projChooseOwner(s, b); }
    else if (d.projLaunch !== undefined) { if (typeof projLaunchOpen === "function") projLaunchOpen(b); }
    else if (d.projFilter !== undefined) { projUI.fOpen = !projUI.fOpen; projSessPaint(); }
    else if (d.projKind !== undefined || d.projSt !== undefined) {
      const kind = d.projKind !== undefined;
      toggle(kind ? projUI.kinds : projUI.sts, kind ? d.projKind : d.projSt);
      projUI.limit = PROJ_PAGE;
      projSessPaint(kind ? ["data-proj-kind", d.projKind] : ["data-proj-st", d.projSt]);
    } else if (d.projClear !== undefined) {
      const all = d.projClear === "all", q = $("#proj-q");
      projUI.kinds.clear();
      projUI.sts.clear();
      projUI.limit = PROJ_PAGE;
      if (all) { projUI.q = ""; if (q) q.value = ""; }
      projSessPaint();
      (all ? q : $("#proj-fbtn"))?.focus?.();
    } else if (d.projPage !== undefined) {
      const from = projUI.limit;
      projUI.limit += PROJ_PAGE;
      projSessPaint(["data-proj-s", String(from)]);
    } else if (d.projRoot !== undefined) {
      const dir = (projUI.list || []).find((x) => x.id === projUI.at)?.directories?.[+d.projRoot];
      if (dir) {
        toggle(projUI.rootOpen, projDirKey(dir.machine, dir.path));
        renderProjects();
        $("#projects-body")?.querySelector?.(`[data-proj-root="${+d.projRoot}"]`)?.focus?.();
      }
    } else if (d.projSretry !== undefined) {
      projUI.sErr = "";
      loadSessions();
      renderProjects();
    } else return false;
    return true;
  }
  // Search runs over every session of the page on each keystroke; only the list repaints.
  $("#projects-body")?.addEventListener("input", (e) => {
    if (e.target?.id !== "proj-q") return;
    projUI.q = e.target.value || "";
    projUI.limit = PROJ_PAGE;
    projSessPaint();
  });
