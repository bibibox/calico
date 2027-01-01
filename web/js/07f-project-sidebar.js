  // Pins stay above the query, which scopes counts and the ordinary session list. Project
  // pages have their own search, route and drafts. Keep the search field and
  // unchanged rows mounted across state frames (including during IME input).
  const PROJ_SIDE_CUT = 80, PROJ_SIDE_PAGE = 60;
  const projSideIds = store.get("projSideOpen", null);
  const projSide = {
    grouped: store.get("projSideMode", "project") !== "status",
    open: Array.isArray(projSideIds) ? new Set(projSideIds.map(String)) : null,
    off: new Set(), folded: new Set(), limits: new Map(), scope: null, scoped: new Map(),
    pend: null, cur: "", pins: [], pinGo: new Map(), flights: new Map(), edge: null, extras: [], ended: [], counts: {}, entries: new Map(),
    pop: $("#proj-side-menu"), menu: null, shut: null,
  };
  const projSideHash = (id) => "#/projects/" + encodeURIComponent(id);
  const projSideCut = (t) => { const c = [...t]; return c.length > PROJ_SIDE_CUT ? c.slice(0, PROJ_SIDE_CUT).join("") + "…" : t; };
  const projSideAct = (a, v) => `data-ps-a="${a}" data-ps="${esc(v)}"`;
  const projSideSig = (cur) => (cur ? cur.k + "\n" + cur.sid : "");
  const projSideKey = (s) => s.sideHref || projSessKey(s);
  const PROJ_SIDE_STS = ["", "on", "off", "work", "confirm", "done", "error", "read", "archived"];
  const projSideState = (id = projSide.scope) => {
    if (!projSide.scoped.has(id)) projSide.scoped.set(id, { q: "", f: "", top: 0, search: false });
    return projSide.scoped.get(id);
  };

  // Rows not represented in this Hub's project index (linked Hubs, new
  // unbound panes) retain their original route, never a local session action.
  function projSideExtra(o, route, title, st, duty, t) {
    const sideHref = "#/" + route + "/" + encodeURIComponent(o.pane_id || o.id);
    // While the index loads, a local row already has its pin identity but still opens by route.
    const pinKey = !o.hub && o.session ? projSessKey(o) : "";
    return { source: o, title, sideHref, pinKey, status: PROJ_LIVE_ST[st] || "read", phase: projWorkPhase(st), sideDuty: duty, sideTime: t };
  }
  function projSideSyncSource({ visibleAgents, visibleExt, visibleHist }, draw = true) {
    const extras = [], pins = state.session_pins || [];
    for (const a of visibleAgents) {
      if (!a.is_agent || isCalicoOwned(a) || (!a.hub && projRowOf(a))) continue;
      extras.push(projSideExtra(a, "p", cleanLabel(a.label) || cleanLabel(a.topic), effectiveAgentStatus(a), !isOffDuty(a), offPaneMs(a)));
    }
    for (const e of visibleExt) if (e.hub || !projRowOf(e)) extras.push(projSideExtra(e, "x", e.title, e.live && e.status, extOnDuty(e), offExtMs(e)));
    // Keep just the ended rows missing at the time of the projection. Removing an indexed row
    // locally (archive) must not immediately bring it back via an earlier history response.
    const prev = projSide.ended;
    if (visibleHist !== projSide.histSource || projUI.idx !== projSide.histIndex) {
      const ended = visibleHist.filter((h) => h.hub || !projRowOf(h));
      if (prev.length !== ended.length || prev.some((h, i) => h !== ended[i])) projSide.ended = ended;
      projSide.histSource = visibleHist;
      projSide.histIndex = projUI.idx;
    }
    const sig = JSON.stringify([pins, extras.map((s) => [s.sideHref, s.pinKey, s.status, s.phase, s.title, s.sideDuty, s.sideTime, s.source.sent_at, s.source.off_at])]);
    if (projSide.extraSig === sig && projSide.ended === prev) return;
    projSide.extraSig = sig;
    projSide.extras = extras;
    projSide.pins = pins;
    if (draw) projSideDraw();
    return true;
  }

  function projSideGroups(st) {
    const grouped = projSide.grouped && projSide.scope === null, focused = !!(st.q.trim() || st.f);
    const names = new Map((projUI.list || []).map((p) => [p.id, p.name]));
    const words = st.q.trim().toLowerCase().split(/\s+/).filter(Boolean), ms = words.length && projMachines();
    const m = new Map(), D = projDuty;
    let pins = [];
    const pinOrder = new Map(projSide.pins.map((p, i) => [p.join("\n"), i]));
    const counts = Object.fromEntries(PROJ_SIDE_STS.map((f) => [f, 0]));
    // With history closed, rows outside 07e's live overlay contribute only counts and hidden dots.
    // Keep that summary for this index. A row that leaves the overlay is still projected by index;
    // a new one invalidates the summary before it can be counted twice.
    const compact = D.ready && !focused && !projSide.off.size && projUI.idx && projUI.indexed === projUI.sessions;
    let saved = compact && projSide.history;
    if (saved && (saved.idx !== projUI.idx || saved.scope !== projSide.scope || saved.grouped !== grouped ||
        saved.pins !== projSide.pins || saved.ended !== projSide.ended || [...projUI.over.keys()].some((i) => !saved.live.has(i)))) saved = null;
    const hidden = new Map(), ended = [];
    const include = (s, archived, collapsed = false) => {
      const k = projSideKey(s);
      const rank = pinOrder.get(s.pinKey || k);
      if (!archived && rank !== undefined) { pins[rank] ??= s; return; }
      // Another tab can create a project before this tab refreshes its
      // directory. Keep its sessions visible until both lists agree.
      const id = names.has(s.project) ? s.project : PROJ_INBOX;
      if (projSide.scope !== null && id !== projSide.scope) return;
      if (words.length) {
        const h = projHay(s.source ? { ...s.source, title: s.title } : s, ms) + "\n" + (names.get(id) || projSideName(id)).toLowerCase();
        if (!words.every((w) => h.includes(w))) return;
      }
      const o = s.sideHref ? s.sideDuty && s.source : D.on.get(k);
      // While live sources load, the project index also contains years of history.
      const active = !D.ready && !s.sideHref && !D.off.has(k) && (s.status === "work" || s.status === "confirm");
      const live = !archived && (!!o || active);
      if (archived) {
        counts.archived++;
        if (st.f !== "archived") return;
      } else {
        counts[""]++;
        counts[live ? "on" : "off"]++;
        if (PROJ_STATUSES.includes(s.status)) counts[s.status]++;
        if (st.f && st.f !== (live ? "on" : "off") && st.f !== s.status) return;
      }
      const key = grouped ? id : "";
      if (collapsed) {
        if (!hidden.has(key)) hidden.set(key, { n: 0, states: new Set() });
        const h = hidden.get(key);
        h.n++;
        h.states.add(s.phase || s.status);
        return;
      }
      if (!m.has(key)) m.set(key, { on: [], off: [], x: new Map() });
      const g = m.get(key);
      if (live) { g.on.push(s); if (o) g.x.set(s, o); }
      else g.off.push(s);
    };
    if (!saved) {
      const rows = projUI.sessions || [];
      for (let i = 0; i < rows.length; i++) if (!compact || !projUI.over.has(i)) include(rows[i], false, compact);
      for (const s of projUI.archived) include(s, true);
      for (const h of projSide.ended) {
        if (!h.hub && projRowOf(h)) continue;
        const s = projSideExtra(h, "h", h.title || h.name, "", false, toValidTs(h.ended));
        // A provisional pin yields to its live row. Otherwise an ended row belongs to history.
        if (compact && !pinOrder.has(s.pinKey)) include(s, false, true);
        else ended.push(s);
      }
      if (compact) {
        saved = { idx: projUI.idx, live: new Set(projUI.over.keys()), grouped, scope: projSide.scope,
          pins: projSide.pins, rows: pins.slice(), ended: projSide.ended, pending: ended, counts: { ...counts }, hidden };
      }
    }
    projSide.history = saved;
    if (saved) {
      Object.assign(counts, saved.counts);
      pins = saved.rows.slice();
      for (const [id, h] of saved.hidden) m.set(id, { on: [], off: [], x: new Map(), hidden: h });
      for (const i of saved.live) include(projUI.sessions[i], false);
    }
    for (const s of projSide.extras) if (s.source.hub || !projRowOf(s.source)) include(s, false);
    for (const s of saved ? saved.pending : ended) include(s, false);
    projSide.counts = counts;
    return { m, pins: pins.filter(Boolean), grouped, focused, counts };
  }
  const PROJ_SIDE_NONE = { on: [], off: [], x: new Map() };
  // A row's time: HH:mm today, 昨天, else its date; tip (else the full time) on hover. cls ps-sort: an on-duty row's
  // order, shown while its project's rows are hovered or focused.
  function projSideWhen(t, cls = "", tip = "") {
    return `<time${cls ? ` class="${cls}"` : ""}${t ? ` datetime="${new Date(t).toISOString()}" title="${esc(tip || fullTime(t))}">${esc(formatSubtleDayLabel(t, { hideToday: true }) || formatHHMM24(t))}` : ">"}</time>`;
  }
  // 上班喵's order (liveOrderMs) of its native row o: the last send, else when it started.
  function projSideSortWhen(o) {
    const t = o ? liveOrderMs(o) : 0, sent = t && parseCreatedMs(o.sent_at);
    return projSideWhen(t, "ps-sort", t && tx(sent ? "side.sentAgoTip" : "projects.sideStartedTip", sent ? "上次发送 · {time}" : "开始 · {time}", { time: fullTime(t) }));
  }
  // The session this tab shows (a pane, an outside or ended one, or a #/s/ read-only view) as { k: projSessKey,
  // sid: its conversation (01's sidOf) }, else null. A linked Hub follows its route and never matches a local key.
  function projSideCur() {
    const id = view === "ext" ? extCur || "" : "";
    const o = view === "pane" ? find(current) : id.startsWith("h:") ? hist.find((x) => x.id === id.slice(2))
      : id.startsWith("s:") ? sessionRefOf(id) : id ? ext.find((x) => x.id === id) : null;
    if (o?.hub) return { k: location.hash, sid: "" };
    return o ? { k: projSessKey(o), sid: sidOf(o) } : null;
  }
  // Whether a row is cur's session: by its native session, or by its conversation before it has one.
  function projSideMatches(cur) {
    return (s) => !!cur && (projSessKey(s) === cur.k || (!!cur.sid && sidOf(s) === cur.sid));
  }
  function projSideNote(err, id) {
    return err ? `<p class="ps-note">${esc(err)} <button type="button" class="btn small" ${projSideAct("r", id)}>${esc(tx("projects.retry", "重试"))}</button></p>`
      : `<p class="ps-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`;
  }
  function projSideEntry(s, here, g, pinned, tag) {
    const k = projSideKey(s), title = projTitle(s), o = g?.x.get(s), kind = (s.source || s).kind || "";
    const live = o && typeof o === "object" ? o : null;
    const duty = live && dutyOf(live), status = s.phase || s.status, st = esc(projStatusLabel(status));
    const time = tag && s.project ? `<span class="ps-project">${esc(projSideName(s.project))}</span>`
      : pinned ? "" : live ? projSideSortWhen(live) : projSideWhen(o);
    const detail = s.status === "error" && live?.pane_id && effectiveAgentLastError(live);
    const clock = duty ? dutyButtonHTML(duty, title) : "", glyph = engineGlyph(kind);
    const bell = !s.sideHref && typeof remindBellHTML === "function" ? remindBellHTML(s) : "";
    const pin = pinned ? tx("side.unpin", "移出加班喵") : tx("side.pin", "加入加班喵"), more = tx("projects.more", "更多操作");
    const tools = !!s.session && !s.sideHref;
    // The title can change alone. Compare everything else the row displays, including the
    // clock, relative date, error and reminder, which can change without a new project row.
    const key = "k" + k, prev = projSide.entries.get(key);
    const fields = [here, pinned, kind, glyph, time, detail, clock, bell, s.status, status, st, tools, s.archived, pin, more];
    const same = prev && fields.every((v, i) => prev.fields[i] === v);
    if (same && prev.title === title) {
      projSide.nextEntries.set(key, prev);
      return prev.row;
    }
    const name = `<span class="ps-name" title="${esc(title)}">${esc(projSideCut(title))}`
      + (detail ? `<small title="${esc(detail)}">${esc(detail)}</small>` : "") + "</span>";
    const kid = `<button type="button" class="ps-kid${s.status === "done" ? " is-unread" : ""}${here ? " is-current" : ""}" ${projSideAct("k", k)}${here ? ' aria-current="page"' : ""}>`
      + (here ? '<span class="ps-selection" aria-hidden="true"></span>' : "")
      + `<span class="ps-glyph" data-kind="${esc(kind)}">${glyph}</span>${name}${bell}${time}`
      + `<span class="ps-st">${duty ? "" : projDotHTML(status, ` role="img" aria-label="${st}" title="${st}"`, true)}</span></button>`;
    const body = duty ? `<div class="ps-duty">${kid}${clock}</div>` : kid;
    const tool = (act, cls, text, icon, attrs = "") => `<button type="button" class="square ${cls}" ${projSideAct(act, k)} title="${esc(text)}" aria-label="${esc(text + " · " + title)}"${attrs}>${icon}</button>`;
    const actions = !tools ? "" : (s.archived ? "" : tool("pin", "ps-pin", pin, ICON_TOPIC_PIN, ` aria-pressed="${pinned}"`))
      + tool("c", "more", more, PROJ_MORE_SVG, ' aria-haspopup="menu" aria-expanded="false"');
    const row = [key, `<div class="entry">${body}${actions}</div>`];
    projSide.nextEntries?.set(key, { fields, row, title, rename: same && !clock });
    return row;
  }

  // A live frame may replace an entry, but should never measure the list.
  // Keep the outgoing mark only for the actual working → done → read edges.
  function projSidePatch(box, rows, motion) {
    const nodes = box?._keyedMap;
    if (!nodes?.size) return projPatch(box, rows);
    const changed = [];
    for (const [key, html] of rows) {
      const node = nodes.get(key);
      if (!node || node._sideSig === html) continue;
      const entry = projSide.nextEntries.get(key);
      const name = entry?.rename && projSide.entries.get(key)?.row[1] === node._sideSig && node.querySelector(".ps-name");
      if (name?.firstChild) {
        // Replacing even a text child invalidates the group's :has() selectors. Retain the
        // text node, any error beside it, and the buttons (including an open menu's anchor).
        name.firstChild.nodeValue = projSideCut(entry.title);
        name.setAttribute("title", entry.title);
        for (const b of node.querySelectorAll(".square")) b.setAttribute("aria-label", b.getAttribute("title") + " · " + entry.title);
        node._sideSig = html;
      } else if (motion) changed.push([key, node]);
    }
    projPatch(box, rows);
    for (const [key, old] of changed) {
      const row = nodes.get(key), dot = row?.querySelector(".ps-st .dot");
      if (!dot) continue;
      if (dot.classList.contains("unread-done")) {
        const wave = old.querySelector(".ps-st .working calico-purr");
        if (!wave?.inViewport) continue;
        wave.setAttribute("aria-hidden", "true");
        wave.onanimationend = wave.onanimationcancel = () => wave.remove();
        dot.parentNode.appendChild(wave);
        gmIn(dot, "ps-finished");
      } else if (dot.classList.contains("read-done") && old.querySelector(".ps-st .unread-done")) {
        gmIn(row, "ps-read");
      }
    }
  }

  // The selection itself moves. Its current position is also the start point
  // for a second click, while the buttons stay put for hit testing.
  function projSideSelect(from, marker, hovered) {
    if (!marker) return;
    const to = marker.getBoundingClientRect();
    if (!to.height) return;
    const dy = from ? from.top - to.top : 0;
    if (from?.height && from.left === to.left && Math.abs(dy) <= 5 * to.height) {
      marker.style.setProperty("--ps-y", dy + "px");
      gmIn(marker, "ps-slide");
    } else gmIn(marker, hovered && hovered === marker.parentNode.dataset.ps ? "ps-deepen" : "ps-fade");
  }

  // An unfiltered group has a single history disclosure. A query lists
  // matches immediately, even in a project with no live sessions.
  function projSideKids(id, g, open, focused, on) {
    const rows = [], visible = new Set(), tag = !id && projSide.scope === null;
    const n = g.off.length + (g.hidden?.n || 0), history = !focused && n > 0;
    const historyId = id || projSide.scope || "";
    const expanded = projSide.off.has(historyId);
    const push = (s) => {
      visible.add(s);
      if (open) rows.push(projSideEntry(s, on(s), g, false, tag));
    };
    if (open) {
      const page = projSide.limits.get(id) || PROJ_SIDE_PAGE;
      const draw = (list, limit) => {
        if (list.length <= limit) { list.forEach(push); return 0; }
        list.slice(0, limit).forEach(push);
        const current = list.slice(limit).find(on);
        if (current) push(current);
        return list.length - limit - Number(!!current);
      };
      if (projDuty.ready) g.on.sort((a, b) => compareLiveSession(g.x.get(a), g.x.get(b)));
      let rest = draw(g.on, projDuty.ready ? Infinity : page);
      if (history) rows.push(["_d", `<button type="button" class="ps-all ps-offt" ${projSideAct("d", historyId)} aria-expanded="${expanded}">${DUTY_MOON}${esc(tx("side.recent", "下班喵"))} ${n} ${PROJ_CHEV_SVG}</button>`]);
      // A collapsed history needs its count and status only, never its order.
      if (g.off.length && (!history || expanded)) {
        const ended = projDuty.ready && getHistIndex().bySid;
        for (const s of g.off) {
          g.x.set(s, s.sideTime || (s.talked && toValidTs(s.updated)) || projDuty.off.get(projSideKey(s)) || toValidTs(ended && ended.get(sidOf(s))?.ended) || toValidTs(s.updated));
        }
        if (projDuty.ready) g.off.sort((a, b) => g.x.get(b) - g.x.get(a));
        rest += draw(g.off, page);
      }
      if (rest) rows.push(["_e", `<button type="button" class="ps-all" ${projSideAct("e", id)}>${esc(tx("side.liveMore", "展开其余 {n} 个", { n: rest }))} ${PROJ_CHEV_SVG}</button>`]);
      if (!rows.length) rows.push(["_n", `<span class="ps-note">${esc(tx("projects.sideEmpty", "暂无会话"))}</span>`]);
    }
    return { rows, visible };
  }
  // A project's ＋ and …, which take the count's place while its row is hovered or focused (and stay in the list's header).
  function projSideToolsHTML(id, name) {
    const add = tx("projects.launch", "新建会话"), more = tx("projects.sideMore", "项目选项");
    return `<button type="button" class="square" ${projSideAct("n", id)} title="${esc(add)}" aria-label="${esc(add + " · " + name)}">${INT_ICONS.plus}</button>`
      + `<button type="button" class="square more" ${projSideAct("o", id)} aria-haspopup="menu" aria-expanded="false" title="${esc(more)}" aria-label="${esc(more + " · " + name)}">${PROJ_MORE_SVG}</button>`;
  }
  // The row's dot tells of sessions it doesn't show (vis): an error, else a question, else one finished unread.
  function projSideRowHTML(id, name, ico, g, at, vis, open) {
    const here = id === at;
    const label = open ? tx("projects.sideCollapse", "收起{name}", { name }) : tx("projects.sideExpand", "展开{name}", { name });
    const hid = [...g.on, ...g.off].filter((s) => !vis.has(s));
    const sig = ["error", "confirm", "done", "work", "retrying", "waiting"].find((st) => g.hidden?.states.has(st) || hid.some((s) => (s.phase || s.status) === st));
    const sl = sig && esc(projStatusLabel(sig));
    return `<div class="ps-row${here ? " is-current" : ""}"><a class="ps-main" href="${esc(projSideHash(id))}" ${projSideAct("m", id)}${here ? ' aria-current="page"' : ""}>`
      + `${ico}<span class="ps-name" title="${esc(name)}">${esc(name)}</span>`
      + (sig ? `<span class="ps-st">${projDotHTML(sig, ` role="img" aria-label="${sl}" title="${sl}"`, true)}</span>` : "") + `</a>${projSideToolsHTML(id, name)}`
      + `<button type="button" class="ps-toggle" aria-expanded="${open}" aria-label="${esc(label)}" title="${esc(label)}" ${projSideAct("t", id)}>${PROJ_CHEV_SVG}</button></div>`;
  }
  function projSideSave(open) {
    projSide.open = open;
    store.set("projSideOpen", [...open]);
  }
  function projSideHas(id) {
    return id === PROJ_INBOX || !!projUI.list?.some((p) => p.id === id);
  }
  function projSideName(id) {
    return id === PROJ_INBOX ? tx("projects.inbox", "未归类") : String(projUI.list?.find((p) => p.id === id)?.name || id);
  }
  function projSideFilterName(f) {
    return !f ? tx("projects.sideFAll", "全部") : f === "on" ? tx("projects.sideOn", "上班") : f === "off" ? tx("projects.sideOff", "下班")
      : f === "done" ? tx("projects.sideUnread", "未读") : f === "archived" ? tx("st.archived", "已归档") : projStatusLabel(f);
  }
  function projSideHeader(st, data, on, motion) {
    const host = $("#proj-side-head"), id = projSide.scope, { pins, focused, counts } = data;
    const name = id ? projSideName(id) : tx("side.allProjects", "全部项目");
    const search = tx("side.recentFindAria", "搜索会话");
    const icon = (act, label, svg, active = false) => `<button type="button" class="square${active ? " on" : ""}" ${projSideAct(act, id || "")} title="${esc(label)}" aria-label="${esc(label)}">${svg}</button>`;
    const scope = `<button type="button" class="scope-name" ${projSideAct(id ? "b" : "projects", id || "")} title="${esc(id ? tx("projects.sideBack", "返回项目列表") : name)}">${id ? PROJ_BACK_SVG : ""}<span>${esc(name)}</span>${id ? "" : PROJ_CHEV_SVG}</button>`;
    const ph = id ? tx("projects.sideSearch", "搜索 {name} 会话", { name }) : search;
    const field = `<label class="proj-search">${PROJ_SEARCH_SVG}<input type="search" ${projSideAct("q", id || "")} placeholder="${esc(ph)}" aria-label="${esc(ph)}" autocomplete="off" spellcheck="false"></label>`
      + icon("clear", tx("side.recentFindClose", "清空并关闭搜索"), "×");
    const heading = `<h2>${PROJ_CHAT_SVG}${esc(tx("side.sessions", "会话"))}</h2>`;
    const bar = (st.search ? field : heading + icon("search", search, PROJ_SEARCH_SVG))
      + icon("f", tx("projects.sideFilter", "筛选会话"), PROJ_FILTER_SVG, !!st.f || !projSide.grouped)
      + icon(id ? "n" : "new", tx("projects.launch", "新建会话"), INT_ICONS.plus);
    const rows = [];
    if (pins.length) {
      rows.push(["heading", `<div class="ps-ot" title="${esc(tx("side.pinTip", "加班喵会一直留在顶部，闲置时也不自动下班"))}">${ICON_TOPIC_PIN}${esc(tx("side.overtime", "加班喵"))} <small>${pins.length}</small></div>`]);
      rows.push(["pins", '<div class="ps-pins"></div>']);
    }
    rows.push(["bar", `<div class="local-top">${bar}</div>`]);
    const quick = ["work", "confirm", "done", "error"].map((f) => {
      const text = esc(projSideFilterName(f));
      return `<button type="button" ${projSideAct("s", f)} aria-pressed="${st.f === f}" title="${text}" aria-label="${text} ${counts[f]}"${!counts[f] && f !== st.f ? " disabled" : ""}>${projDotHTML(f, undefined, true)}${counts[f]}</button>`;
    }).join("");
    rows.push(["quick", `<div class="ps-quick">${scope}${quick}</div>`]);
    if (focused) {
      const chip = st.f ? `<button type="button" ${projSideAct("s", "")}>${esc(projSideFilterName(st.f))} ×</button>` : "";
      rows.push(["chips", `<div class="ps-chips">${chip}<span>${esc(tx("projects.sessCount", "{n} 个会话", { n: counts[st.f] }))}</span></div>`]);
    }
    rows.push(["sky", '<div class="ps-sky" aria-hidden="true" inert></div>']);
    projPatch(host, rows);
    const input = host.querySelector("input");
    if (input && input.value !== st.q) input.value = st.q;
    if (pins.length) projSidePatch(host.querySelector(".ps-pins"), pins.map((s) => projSideEntry(s, on(s), null, true, true)), motion);
  }

  function projSideTreeDraw(tree, cur, motion) {
    const st = projSideState(), data = projSideGroups(st), { m, grouped, focused } = data;
    const matches = projSideMatches(cur), on = (s) => s.sideHref ? location.hash === s.sideHref : matches(s);
    // Keep just the mounted rows, including pins. Closing a large group releases its HTML.
    projSide.nextEntries = new Map();
    projSideHeader(st, data, on, motion);
    const rows = [], kids = [], list = projUI.list || [], at = view === "projects" ? projUI.at : "";
    const add = (id, name, ico) => {
      const g = m.get(id) || PROJ_SIDE_NONE;
      if (focused && !m.has(id)) return;
      const open = !id || (focused ? !projSide.folded.has(id) : projSide.open?.has(id) ?? (m.has(id) || at === id));
      const shown = projSideKids(id, g, open, focused, on);
      if (id) rows.push(["r" + id, projSideRowHTML(id, name, ico, g, at, shown.visible, open)]);
      if (!open) return;
      rows.push(["g" + id, `<div class="ps-kids${id ? "" : " ps-flat"}" role="group" aria-label="${esc(name)}"></div>`]);
      kids.push(["g" + id, shown.rows]);
    };
    if (!projUI.list || !projUI.sessions) rows.push(["_n", projSideNote(projUI.err || projUI.sErr, "")]);
    if (grouped) {
      list.forEach((p) => add(p.id, String(p.name || p.id), projIco(p)));
      add(PROJ_INBOX, tx("projects.inbox", "未归类"), `<span class="proj-ico">${PROJ_INBOX_SVG}</span>`);
    } else if (m.has("")) add("", projSide.scope ? projSideName(projSide.scope) : tx("side.sessions", "会话"));
    if (!rows.length) {
      const note = esc(focused ? tx("projects.noMatch", "没有匹配的会话") : tx("projects.sideEmpty", "暂无会话"));
      rows.push(["_n", st.q.trim()
        ? `<div class="ps-no-match"><calico-cat pose="search"></calico-cat><p role="status">${note}</p></div>`
        : `<p class="ps-note">${note}</p>`]);
    }
    projPatch(tree, rows);
    for (const [key, children] of kids) projSidePatch(tree._keyedMap?.get(key), children, motion);
    projSide.entries = projSide.nextEntries;
    projSideShells();
  }
  // The terminals show once there are any, under the whole list alone: not in a project, nor with a search or a filter.
  function projSideShells() {
    const st = projSideState(), shells = $("#shell-group");
    const hide = !state.shells?.length || !!projSide.scope || !!(st.q.trim() || st.f);
    if (shells && shells.hidden !== hide) shells.hidden = hide;
  }

  function projSideScope(id) {
    const was = projSide.scope, box = $(".side-scroll");
    if (id === was) return;
    projSideState().top = box.scrollTop;
    projSide.scope = id;
    projSide.folded.clear();
    projSide.limits.clear();
    projSideDraw();
    box.scrollTop = projSideState().top;
    const target = id ? $("#proj-side-head") : $("#proj-side-tree");
    [...target.querySelectorAll("[data-ps-a]")].find((x) => id ? x.dataset.psA === "b" : x.dataset.psA === "m" && x.dataset.ps === was)?.focus({ preventScroll: true });
  }
  function projSideRefilter() {
    projSide.folded.clear();
    projSide.limits.clear();
    projSideReflow("filter");
  }
  // Only a disclosure or a filter moves the list as a whole. 01's FLIP
  // keeps the live, keyed rows (and their focus), skipping offscreen targets.
  function projSideReflow(action, id) {
    const box = $(".side-scroll"), tree = $("#proj-side-tree");
    const filter = action === "filter", rows = filter ? ".ps-row, .entry" : ".entry";
    const motion = gmLive() && (!filter || box.scrollTop <= box.clientHeight);
    const old = motion && (filter || action === "d") && new Set(tree.querySelectorAll(rows));
    // Filters return to the top. Measure just one page, and for disclosures
    // move the following groups as units even if thousands of rows are open.
    const before = motion && gmSnap(filter ? [...old].slice(0, PROJ_SIDE_PAGE) : tree.children);
    if (motion) for (const row of tree.querySelectorAll(".ps-fill")) gmIn(row, "");
    projSideDraw();
    if (filter) box.scrollTop = 0;
    if (!before) return;
    if (old) {
      const { top, bottom } = box.getBoundingClientRect(), added = [];
      for (const row of tree.querySelectorAll(rows)) {
        if (before.has(row) || (!filter && old.has(row))) continue;
        const r = row.getBoundingClientRect();
        if (r.top >= bottom) break;
        if (r.bottom <= top) continue;
        if (old.has(row)) before.set(row, bottom);
        else if (added.length < 8) added.push(row);
        if (!filter && added.length === 8) break;
      }
      for (const row of added) gmIn(row, "ps-fill");
    }
    gmFlip(before, box);
    if (action === "t") gmIn(tree._keyedMap?.get("g" + id), "ps-expand");
  }

  // Pinning moves a row between two scrollers that clip it apart, so a noninteractive copy
  // flies above them (.ps-sky). The real row is live in its slot at once, unseen until the
  // copy lands on it. Every row beside it eases into place on the same clock.
  const PROJ_FLY = { duration: 300, easing: "cubic-bezier(.4, 0, .2, 1)" };
  const projSideOwner = (k) => { const p = projSideRow(k)?.project; return projSideHas(p) ? p : PROJ_INBOX; };
  // The list a session belongs in while it isn't pinned.
  const projSideHome = (k) => "g" + (projSide.grouped && projSide.scope === null ? projSideOwner(k) : "");
  function projSideNode(k) {
    return $("#proj-side-head").querySelector(".ps-pins")?._keyedMap?.get("k" + k)
      || $("#proj-side-tree")._keyedMap?.get(projSideHome(k))?._keyedMap?.get("k" + k);
  }
  // Every keyed box these sessions move between, parents first.
  function projSideBoxes(keys) {
    const head = $("#proj-side-head"), tree = $("#proj-side-tree");
    const boxes = [["head", head], ["pins", head.querySelector(".ps-pins")], ["tree", tree], ...keys.map((k) => [projSideHome(k), tree._keyedMap?.get(projSideHome(k))])];
    return new Map(boxes.filter(([, box]) => box?._keyedMap));
  }
  const projSideFits = (pins) => !pins || pins.scrollHeight <= pins.clientHeight;
  // Before the patch: where the sessions (any still on the way to a row too) and their neighbours show now.
  function projSideLift(pinned) {
    const flying = [...projSide.flights].filter(([, f]) => f.hide).map(([k]) => k);
    const keys = [...new Set([...flying, ...pinned])], from = new Map(), tops = new Map();
    for (const k of keys) {
      const el = projSide.flights.get(k)?.copy.firstElementChild || projSideNode(k), r = el?.getBoundingClientRect();
      if (r?.height) from.set(k, { el, r });
    }
    for (const [name, box] of projSideBoxes(keys)) {
      tops.set(name, new Map([...box._keyedMap].map(([key, el]) => [key, el.getBoundingClientRect().top])));
    }
    return { keys, from, tops, below: gmSnap([$("#shell-group")]), fit: projSideFits($("#proj-side-head").querySelector(".ps-pins")) };
  }
  function projSideLand({ keys, from, tops, below, fit }) {
    const head = $("#proj-side-head"), box = $(".side-scroll"), moved = [];
    projSide.edge?.cancel();
    for (const [name, rows] of projSideBoxes(keys)) {
      for (const [key, el] of rows._keyedMap) {
        gmStop(el);
        const was = tops.get(name);
        if (was?.has(key)) moved.push([el, was.get(key), rows]);
        else if (was && !from.has(key.slice(1))) gmIn(el, "ps-fill");
      }
    }
    for (const [k, f] of from) projSideFly(k, f);
    // The head's rows ease over the list's top edge. Carry the list's clip along with them.
    const bar = head._keyedMap.get("bar"), dy = bar.getBoundingClientRect().top - tops.get("head").get("bar"), grow = Math.max(0, dy);
    if (dy) {
      projSide.edge = box.animate([-dy, 0].map((y) => ({ marginTop: -grow + "px", paddingTop: grow + "px", clipPath: `inset(${Math.round(y + grow)}px 0 0)` })), PROJ_FLY);
    }
    const pins = head.querySelector(".ps-pins");
    if (pins && fit && projSideFits(pins)) gmIn(pins, "ps-moving", false, PROJ_FLY.duration);
    // The first pin brings the heading to where the bar still is.
    if (pins && !tops.get("head").has("pins")) head.querySelector(".ps-ot").animate([{ opacity: 0 }, { opacity: 0, offset: .6 }, { opacity: 1 }], PROJ_FLY);
    gmFlip([...moved, ...below], box.closest(".side-full"), PROJ_FLY.duration, PROJ_FLY.easing);
  }
  // Onto the session's row. One that isn't in view is met where it lies (its project's row or
  // history when folded, the list's nearer edge otherwise), and the copy fades out on the way.
  function projSideFly(k, { el, r }) {
    const sky = $("#proj-side-head").querySelector(".ps-sky"), tree = $("#proj-side-tree"), row = projSideNode(k), st = projSideState();
    projSide.flights.get(k)?.end();
    let spot = row;
    if (!row && !st.q.trim() && !st.f && (projSide.scope ?? projSideOwner(k)) === projSideOwner(k)) {
      const group = tree._keyedMap.get(projSideHome(k))?._keyedMap;
      spot = group ? group.get("_e") || group.get("_d") : tree._keyedMap.get("r" + projSideOwner(k));
    }
    const view = (row?.closest(".ps-pins") || $(".side-scroll")).getBoundingClientRect(), at = spot?.getBoundingClientRect();
    if (!view.height) return;
    const whole = row && at.top >= view.top - 1 && at.bottom <= view.bottom + 1;
    const to = whole ? at : { left: r.left, width: r.width, top: Math.max(view.top, Math.min(at ? at.top : view.top, view.bottom - r.height)) };
    const o = sky.getBoundingClientRect(), copy = document.createElement("div"), body = (whole ? row : el).cloneNode(true);
    copy.className = "ps-flight";
    copy.style.cssText = `top:${to.top - o.top}px;left:${to.left - o.left}px;width:${to.width}px;opacity:${+!!whole}`;
    for (const b of body.querySelectorAll("[data-ps-a]")) { b.removeAttribute("data-ps-a"); b.removeAttribute("data-ps"); }
    if (whole && !row.closest(".ps-pins")) {
      // Its group's indent and line height, which the sky's own place in the head doesn't give.
      const { paddingLeft, lineHeight } = getComputedStyle(row.querySelector(".ps-kid"));
      Object.assign(body.querySelector(".ps-kid").style, { paddingLeft, lineHeight });
    }
    copy.appendChild(body);
    sky.appendChild(copy);
    const fly = copy.animate([{ transform: `translate(${r.left - to.left}px, ${r.top - to.top}px)`, width: r.width + "px", opacity: 1 }, { opacity: 1, offset: .5 }, {}], PROJ_FLY);
    const f = { copy, fly, row, hide: whole && projSideHide(row), end() {
      if (projSide.flights.get(k) === f) projSide.flights.delete(k);
      if (f.hide) f.hide.cancel();
      copy.remove();
    } };
    projSide.flights.set(k, f);
    fly.onfinish = f.end;
  }
  const projSideHide = (row) => row.animate([{ opacity: 0 }, { opacity: 0 }], PROJ_FLY);
  function projSideDraw() {
    const tree = $("#proj-side-tree"), head = $("#proj-side-head");
    if (!tree || !head) return;
    const a = document.activeElement, inside = a && (tree.contains(a) || head.contains(a));
    const f = inside && a.dataset.psA, v = f && a.dataset.ps;
    const sel = f === "q" && [a.selectionStart, a.selectionEnd];
    const mores = () => [...tree.querySelectorAll('[data-ps-a="c"]')], at = f === "c" ? mores().indexOf(a) : -1;
    const cur = projSideCur(), sig = projSideSig(cur);
    const motion = gmLive();
    const inSide = (selector) => head.querySelector(selector) || tree.querySelector(selector);
    const select = motion && sig && sig !== projSide.cur;
    const from = select && inSide("[data-ps-a] .ps-selection")?.getBoundingClientRect();
    // The patch replaces the hovered row. Keep its tint even if the pointer leaves mid-fade.
    const hovered = select && matchMedia("(hover: hover)").matches && inSide(".entry:hover .ps-kid")?.dataset.ps;
    // Either the request or a live frame can be the first to publish a pin, or its removal.
    const pins = new Set(projSide.pins.map((p) => p.join("\n"))), go = [...projSide.pinGo].filter(([k, pinned]) => pins.has(k) === pinned);
    for (const [k] of go) projSide.pinGo.delete(k);
    const lift = motion && go.length && projSideLift(go.map(([k]) => k));
    if (projSide.scope && projUI.list && !projSideHas(projSide.scope)) projSide.scope = null;
    if (sig && sig !== projSide.cur && projSide.open) {
      const row = projUI.sessions?.find(projSideMatches(cur));
      if (row && !pins.has(projSessKey(row))) projSideSave(new Set(projSide.open).add(row.project || PROJ_INBOX));
    }
    projSide.cur = sig;
    projSideTreeDraw(tree, cur, motion);
    if (typeof syncSplitRow === "function") syncSplitRow();
    if (select) projSideSelect(from, inSide("[data-ps-a] .ps-selection"), hovered);
    const pinned = go.some(([, on]) => on), top = pinned && head.querySelector(".ps-pins");
    if (top) top.scrollTop = 0;
    if (lift) {
      projSideLand(lift);
      if (pinned) gmIn(head.querySelector(".ps-ot"), "ps-land", false, 540);
    } else for (const [k, it] of projSide.flights) {
      // A live frame can replace the row while its copy is still on the way.
      const row = it.hide && projSideNode(k);
      if (!row || row === it.row) continue;
      it.row = row;
      it.hide = projSideHide(row);
      it.hide.currentTime = it.fly.currentTime;
    }
    if (f && document.activeElement !== a) {
      const el = [head, tree].flatMap((box) => [...box.querySelectorAll("[data-ps-a]")]).find((x) => x.dataset.psA === f && x.dataset.ps === v)
        || (at >= 0 && (mores()[at] || mores().at(-1) || tree.querySelector("[data-ps-a]")));
      if (el) { el.focus({ preventScroll: true }); if (sel) el.setSelectionRange?.(...sel); }
    }
  }
  function projSideFollow() {
    if (projSideSig(projSideCur()) !== projSide.cur) projSideDraw();
  }

  async function projSidePin(k, b) {
    const s = projSideRow(k), gen = projUI.gen;
    if (!s?.session || s.archived || s.sideHref || b.disabled) return;
    b.disabled = true;
    const pinned = b.getAttribute("aria-pressed") !== "true";
    projSide.pinGo.set(k, pinned);
    try {
      const { kind, session, machine } = s;
      const before = projSide.pins;
      const r = await projApi("/api/super/session-pin", { kind, session, machine, pinned });
      if (gen !== projUI.gen) return;
      // Another action or a live frame may already have published a
      // newer list while this request was in flight.
      if (projSide.pins === before) projSide.pins = r.session_pins || [];
      else { resyncLocalState(); return; }
      projSideDraw();
    } catch (err) {
      // Otherwise the draw that shows it takes it, which may come with a later live frame.
      if (projSide.pinGo.get(k) === pinned) projSide.pinGo.delete(k);
      if (gen === projUI.gen) toast(err.message, "attn");
    } finally {
      b.disabled = false;
    }
  }
  function projSidePaint() {
    projSide.history = null;
    projSideDraw();
    projSidePend();
  }
  // A tab asked from the menu opens once its page did (a tick later, after the route painted it); another navigation drops it.
  function projSidePend() {
    const p = projSide.pend;
    if (!p) return;
    if (location.hash !== p.hash || p.gen !== projUI.gen) { projSide.pend = null; return; }
    if (view !== "projects" || projUI.at !== p.at || !projSideHas(p.at) || !projectHomeReady()) return;
    projSide.pend = null;
    setTimeout(() => { if (location.hash === p.hash && p.gen === projUI.gen && view === "projects" && projUI.at === p.at) projSideTabNow(p.tab); });
  }
  function projSideGo(at, tab) {
    const hash = projSideHash(at);
    projSide.pend = tab ? { hash, at, gen: projUI.gen, tab } : null;
    if (location.hash !== hash) location.hash = hash;
    else if (at !== PROJ_INBOX && !projectHomeReady()) loadProjectHome(); // same route: retry a failed script
  }
  // Activity: 07h's tab on the project's page, from its top.
  function projSideTabNow(tab) {
    paTab(tab);
    const b = $("#projects-body");
    if (b) b.scrollTop = 0;
  }
  function projSideTab(id, tab) {
    if (view === "projects" && projUI.at === id && projSideHas(id) && projectHomeReady()) projSideTabNow(tab);
    else projSideGo(id, tab);
  }
  // ＋: 07g's blank chat, filed under this project (PROJ_INBOX: uncategorized).
  function projSideNew(id) {
    if (typeof projLaunchOpen === "function") projLaunchOpen(null, id);
  }
  const projSideRow = (k) => [...(projUI.sessions || []), ...projUI.archived].find((x) => projSessKey(x) === k);
  function projSideKid(k) {
    const s = projSideRow(k);
    if (s) projEnterSession(s);
  }
  // … (kind o: view all, new session, then a real project's activity, settings and deletion) or the list's filter (f),
  // under its button b.
  function projSideMenu(b, kind, id) {
    const m = projSide.pop, shut = projSide.shut;
    if (!m) return;
    if (m.matches(":popover-open")) m.hidePopover();
    if (shut?.b === b && Date.now() - shut.t < 300) return;
    const item = (v, label, checked, tail = "") => `<button type="button" ${checked === undefined ? 'role="menuitem"' : `role="${v === "group" ? "menuitemcheckbox" : "menuitemradio"}" aria-checked="${checked}"`} data-psm="${esc(v)}"><span>${esc(label)}</span>${tail}</button>`;
    const f = projSideState().f;
    projSide.menu = { b, kind, id };
    if (kind === "o" && id !== PROJ_INBOX && canPrefetchScripts()) loadProjectHome();
    m.setAttribute("role", "menu");
    m.setAttribute("aria-label", b.title || projSideName(id));
    const line = '<hr role="separator">';
    if (kind === "f") {
      m.innerHTML = item("group", tx("side.groupProjects", "按项目分组"), projSide.grouped, '<i class="ps-switch"></i>') + line
        + PROJ_SIDE_STS.map((v) => (["work", "archived"].includes(v) ? line : "") + item(v, projSideFilterName(v), v === f, `<small>${projSide.counts[v]}</small>`)).join("");
    } else if (kind === "projects" || kind === "new") {
      const choose = (key) => item("scope:" + key, projSideName(key));
      m.innerHTML = (kind === "new" ? `<p>${esc(tx("side.newIn", "在哪个项目新建会话"))}</p>` : item("all", tx("side.allProjects", "全部项目"), true) + line)
        + (projUI.list || []).map((p) => choose(p.id)).join("") + choose(PROJ_INBOX) + line
        + item("create", tx("projects.new", "新建项目")) + item("manage", tx("side.manageProjects", "管理项目"));
    } else {
      m.innerHTML = item("page", tx("side.projectPage", "打开项目页")) + item("all", tx("projects.sideAllMenu", "查看全部会话")) + item("new", tx("projects.launch", "新建会话")) + (id === PROJ_INBOX ? ""
        : item("activity", tx("projects.paActivity", "活动")) + item("settings", tx("projects.sideSettings", "项目设置"))
          + line + item("delete", tx("projects.del", "删除项目")));
    }
    m.showPopover();
    b.setAttribute("aria-expanded", "true");
    const r = b.getBoundingClientRect(), w = m.offsetWidth || 0, h = m.offsetHeight || 0, vh = innerHeight;
    m.style.left = Math.max(8, Math.min(r.right - w, innerWidth - w - 8)) + "px";
    const top = r.bottom + 4 + h > vh && r.top - 4 - h > 0 ? r.top - 4 - h : r.bottom + 4;
    m.style.top = Math.max(8, Math.min(top, vh - h - 8)) + "px";
    m.style.transformOrigin = (r.right - r.width / 2 - parseFloat(m.style.left)) + "px " + (top < r.bottom ? "bottom" : "top");
    (m.querySelector('[aria-checked="true"]') || m.querySelector("button"))?.focus();
  }
  function projSideChoose(v) {
    const at = projSide.menu;
    projSide.pop.hidePopover();
    if (v === "group") {
      projSide.grouped = !projSide.grouped;
      store.set("projSideMode", projSide.grouped ? "project" : "status");
      projSideRefilter();
    } else if (at.kind === "f") projSideFilter(v);
    else if (v.startsWith("scope:")) {
      const id = v.slice(6);
      if (at.kind === "new") projSideNew(id);
      else projSideScope(id);
    } else if (v === "create") openProjectModal();
    else if (v === "manage") location.hash = "#/projects";
    else if (v === "page") projSideGo(at.id);
    else if (v === "all") projSideScope(at.id || null);
    else if (v === "new") projSideNew(at.id);
    else if (v === "settings") openProjectModal(at.id);
    else if (v === "delete") deleteProject(at.id);
    else projSideTab(at.id, v);
  }
  function projSideFilter(f) {
    const st = projSideState();
    st.f = f === st.f ? "" : f;
    projSideRefilter();
  }
  function projSideClick(e) {
    const el = e.target?.closest?.("[data-ps-a]");
    if (!el) return;
    const act = el.dataset.psA, id = el.dataset.ps || "", st = projSideState();
    if (act === "m" && (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)) return;
    if (act === "m") e.preventDefault();
    if (act === "r") projSideEnter();
    else if (act === "t") {
      if (st.f || st.q.trim()) {
        if (!projSide.folded.delete(id)) projSide.folded.add(id);
      } else {
        const open = new Set([...$("#proj-side-tree").querySelectorAll(".ps-toggle")].filter((b) => b.getAttribute("aria-expanded") === "true").map((b) => b.dataset.ps));
        if (!open.delete(id)) open.add(id);
        projSideSave(open);
      }
      projSideReflow(act, id);
    } else if (act === "d") {
      if (!projSide.off.delete(id)) projSide.off.add(id);
      projSideReflow(act, id);
    } else if (act === "e") { projSide.limits.set(id, Infinity); projSideReflow(act, id); }
    else if (act === "search" || act === "clear") {
      st.search = act === "search";
      if (!st.search) st.q = "";
      projSideRefilter();
      $("#proj-side-head")?.querySelector(st.search ? "input" : '[data-ps-a="search"]')?.focus({ preventScroll: true });
    } else if (act === "s") projSideFilter(id);
    else if (act === "m") projSideScope(id);
    else if (act === "b") projSideScope(null);
    else if (act === "k") {
      if (id.startsWith("#/")) location.hash = id;
      else projSideKid(id);
    } else if (act === "pin") projSidePin(id, el);
    else if (act === "c") projChooseOwner(projSideRow(id), el);
    else if (act === "n") projSideNew(id);
    else if (["o", "f", "projects", "new"].includes(act)) projSideMenu(el, act, id);
  }
  function projSideReset() {
    projSide.pend = projSide.scope = null;
    projSide.scoped.clear();
    projSide.folded.clear();
    projSide.limits.clear();
    projSide.extras = [];
    projSide.ended = [];
    projSide.history = projSide.histSource = projSide.histIndex = null;
    projSide.entries.clear();
    projSide.pins = [];
    projSide.pinGo.clear();
    projSide.flights.clear();
    projSide.extraSig = "";
    projPatch($("#proj-side-head"), []);
    projSide.off.clear();
    projSide.cur = "";
    const m = projSide.pop;
    if (m?.matches?.(":popover-open")) m.hidePopover();
    if (m) { m.removeAttribute?.("role"); m.removeAttribute?.("aria-label"); m.textContent = ""; }
    projSide.menu = projSide.shut = null;
    projPatch($("#proj-side-tree"), []);
  }

  $("#proj-side-tree")?.addEventListener("click", projSideClick);
  $("#proj-side-head")?.addEventListener("click", projSideClick);
  $("#proj-side-head")?.addEventListener("input", (e) => {
    if (e.target.dataset.psA !== "q") return;
    projSideState().q = e.target.value;
    projSideRefilter();
  });
  $("#proj-side-head")?.addEventListener("keydown", (e) => {
    if (e.target.dataset.psA !== "q" || isIMEComposing(e)) return;
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      $("#proj-side-head").querySelector('[data-ps-a="clear"]').click();
    } else if (e.key === "Enter") {
      e.preventDefault();
      $("#proj-side-tree").querySelector(".ps-kid")?.click();
    }
  });
  projSide.pop?.addEventListener("click", (e) => {
    const v = e.target?.closest?.("[data-psm]")?.dataset.psm;
    if (v !== undefined && projSide.menu) projSideChoose(v);
  });
  projSide.pop?.addEventListener("keydown", (e) => {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    const items = [...projSide.pop.querySelectorAll("button")], i = items.indexOf(document.activeElement);
    e.preventDefault();
    items[(i + (e.key === "ArrowDown" ? 1 : items.length - 1) + items.length) % items.length]?.focus();
  });
  // Light dismiss runs on pointerdown, before the button's click: note it so that click doesn't reopen.
  projSide.pop?.addEventListener("beforetoggle", (e) => {
    if (e.newState !== "closed") return;
    const b = projSide.menu?.b, inside = projSide.pop.contains(document.activeElement);
    // Focus first, while aria-expanded still keeps a tree row's … shown (10-projects.css).
    if (inside && b?.isConnected) b.focus({ preventScroll: true });
    b?.setAttribute("aria-expanded", "false");
    projSide.shut = { b, t: Date.now() };
  });
