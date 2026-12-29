  // A single sidebar query for pins, quick counts and the session list. Project
  // pages have their own search, route and drafts. Keep the search field and
  // unchanged rows mounted across state frames (including during IME input).
  const PROJ_SIDE_CUT = 80, PROJ_SIDE_PAGE = 60;
  const projSideIds = store.get("projSideOpen", null);
  const projSide = {
    grouped: store.get("projSideMode", "project") !== "status",
    open: Array.isArray(projSideIds) ? new Set(projSideIds.map(String)) : null,
    off: new Set(), folded: new Set(), limits: new Map(), scope: null, scoped: new Map(),
    list: null, pend: null, cur: "", pins: [], extras: [], counts: {},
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
  function projSideExtras({ visibleAgents, visibleExt, visibleHist }) {
    const rows = [];
    const add = (o, route, title, st, duty, t) => {
      if (!o.hub && projRowOf(o)) return;
      const sideHref = "#/" + route + "/" + encodeURIComponent(o.pane_id || o.id);
      rows.push({ source: o, title, sideHref, status: PROJ_LIVE_ST[st] || "read", sideDuty: duty, sideTime: t });
    };
    for (const a of visibleAgents) {
      if (a.is_agent && !isCalicoOwned(a)) add(a, "p", cleanLabel(a.label) || cleanLabel(a.topic), effectiveAgentStatus(a), !isOffDuty(a), offPaneMs(a));
    }
    for (const e of visibleExt) add(e, "x", e.title, e.live && e.status, extOnDuty(e), offExtMs(e));
    for (const h of visibleHist) add(h, "h", h.title || h.name, "", false, toValidTs(h.ended));
    return rows;
  }

  function projSideSyncSource(f) {
    const extras = projSideExtras(f), pins = state.session_pins || [];
    const sig = JSON.stringify([pins, extras.map((s) => [s.sideHref, s.status, s.title, s.sideDuty, s.sideTime, s.source.sent_at, s.source.off_at])]);
    if (projSide.extraSig === sig) return;
    projSide.extraSig = sig;
    projSide.extras = extras;
    projSide.pins = pins;
    projSideDraw();
  }

  function projSideGroups(st) {
    const grouped = projSide.grouped && projSide.scope === null, focused = !!(st.q.trim() || st.f);
    const names = new Map((projUI.list || []).map((p) => [p.id, p.name]));
    const words = st.q.trim().toLowerCase().split(/\s+/).filter(Boolean), ms = words.length && projMachines();
    const m = new Map(), pins = [], D = projDuty, ended = D.ready && getHistIndex().bySid;
    const pinOrder = new Map(projSide.pins.map((p, i) => [p.join("\n"), i]));
    const counts = Object.fromEntries(PROJ_SIDE_STS.map((f) => [f, 0]));
    const include = (s, archived) => {
      // Another tab can create a project before this tab refreshes its
      // directory. Keep its sessions visible until both lists agree.
      const id = names.has(s.project) ? s.project : PROJ_INBOX;
      if (projSide.scope !== null && id !== projSide.scope) return;
      if (words.length) {
        const h = projHay(s.source ? { ...s.source, title: s.title } : s, ms) + "\n" + (names.get(id) || projSideName(id)).toLowerCase();
        if (!words.every((w) => h.includes(w))) return;
      }
      const k = projSideKey(s), pinned = !archived && pinOrder.has(k);
      const o = s.sideHref ? s.sideDuty && s.source : D.on.get(k);
      const live = !archived && (pinned || !!o || !s.sideHref && !D.ready);
      if (archived) {
        counts.archived++;
        if (st.f !== "archived") return;
      } else {
        counts[""]++;
        counts[live ? "on" : "off"]++;
        if (PROJ_STATUSES.includes(s.status)) counts[s.status]++;
        if (st.f && st.f !== (live ? "on" : "off") && st.f !== s.status) return;
      }
      if (pinned) { pins.push(s); return; }
      const key = grouped ? id : "";
      if (!m.has(key)) m.set(key, { on: [], off: [], x: new Map() });
      const g = m.get(key);
      if (live) { g.on.push(s); if (o) g.x.set(s, o); }
      else {
        g.off.push(s);
        g.x.set(s, s.sideTime || (s.talked && toValidTs(s.updated)) || D.off.get(k) || toValidTs(ended && ended.get(sidOf(s))?.ended) || toValidTs(s.updated));
      }
    };
    for (const s of projUI.sessions || []) include(s, false);
    for (const s of projSide.extras) if (s.source.hub || !projRowOf(s.source)) include(s, false);
    for (const s of projUI.archived) include(s, true);
    pins.sort((a, b) => pinOrder.get(projSideKey(a)) - pinOrder.get(projSideKey(b)));
    if (D.ready) for (const g of m.values()) {
      g.on.sort((a, b) => compareLiveSession(g.x.get(a), g.x.get(b)));
      g.off.sort((a, b) => g.x.get(b) - g.x.get(a));
    }
    projSide.counts = counts;
    return { m, pins, grouped, focused, counts };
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
    const k = projSideKey(s), title = projTitle(s), o = g?.x.get(s);
    const live = o && typeof o === "object" ? o : null;
    const duty = live && dutyOf(live), st = esc(projStatusLabel(s.status));
    const time = tag && s.project ? `<span class="ps-project">${esc(projSideName(s.project))}</span>`
      : pinned ? "" : live ? projSideSortWhen(live) : projSideWhen(o);
    const detail = s.status === "error" && live?.pane_id && effectiveAgentLastError(live);
    const name = `<span class="ps-name" title="${esc(title)}">${esc(projSideCut(title))}`
      + (detail ? `<small title="${esc(detail)}">${esc(detail)}</small>` : "") + "</span>";
    const kid = `<button type="button" class="ps-kid${s.status === "done" ? " is-unread" : ""}${here ? " is-current" : ""}" ${projSideAct("k", k)}${here ? ' aria-current="page"' : ""}>`
      + `<span class="ps-glyph">${engineGlyph((s.source || s).kind)}</span>${name}`
      + (!s.sideHref && typeof remindBellHTML === "function" ? remindBellHTML(s) : "") + time
      + `<span class="ps-st">${duty ? "" : projDotHTML(s.status, ` role="img" aria-label="${st}" title="${st}"`)}</span></button>`;
    const body = duty ? `<div class="ps-duty">${kid}${dutyButtonHTML(duty, title)}</div>` : kid;
    const tool = (act, cls, text, icon, attrs = "") => `<button type="button" class="square ${cls}" ${projSideAct(act, k)} title="${esc(text)}" aria-label="${esc(text + " · " + title)}"${attrs}>${icon}</button>`;
    const pin = pinned ? tx("side.unpin", "移出加班喵") : tx("side.pin", "加入加班喵");
    const actions = !s.session || s.sideHref ? "" : (s.archived ? "" : tool("pin", "ps-pin", pin, ICON_TOPIC_PIN, ` aria-pressed="${pinned}"`))
      + tool("v", "mini-eye", tx("projects.peek", "只读预览"), PROJ_EYE_SVG)
      + tool("c", "more", tx("projects.more", "更多操作"), PROJ_MORE_SVG, ' aria-haspopup="menu" aria-expanded="false"');
    return ["k" + k, `<div class="entry">${body}${actions}</div>`];
  }

  // An unfiltered group has a single history disclosure. A query lists
  // matches immediately, even in a project with no live sessions.
  function projSideKids(id, g, open, focused, on) {
    const rows = [], visible = new Set(), tag = !id && projSide.scope === null;
    const history = !focused && (!id || g.on.length > 0) && g.off.length > 0;
    const expanded = projSide.off.has(id);
    const push = (s) => {
      visible.add(s);
      if (open) rows.push(projSideEntry(s, on(s), g, false, tag));
    };
    if (open) {
      // Until the first live snapshot every historical row is provisionally on duty.
      const page = projSide.limits.get(id) || PROJ_SIDE_PAGE;
      const draw = (list, limit) => {
        if (list.length <= limit) { list.forEach(push); return 0; }
        list.slice(0, limit).forEach(push);
        const current = list.slice(limit).find(on);
        if (current) push(current);
        return limit ? list.length - limit - Number(!!current) : 0;
      };
      let rest = draw(g.on, projDuty.ready ? Infinity : page);
      if (history) rows.push(["_d", `<button type="button" class="ps-all ps-offt" ${projSideAct("d", id)} aria-expanded="${expanded}">${DUTY_MOON}${esc(tx("side.recent", "下班喵"))} ${g.off.length} ${PROJ_CHEV_SVG}</button>`]);
      rest += draw(g.off, history && !expanded ? 0 : page);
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
    const sig = ["error", "confirm", "done", "work"].find((st) => hid.some((s) => s.status === st));
    const sl = sig && esc(projStatusLabel(sig));
    return `<div class="ps-row${here ? " is-current" : ""}"><a class="ps-main" href="${esc(projSideHash(id))}" ${projSideAct("m", id)}${here ? ' aria-current="page"' : ""}>`
      + `${ico}<span class="ps-name" title="${esc(name)}">${esc(name)}</span>`
      + (sig ? `<span class="ps-st">${projDotHTML(sig, ` role="img" aria-label="${sl}" title="${sl}"`)}</span>` : "") + `</a>${projSideToolsHTML(id, name)}`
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
  function projSideHeader(st, data, on) {
    const host = $("#proj-side-head"), id = projSide.scope, { pins, focused, counts } = data;
    const name = id ? projSideName(id) : tx("side.allProjects", "全部项目");
    const search = tx("side.recentFindAria", "搜索会话");
    const icon = (act, label, svg, active = false) => `<button type="button" class="square${active ? " on" : ""}" ${projSideAct(act, id || "")} title="${esc(label)}" aria-label="${esc(label)}">${svg}</button>`;
    const scope = `<button type="button" class="scope-name" ${projSideAct(id ? "b" : "projects", id || "")} title="${esc(id ? tx("projects.sideBack", "返回项目列表") : name)}">${id ? PROJ_BACK_SVG : ""}<span>${esc(name)}</span>${id ? "" : PROJ_CHEV_SVG}</button>`;
    const ph = id ? tx("projects.sideSearch", "搜索 {name} 会话", { name }) : search;
    const field = `<label class="proj-search">${PROJ_SEARCH_SVG}<input type="search" ${projSideAct("q", id || "")} placeholder="${esc(ph)}" aria-label="${esc(ph)}" autocomplete="off" spellcheck="false"></label>`
      + icon("clear", tx("side.recentFindClose", "清空并关闭搜索"), "×");
    const bar = (st.search ? field : scope + icon("search", search, PROJ_SEARCH_SVG))
      + icon("f", tx("projects.sideFilter", "筛选会话"), PROJ_FILTER_SVG, !!st.f || !projSide.grouped)
      + icon(id ? "n" : "new", tx("projects.launch", "新建会话"), INT_ICONS.plus);
    const chip = (a, text) => `<button type="button" ${projSideAct(a, "")}>${esc(text)} ×</button>`;
    const chips = (id && st.search ? chip("b", name) : "") + (st.f ? chip("s", projSideFilterName(st.f)) : "");
    const rows = [["bar", `<div class="local-top">${bar}</div>`]];
    if (chips || focused) rows.push(["chips", `<div class="ps-chips">${chips}<span>${esc(tx("projects.sessCount", "{n} 个会话", { n: counts[st.f] }))}</span></div>`]);
    if (pins.length) {
      rows.push(["heading", `<div class="ps-ot" title="${esc(tx("side.pinTip", "加班喵会一直留在顶部，闲置时也不自动下班"))}">${ICON_TOPIC_PIN}${esc(tx("side.overtime", "加班喵"))} ${pins.length}</div>`]);
      rows.push(["pins", '<div class="ps-pins"></div>']);
    }
    const quick = ["work", "confirm", "done", "error"].map((f) => {
      const text = esc(projSideFilterName(f));
      return `<button type="button" ${projSideAct("s", f)} aria-pressed="${st.f === f}" title="${text}" aria-label="${text} ${counts[f]}"${!counts[f] && f !== st.f ? " disabled" : ""}>${projDotHTML(f)}${counts[f]}</button>`;
    }).join("");
    rows.push(["quick", `<div class="ps-quick"><span>${esc(tx("side.sessions", "会话"))}</span>${quick}</div>`]);
    projPatch(host, rows);
    const input = host.querySelector("input");
    if (input && input.value !== st.q) input.value = st.q;
    if (pins.length) projPatch(host.querySelector(".ps-pins"), pins.map((s) => projSideEntry(s, on(s), null, true, !id)));
  }

  function projSideTreeDraw(tree, cur) {
    const st = projSideState(), data = projSideGroups(st), { m, grouped, focused, pins } = data;
    const matches = projSideMatches(cur), on = (s) => s.sideHref ? location.hash === s.sideHref : matches(s);
    projSideHeader(st, data, on);
    const rows = [], kids = [], list = projUI.list || [], at = view === "projects" ? projUI.at : "";
    const visible = [...pins];
    const add = (id, name, ico) => {
      const g = m.get(id) || PROJ_SIDE_NONE;
      if (focused && !m.has(id)) return;
      const open = !id || (focused ? !projSide.folded.has(id) : projSide.open?.has(id) ?? (g.on.length > 0 || at === id || g.off.some(on)));
      const shown = projSideKids(id, g, open, focused, on);
      if (id) rows.push(["r" + id, projSideRowHTML(id, name, ico, g, at, shown.visible, open)]);
      if (!open) return;
      visible.push(...g.on, ...g.off);
      rows.push(["g" + id, `<div class="ps-kids${id ? "" : " ps-flat"}" role="group" aria-label="${esc(name)}"></div>`]);
      kids.push(shown.rows);
    };
    if (!projUI.list || !projUI.sessions) rows.push(["_n", projSideNote(projUI.err || projUI.sErr, "")]);
    if (grouped) {
      list.forEach((p) => add(p.id, String(p.name || p.id), projIco(p)));
      add(PROJ_INBOX, tx("projects.inbox", "未归类"), `<span class="proj-ico">${PROJ_INBOX_SVG}</span>`);
    } else if (m.has("")) add("", projSide.scope ? projSideName(projSide.scope) : tx("side.sessions", "会话"));
    if (!rows.length && !pins.length) rows.push(["_n", `<p class="ps-note">${esc(focused ? tx("projects.noMatch", "没有匹配的会话") : tx("projects.sideEmpty", "暂无会话"))}</p>`]);
    projSide.list = visible.filter((s) => !s.sideHref);
    projPatch(tree, rows);
    const boxes = tree.querySelectorAll(".ps-kids");
    kids.forEach((k, i) => projPatch(boxes[i], k));
    const shells = $("#shell-group");
    if (shells) shells.hidden = !!projSide.scope || focused;
  }

  function projSideScope(id) {
    const was = projSide.scope, box = $(".side-scroll");
    if (id === was) return;
    projSideUnpeek();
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
    projSideDraw();
    $(".side-scroll").scrollTop = 0;
  }
  function projSideDraw() {
    const tree = $("#proj-side-tree"), head = $("#proj-side-head");
    if (!tree || !head) return;
    const a = document.activeElement, inside = a && (tree.contains(a) || head.contains(a));
    const f = inside && a.dataset.psA, v = f && a.dataset.ps;
    const sel = f === "q" && [a.selectionStart, a.selectionEnd];
    const mores = () => [...tree.querySelectorAll('[data-ps-a="c"]')], at = f === "c" ? mores().indexOf(a) : -1;
    const cur = projSideCur(), sig = projSideSig(cur);
    if (projSide.scope && projUI.list && !projSideHas(projSide.scope)) projSide.scope = null;
    if (sig && sig !== projSide.cur && projSide.open) {
      const row = projUI.sessions?.find(projSideMatches(cur));
      if (row) projSideSave(new Set(projSide.open).add(row.project || PROJ_INBOX));
    }
    projSide.cur = sig;
    projSideTreeDraw(tree, cur);
    if (typeof syncSplitRow === "function") syncSplitRow();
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
    try {
      const { kind, session, machine } = s;
      const pinned = b.getAttribute("aria-pressed") !== "true";
      const before = projSide.pins;
      const r = await projApi("/api/super/session-pin", { kind, session, machine, pinned });
      if (gen !== projUI.gen) return;
      // Another action or a live frame may already have published a
      // newer list while this request was in flight.
      if (projSide.pins === before) projSide.pins = r.session_pins || [];
      else { resyncLocalState(); return; }
      projSideDraw();
      const box = $("#proj-side-head .ps-pins");
      if (pinned && box) box.scrollTop = 0;
    } catch (err) {
      if (gen === projUI.gen) toast(err.message, "attn");
    } finally { b.disabled = false; }
  }
  // The eye: 11a's preview over whatever page is open (true: from here), stepping through the list as filtered now.
  function projSidePeek(k) {
    const rows = projSide.list || [], s = rows.find((x) => projSessKey(x) === k);
    if (s) projOpenSession(s, rows, true);
  }
  // Going anywhere else from here (a session, a page, a new session, back, the other mode or list) closes that preview.
  function projSideUnpeek() {
    if (typeof projCloseSidePreview === "function") projCloseSidePreview();
  }

  // Called (07d/07e/11a) when the lists, the route, the preview or a reminder change; the focused row survives.
  // The previewed session also goes to 01's seen report (a tick later, as on hashchange), so 好了叫我
  // stays quiet while you read it.
  function projSidePaint() {
    if (typeof syncSeenView === "function") setTimeout(syncSeenView);
    projSideDraw();
    projSidePend();
  }
  // A tab asked from the menu opens once its page did (a tick later, after the route painted it); another navigation drops it.
  function projSidePend() {
    const p = projSide.pend;
    if (!p) return;
    if (location.hash !== p.hash || p.gen !== projUI.gen) { projSide.pend = null; return; }
    if (view !== "projects" || projUI.at !== p.at || !projSideHas(p.at)) return;
    projSide.pend = null;
    setTimeout(() => { if (location.hash === p.hash && p.gen === projUI.gen && view === "projects" && projUI.at === p.at) projSideTabNow(p.tab); });
  }
  function projSideGo(at, tab) {
    const hash = projSideHash(at);
    projSide.pend = tab ? { hash, at, gen: projUI.gen, tab } : null;
    if (location.hash !== hash) location.hash = hash;
  }
  // Activity: 07h's tab on the project's page, from its top.
  function projSideTabNow(tab) {
    paTab(tab);
    const b = $("#projects-body");
    if (b) b.scrollTop = 0;
  }
  function projSideTab(id, tab) {
    projSideUnpeek();
    if (view === "projects" && projUI.at === id && projSideHas(id)) projSideTabNow(tab);
    else projSideGo(id, tab);
  }
  // ＋: 07g's new-session picker set to this project (PROJ_INBOX: uncategorized).
  function projSideNew(id) {
    projSideUnpeek();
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
    (m.querySelector('[aria-checked="true"]') || m.querySelector("button"))?.focus();
  }
  function projSideChoose(v) {
    const at = projSide.menu;
    projSide.pop.hidePopover();
    if (v === "group") {
      projSide.grouped = !projSide.grouped;
      store.set("projSideMode", projSide.grouped ? "project" : "status");
      projSideUnpeek();
      projSideRefilter();
    } else if (at.kind === "f") projSideFilter(v);
    else if (v.startsWith("scope:")) {
      const id = v.slice(6);
      if (at.kind === "new") projSideNew(id);
      else projSideScope(id);
    } else if (v === "create") openProjectModal();
    else if (v === "manage") { projSideUnpeek(); location.hash = "#/projects"; }
    else if (v === "page") { projSideUnpeek(); projSideGo(at.id); }
    else if (v === "all") projSideScope(at.id || null);
    else if (v === "new") projSideNew(at.id);
    else if (v === "settings") { projSideUnpeek(); openProjectModal(at.id); }
    else if (v === "delete") { projSideUnpeek(); deleteProject(at.id); }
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
      projSideDraw();
    } else if (act === "d") {
      if (!projSide.off.delete(id)) projSide.off.add(id);
      projSideDraw();
    } else if (act === "e") { projSide.limits.set(id, Infinity); projSideDraw(); }
    else if (act === "search" || act === "clear") {
      st.search = act === "search";
      if (!st.search) st.q = "";
      projSideRefilter();
      $("#proj-side-head")?.querySelector(st.search ? "input" : '[data-ps-a="search"]')?.focus({ preventScroll: true });
    } else if (act === "s") projSideFilter(id);
    else if (act === "m") projSideScope(id);
    else if (act === "b") projSideScope(null);
    else if (act === "k") {
      projSideUnpeek();
      if (id.startsWith("#/")) location.hash = id;
      else projSideKid(id);
    } else if (act === "v") projSidePeek(id);
    else if (act === "pin") projSidePin(id, el);
    else if (act === "c") projChooseOwner(projSideRow(id), el);
    else if (act === "n") projSideNew(id);
    else if (["o", "f", "projects", "new"].includes(act)) projSideMenu(el, act, id);
  }
  function projSideReset() {
    projSide.pend = projSide.scope = projSide.list = null;
    projSide.scoped.clear();
    projSide.folded.clear();
    projSide.limits.clear();
    projSide.extras = [];
    projSide.pins = [];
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
      ($("#proj-side-head").querySelector(".ps-kid") || $("#proj-side-tree").querySelector(".ps-kid"))?.click();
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
