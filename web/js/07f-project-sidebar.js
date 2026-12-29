  // ───────────────────────────── project sidebar (desktop: by status / by project)
  // The switch above the sidebar list and the "by project" tree, painted from projUI.list and
  // projUI.sessions (07d/07e load them; projSideEnter makes sure they ran; nothing asks on load).
  // Only the mode and the expanded ids are stored, never sessions or titles. A project name opens its page (nothing
  // else); its chevron expands it; its ＋ starts a session there (07g) and its … offers the rest. A session opens itself
  // here, as its own route does (11a projEnterSession); its eye previews it read-only over any page (11a). Nothing sends.
  // "View all" lists a project's (or uncategorized) sessions in the sidebar itself, by day, with a search and a duty or
  // status filter of its own; the page on the right keeps its route, search, tab, drafts and scroll. Back is the tree as left.
  // One row is highlighted, where this tab is: the open session's (followed across views by kind + computer +
  // session, or its conversation's sid), else the open project page's tree row, which then stands in for the 项目 entry (02 asks projSideHere).
  // Each project lists its sessions as the status sidebar does: 上班喵 first in its order, 下班喵 (off duty or ended)
  // behind its own line, by when they last worked; the hub's order until the status lists landed.
  // open: expanded ids (PROJ_INBOX = uncategorized), null until the first paint picks the current or first project;
  // more: ids showing every session on duty, off: ids showing 下班喵's (this tab, until sign-out).
  // top: each mode's sidebar scroll (by project: the tree's). scope: the id listed in full, else null; scoped: each listed
  // id's { q: search, f: filter, top: list scroll } until sign-out; list: its rows as filtered now (the eye's prev / next).
  // pend: a tab (activity) asked for a page not open yet, { hash, at, gen, tab }. Every part is a keyed list
  // (07d projPatch): a paint rewrites only the rows that changed, the rest keep their nodes, focus, input and scroll.
  // cur: the open session it was drawn for (projSideCur, as projSideSig). pop: the … / filter menu, menu: what
  // it is open for { b: its button, kind, id }, shut: its last close (a second click on the button only closes it).
  const PROJ_SIDE_KIDS = 4, PROJ_SIDE_CUT = 80;
  const projSideIds = store.get("projSideOpen", null);
  const projSide = {
    mode: store.get("projSideMode", "") === "project" ? "project" : "status",
    open: Array.isArray(projSideIds) ? new Set(projSideIds.map(String)) : null,
    top: { status: 0, project: 0 }, pend: null, cur: "", more: new Set(), off: new Set(),
    scope: null, scoped: new Map(), list: null, pop: $("#proj-side-menu"), menu: null, shut: null,
  };
  const projSideHash = (id) => "#/projects/" + encodeURIComponent(id);
  const projSideCut = (t) => { const c = [...t]; return c.length > PROJ_SIDE_CUT ? c.slice(0, PROJ_SIDE_CUT).join("") + "…" : t; };
  // Actionable elements: data-ps-a + data-ps (id or session key): m project page, t toggle, a view all, b back, k session,
  // v its preview, c its options (11a's projChooseOwner), n new session, o options, f filter, q the list's search, r retry, e 展开其余 (on duty), d 下班喵,
  // s a segment of the list's filter (data-ps: its value).
  const projSideAct = (a, v) => `data-ps-a="${a}" data-ps="${esc(v)}"`;
  const projSideSig = (cur) => (cur ? cur.k + "\n" + cur.sid : "");

  // Sessions per tree id as the status sidebar has them (projDuty): { on, off, x }, x holding each one's native row
  // on duty. Once its lists landed, on duty by compareLiveSession, then off duty or ended by when they last worked (x:
  // off duty, else its last end, else the hub's time); until then all in the hub's order, none guessed off duty.
  function projSideGroups() {
    if (!projUI.sessions) return null;
    const m = new Map(), D = projDuty, ended = D.ready ? getHistIndex().bySid : null;
    for (const s of projUI.sessions) {
      const id = s.project || PROJ_INBOX, k = projSessKey(s), o = D.on.get(k);
      if (!m.has(id)) m.set(id, { on: [], off: [], x: new Map() });
      const g = m.get(id);
      if (o || !ended) { g.on.push(s); if (o) g.x.set(s, o); continue; }
      g.off.push(s);
      g.x.set(s, (s.talked && toValidTs(s.updated)) || D.off.get(k) || toValidTs(ended.get(sidOf(s))?.ended) || toValidTs(s.updated));
    }
    if (ended) {
      for (const g of m.values()) {
        g.on.sort((a, b) => compareLiveSession(g.x.get(a), g.x.get(b)));
        g.off.sort((a, b) => g.x.get(b) - g.x.get(a));
      }
    }
    return m;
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
  // sid: its conversation (01's sidOf) }, else null; a linked hub's never matches (as 07e's projOf).
  function projSideCur() {
    const id = view === "ext" ? extCur || "" : "";
    const o = view === "pane" ? find(current) : id.startsWith("h:") ? hist.find((x) => x.id === id.slice(2))
      : id.startsWith("s:") ? sessionRefOf(id) : id ? ext.find((x) => x.id === id) : null;
    return o && !o.hub ? { k: projSessKey(o), sid: sidOf(o) } : null;
  }
  // Whether a row is cur's session: by its native session, or by its conversation before it has one.
  function projSideMatches(cur) {
    return (s) => !!cur && (projSessKey(s) === cur.k || (!!cur.sid && sidOf(s) === cur.sid));
  }
  function projSideNote(err, id) {
    return err ? `<p class="ps-note">${esc(err)} <button type="button" class="btn small" ${projSideAct("r", id)}>${esc(tx("projects.retry", "重试"))}</button></p>`
      : `<p class="ps-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`;
  }
  // One line: glyph, title (bold while done and unread), reminder bell, its time, then the status in a fixed slot at the
  // end. One counting down to 下班喵 (11a's dutyOf, on its native row o) leaves the slot empty for its clock-out button,
  // laid over it. moon: off duty, so plain read shows a small moon there (any other status keeps its dot).
  function projSideKidHTML(s, here, time = "", o = null, moon = false) {
    const k = projSessKey(s), title = projTitle(s), duty = o && dutyOf(o), st = esc(projStatusLabel(s.status));
    const ml = moon && s.status === "read" && esc(projSideFilterName("off") + " · " + projStatusLabel("read"));
    const kid = `<button type="button" class="ps-kid${s.status === "done" ? " is-unread" : ""}${here ? " is-current" : ""}" ${projSideAct("k", k)}${here ? ' aria-current="page"' : ""}>`
      + `<span class="ps-glyph">${engineGlyph(s.kind)}</span><span class="ps-name" title="${esc(title)}">${esc(projSideCut(title))}</span>`
      + (typeof remindBellHTML === "function" ? remindBellHTML(s) : "") + time
      + `<span class="ps-st">${duty ? "" : ml ? `<span class="ps-moon" role="img" aria-label="${ml}" title="${ml}">${DUTY_MOON}</span>`
        : projDotHTML(s.status, ` role="img" aria-label="${st}" title="${st}"`)}</span></button>`;
    return duty ? `<div class="ps-duty">${kid}${dutyButtonHTML(duty, title)}</div>` : kid;
  }
  // A session row's …, over its time while the row is hovered or focused; none before it has its native session.
  function projSideKidMore(s) {
    const more = tx("projects.more", "更多操作");
    return s.session ? `<button type="button" class="square more" ${projSideAct("c", projSessKey(s))} aria-haspopup="menu" aria-expanded="false" title="${esc(more)}" aria-label="${esc(more + " · " + projTitle(s))}">${PROJ_MORE_SVG}</button>` : "";
  }
  const projSideEntry = (s, kid) => `<div class="entry">${kid}${projSideKidMore(s)}</div>`;
  // What an open project shows of g: the first few on duty (all once expanded), those off duty once 下班喵 is opened,
  // and the open one (on) in its own group where that hides it.
  function projSideShown(id, g, on) {
    const all = projSide.more.has(id), top = all ? g.on : g.on.slice(0, PROJ_SIDE_KIDS), extra = !all && g.on.slice(PROJ_SIDE_KIDS).find(on);
    const off = projSide.off.has(id) ? g.off : g.off.filter(on);
    return { on: extra ? [...top, extra] : top, off };
  }
  // g: the project's sessions (projSideGroups), or null while they load, as keyed rows: on duty, then 展开其余 (one
  // line), then one line with 下班喵 and 查看全部, then the group 下班喵 shows; off: its rows, with when each last worked.
  function projSideKids(id, g, shown, on) {
    if (!g) return { rows: [["_n", projSideNote(projUI.sErr, id)]], off: [] };
    const n = g.on.length + g.off.length, all = projSide.more.has(id), rest = g.on.length - shown.on.length;
    if (!n) return { rows: [["_n", `<span class="ps-note">${esc(tx("projects.sideEmpty", "暂无会话"))}</span>`]], off: [] };
    const rows = shown.on.map((s) => ["k" + projSessKey(s), projSideEntry(s, projSideKidHTML(s, on(s), projSideSortWhen(g.x.get(s)), g.x.get(s)))]);
    if (all ? g.on.length > PROJ_SIDE_KIDS : rest > 0) {
      rows.push(["_e", `<button type="button" class="ps-all ps-rest" ${projSideAct("e", id)} aria-expanded="${all}">${esc(all ? tx("common.collapse", "收起") : tx("side.liveMore", "展开其余 {n} 个", { n: rest }))} ${PROJ_CHEV_SVG}</button>`]);
    }
    const off = !g.off.length ? "" : `<button type="button" class="ps-all ps-offt" ${projSideAct("d", id)} aria-expanded="${projSide.off.has(id)}">`
      + `${DUTY_MOON}${esc(tx("side.recent", "下班喵"))} ${g.off.length} ${PROJ_CHEV_SVG}</button>`;
    const every = n > PROJ_SIDE_KIDS ? `<button type="button" class="ps-all" ${projSideAct("a", id)}>${esc(tx("projects.sideAll", "查看全部 {n} 个", { n }))} ${PROJ_CHEV_SVG}</button>` : "";
    if (off || every) rows.push(["_f", `<div class="ps-foot">${off}${every}</div>`]);
    if (shown.off.length) rows.push(["_o", `<div class="ps-off" role="group" aria-label="${esc(tx("side.recent", "下班喵"))}"></div>`]);
    return { rows, off: shown.off.map((s) => ["k" + projSessKey(s), projSideEntry(s, projSideKidHTML(s, on(s), projSideWhen(g.x.get(s))))]) };
  }
  // A project's ＋ and …, which take the count's place while its row is hovered or focused (and stay in the list's header).
  function projSideToolsHTML(id, name) {
    const add = tx("projects.launch", "新建会话"), more = tx("projects.sideMore", "项目选项");
    return `<button type="button" class="square" ${projSideAct("n", id)} title="${esc(add)}" aria-label="${esc(add + " · " + name)}">${INT_ICONS.plus}</button>`
      + `<button type="button" class="square more" ${projSideAct("o", id)} aria-haspopup="menu" aria-expanded="false" title="${esc(more)}" aria-label="${esc(more + " · " + name)}">${PROJ_MORE_SVG}</button>`;
  }
  // The row's dot tells of sessions it doesn't show (shown: projSideShown): an error, else a question, else one finished unread.
  function projSideRowHTML(id, name, ico, g, at, shown) {
    const open = projSide.open.has(id), here = id === at;
    const label = open ? tx("projects.sideCollapse", "收起{name}", { name }) : tx("projects.sideExpand", "展开{name}", { name });
    const n = g && g.on.length + g.off.length, num = g ? `<span class="ps-count" title="${esc(tx("projects.sessCount", "{n} 个会话", { n }))}">${n}</span>` : "";
    const vis = new Set([...shown.on, ...shown.off]), hid = g ? [...g.on, ...g.off].filter((s) => !vis.has(s)) : [];
    const sig = ["error", "confirm", "done"].find((st) => hid.some((s) => s.status === st));
    const sl = sig && esc(projStatusLabel(sig));
    return `<div class="ps-row${here ? " is-current" : ""}"><a class="ps-main" href="${esc(projSideHash(id))}" ${projSideAct("m", id)}${here ? ' aria-current="page"' : ""}>`
      + `${ico}<span class="ps-name" title="${esc(name)}">${esc(name)}</span>`
      + (sig ? `<span class="ps-st">${projDotHTML(sig, ` role="img" aria-label="${sl}" title="${sl}"`)}</span>` : "") + `${num}</a>${projSideToolsHTML(id, name)}`
      + `<button type="button" class="ps-toggle" aria-expanded="${open}" aria-label="${esc(label)}" title="${esc(label)}" ${projSideAct("t", id)}>${PROJ_CHEV_SVG}</button></div>`;
  }
  // Projects in list order, then "uncategorized", each row with its open group under it; cur: projSideCur().
  function projSideTreeDraw(tree, cur) {
    const list = projUI.list;
    if (!list) return projPatch(tree, [["_n", projSideNote(projUI.err, "")]]);
    const at = view === "projects" ? projUI.at : "", g = projSideGroups(), on = projSideMatches(cur), rows = [], kids = [];
    if (!projSide.open) projSideSave(new Set([at === PROJ_INBOX || list.some((p) => p.id === at) ? at : list[0]?.id || PROJ_INBOX]));
    const add = (id, name, ico) => {
      const k = g ? g.get(id) || PROJ_SIDE_NONE : null, open = projSide.open.has(id), shown = open && k ? projSideShown(id, k, on) : { on: [], off: [] };
      rows.push(["r" + id, projSideRowHTML(id, name, ico, k, at, shown)]);
      if (!open) return;
      rows.push(["g" + id, `<div class="ps-kids" role="group" aria-label="${esc(name)}"></div>`]);
      kids.push(projSideKids(id, k, shown, on));
    };
    list.forEach((p) => add(p.id, String(p.name || p.id), projIco(p)));
    add(PROJ_INBOX, tx("projects.inbox", "未归类"), `<span class="proj-ico">${PROJ_INBOX_SVG}</span>`);
    projPatch(tree, rows);
    const boxes = tree.querySelectorAll(".ps-kids");
    kids.forEach((k, i) => {
      projPatch(boxes[i], k.rows);
      if (k.off.length) projPatch(boxes[i].querySelector(".ps-off"), k.off);
    });
  }
  function projSideSave(open) {
    projSide.open = open;
    store.set("projSideOpen", [...open]);
  }
  // The open project page has its row in the shown tree.
  function projSideHere() {
    const list = projUI.list;
    return projSide.mode === "project" && projSide.scope === null && view === "projects" && !!list && (projUI.at === PROJ_INBOX || list.some((p) => p.id === projUI.at));
  }

  // ── the full list ("view all")
  function projSideHas(id) {
    return id === PROJ_INBOX || !!projUI.list?.some((p) => p.id === id);
  }
  function projSideName(id) {
    return id === PROJ_INBOX ? tx("projects.inbox", "未归类") : String(projUI.list?.find((p) => p.id === id)?.name || id);
  }
  // The filter's one choice: all, on or off duty (as the tree has them), or a status (done is finished and unread). The
  // segments under the search offer the first four, the menu all but duty; or the archived ones, which no other choice has.
  const PROJ_SIDE_SEGS = ["", "on", "off", "done"], PROJ_SIDE_STS = ["", "work", "confirm", "done", "error", "read", "archived"];
  function projSideFilterName(f) {
    return !f ? tx("projects.sideFAll", "全部") : f === "on" ? tx("projects.sideOn", "上班") : f === "off" ? tx("projects.sideOff", "下班")
      : f === "done" ? tx("projects.sideUnread", "未读") : f === "archived" ? tx("st.archived", "已归档") : projStatusLabel(f);
  }
  function projSideState(id) {
    if (!projSide.scoped.has(id)) projSide.scoped.set(id, { q: "", f: "", top: 0 });
    return projSide.scoped.get(id);
  }
  // The rows that pass st's filter and every search word (07e's projHay), under today / yesterday / their date, each
  // with its time and an eye, keyed (a day's title by the row it heads); sets projSide.list. Off duty is told (and
  // filtered by) only once 11a's lists landed.
  function projSideScopeRows(id, st, cur) {
    projSide.list = null;
    const D = projDuty, duty = st.f === "on" || st.f === "off", away = st.f === "archived";
    if (!projUI.sessions || (duty && !D.ready)) return [["_n", projSideNote(projUI.sessions ? "" : projUI.sErr, id)]];
    const all = (away ? projUI.archived : projUI.sessions).filter((s) => (s.project || PROJ_INBOX) === id);
    const words = st.q.trim().toLowerCase().split(/\s+/).filter(Boolean), ms = words.length ? projMachines() : null;
    const hit = (s) => { const h = projHay(s, ms); return words.every((w) => h.includes(w)); };
    const pass = (s) => !st.f || away || (duty ? D.on.has(projSessKey(s)) === (st.f === "on") : s.status === st.f);
    const rows = projSide.list = all.filter((s) => pass(s) && (!words.length || hit(s)));
    if (!rows.length) return [["_n", `<p class="ps-note">${esc(all.length ? tx("projects.noMatch", "没有匹配的会话") : away ? tx("projects.sideNoArchived", "没有已归档的会话") : tx("projects.sideEmpty", "暂无会话"))}</p>`]];
    const on = projSideMatches(cur), peek = tx("projects.peek", "只读预览");
    const now = new Date(), y = now.getFullYear(), d0 = new Date(y, now.getMonth(), now.getDate()).getTime(), d1 = new Date(y, now.getMonth(), now.getDate() - 1).getTime();
    const p2 = (n) => String(n).padStart(2, "0"), out = [];
    let last = null;
    for (const s of rows) {
      const t = Date.parse(s.updated || ""), d = Number.isFinite(t) ? new Date(t) : null, md = d && { y: d.getFullYear(), m: d.getMonth() + 1, d: d.getDate() };
      const day = !d ? tx("projects.earlier", "更早") : t >= d0 ? tx("projects.today", "今天") : t >= d1 ? tx("projects.yesterday", "昨天")
        : md.y === y ? tx("projects.sideDay", "{m} 月 {d} 日", md) : tx("projects.sideDayY", "{y} 年 {m} 月 {d} 日", md);
      const k = projSessKey(s), o = D.on.get(k);
      if (day !== last) out.push(["d" + k, `<div class="rail-title">${esc(day)}</div>`]);
      last = day;
      out.push(["e" + k, `<div class="entry">${projSideKidHTML(s, on(s), d ? `<time datetime="${esc(s.updated)}">${p2(d.getHours())}:${p2(d.getMinutes())}</time>` : "<time></time>", o, D.ready && !o)}`
        + `<button type="button" class="square mini-eye" ${projSideAct("v", k)} title="${esc(peek)}" aria-label="${esc(peek + " · " + projTitle(s))}">${PROJ_EYE_SVG}</button>${projSideKidMore(s)}</div>`]);
    }
    return out;
  }
  // The list: back, the name (its page), the count shown, ＋ and … (rewritten on a rename); the search and the filter
  // menu's button (lit for a status it lists) and the rows' box, kept, their names set in place (the search's text is
  // set, never written); the segments (the one chosen pressed); then its rows.
  function projSideScopeDraw(tree, cur) {
    const id = projSide.scope, st = projSideState(id), name = projSideName(id), q0 = tree.querySelector(".local-search input");
    const back = tx("projects.sideBack", "返回项目列表"), fn = tx("projects.sideFilter", "筛选会话");
    const ph = id === PROJ_INBOX ? tx("projects.sideSearchInbox", "搜索未归类会话") : tx("projects.sideSearch", "搜索 {name} 会话", { name });
    const mf = PROJ_SIDE_STS.includes(st.f) ? st.f : "", fl = fn + (mf ? " · " + projSideFilterName(mf) : "");
    const seg = PROJ_SIDE_SEGS.map((v) => `<button type="button" ${projSideAct("s", v)} aria-pressed="${v === st.f}">${esc(projSideFilterName(v))}</button>`).join("");
    projPatch(tree, [
      ["t" + id, `<div class="local-top"><button type="button" class="square" ${projSideAct("b", id)} title="${esc(back)}" aria-label="${esc(back)}">${PROJ_BACK_SVG}</button>`
        + `<a class="scope-name" href="${esc(projSideHash(id))}" ${projSideAct("m", id)} title="${esc(name)}"><strong>${esc(name)}</strong></a>`
        + `<span class="ps-count"></span>${projSideToolsHTML(id, name)}</div>`],
      ["q" + id, `<div class="local-search"><label class="proj-search">${PROJ_SEARCH_SVG}<input type="search" ${projSideAct("q", id)} placeholder="${esc(ph)}" aria-label="${esc(ph)}" autocomplete="off" spellcheck="false"></label>`
        + `<button type="button" class="square${mf ? " on" : ""}" ${projSideAct("f", id)} aria-haspopup="menu" aria-expanded="false" title="${esc(fl)}" aria-label="${esc(fl)}">${PROJ_FILTER_SVG}</button></div>`, ""],
      ["s" + id, `<div class="ps-seg" role="group" aria-label="${esc(fn)}">${seg}</div>`],
      ["l" + id, `<div id="all-rows" role="group" aria-label="${esc(name)}"></div>`, ""],
    ]);
    const q = tree.querySelector(".local-search input"), f = tree.querySelector(".local-search .square"), box = tree.querySelector("#all-rows");
    const label = (el, v, attr) => { if (el.getAttribute("aria-label") !== v) { el.setAttribute("aria-label", v); if (attr) el.setAttribute(attr, v); } };
    if (q !== q0) q.value = st.q;
    label(q, ph, "placeholder");
    label(f, fl, "title");
    label(box, name);
    f.classList.toggle("on", !!mf);
    const rows = projSideScopeRows(id, st, cur), n = tree.querySelector(".local-top .ps-count"), num = projSide.list ? String(projSide.list.length) : "";
    if (n.textContent !== num) n.textContent = num;
    projPatch(box, rows);
  }
  function projSideRowsBox() {
    return projSide.mode === "project" && projSide.scope !== null ? $("#proj-side-tree")?.querySelector("#all-rows") || null : null;
  }
  // Where the shown view is scrolled: by status or the tree (the sidebar), or the list (its rows; the sidebar stays put).
  function projSideKeep() {
    const box = $(".side-scroll"), rows = projSideRowsBox();
    if (rows) projSideState(projSide.scope).top = rows.scrollTop;
    else if (box) projSide.top[projSide.mode] = box.scrollTop;
  }
  function projSideRestore() {
    const box = $(".side-scroll"), rows = projSideRowsBox();
    if (box) box.scrollTop = rows ? 0 : projSide.top[projSide.mode];
    if (rows) rows.scrollTop = projSideState(projSide.scope).top;
  }
  // Lists id in full, or (null) goes back to the tree, each where it was left; focus in the tree follows.
  function projSideScope(id) {
    const tree = $("#proj-side-tree"), was = projSide.scope, had = !!tree?.contains(document.activeElement);
    projSideUnpeek();
    if (id === was) return;
    projSideKeep();
    projSide.scope = id;
    projSideDraw();
    projSideRestore();
    if (had) [...tree.querySelectorAll("[data-ps-a]")].find((x) => (id === null ? x.dataset.psA === "m" && x.dataset.ps === was : x.dataset.psA === "b"))?.focus({ preventScroll: true });
  }
  // A new search or filter: the rows from the top.
  function projSideRefilter() {
    projSideDraw();
    const rows = projSideRowsBox();
    if (rows) rows.scrollTop = 0;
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
  function projSideDraw() {
    const tree = $("#proj-side-tree");
    if (tree && projSide.mode === "project") {
      const a = document.activeElement, f = a && tree.contains(a) ? a.dataset?.psA : "", v = f && a.dataset.ps, sel = f === "q" && [a.selectionStart, a.selectionEnd];
      const mores = () => [...tree.querySelectorAll('[data-ps-a="c"]')], at = f === "c" ? mores().indexOf(a) : -1;
      const cur = projSideCur(), sig = projSideSig(cur);
      if (projSide.scope !== null && projUI.list && !projSideHas(projSide.scope)) projSide.scope = null;
      // A session just opened from the full list (its row, or its preview's 打开原会话) is in the tree on back: its
      // project opens, once, so a later collapse sticks.
      if (projSide.scope !== null && sig !== projSide.cur && projSide.list?.some(projSideMatches(cur))) projSideSave(new Set(projSide.open || []).add(projSide.scope));
      projSide.cur = sig;
      if (projSide.scope !== null && projUI.list) projSideScopeDraw(tree, cur);
      else projSideTreeDraw(tree, cur);
      if (typeof syncSplitRow === "function") syncSplitRow();
      // A rewritten row gives the keyboard back to the same control; one gone (archived) from its …, to the next row's.
      const el = f && document.activeElement !== a && ([...tree.querySelectorAll("[data-ps-a]")].find((x) => x.dataset.psA === f && x.dataset.ps === v)
        || (at >= 0 && (mores()[at] || mores().at(-1) || tree.querySelector("[data-ps-a]"))));
      if (el) { el.focus({ preventScroll: true }); if (sel) el.setSelectionRange?.(...sel); }
    }
    // Only the shown list keeps its rows (so a session opened elsewhere meanwhile isn't taken for one chosen there).
    if (projSide.mode !== "project" || projSide.scope === null) projSide.list = null;
    syncNavAct($("#nav-projects"), view === "projects" && !projSideHere());
  }
  // 02's syncSideActive (route changes, sidebar paints): repaint only once the open session changed.
  function projSideFollow() {
    if (projSide.mode === "project" && projSideSig(projSideCur()) !== projSide.cur) projSideDraw();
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
  function projSideToggle(id, on) {
    const open = new Set(projSide.open || []);
    if (on) open.add(id); else open.delete(id);
    projSideSave(open);
    projSidePaint();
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
    const item = (v, label, on) => `<button type="button" ${on === undefined ? 'role="menuitem"' : `role="menuitemradio" aria-checked="${on}"`} data-psm="${v}"><span>${esc(label)}</span></button>`;
    const f = kind === "f" && projSideState(id).f;
    projSide.menu = { b, kind, id };
    m.setAttribute("role", "menu");
    m.setAttribute("aria-label", kind === "f" ? tx("projects.sideFilter", "筛选会话") : projSideName(id));
    m.innerHTML = kind === "f" ? PROJ_SIDE_STS.map((v) => item(v, projSideFilterName(v), v === f)).join("")
      : item("all", tx("projects.sideAllMenu", "查看全部会话")) + item("new", tx("projects.launch", "新建会话")) + (id === PROJ_INBOX ? ""
        : item("activity", tx("projects.paActivity", "活动")) + item("settings", tx("projects.sideSettings", "项目设置"))
          + `<hr role="separator">` + item("delete", tx("projects.del", "删除项目")));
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
    if (at.kind === "f") projSideFilter(at.id, v);
    else if (v === "all") projSideScope(at.id);
    else if (v === "new") projSideNew(at.id);
    else if (v === "settings") { projSideUnpeek(); openProjectModal(at.id); }
    else if (v === "delete") { projSideUnpeek(); deleteProject(at.id); }
    else projSideTab(at.id, v);
  }
  // A list's one filter, from its menu or a segment (s: the list shown).
  function projSideFilter(id, f) {
    projSideState(id).f = f;
    if (projSide.scope === id) projSideRefilter();
  }
  function projSideClick(e) {
    const el = e.target?.closest?.("[data-ps-a]");
    if (!el) return;
    const act = el.dataset.psA, id = el.dataset.ps || "";
    if (act === "m" && (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)) return;
    if (act === "m") e.preventDefault();
    if (act === "r") projSideEnter();
    else if (act === "t") projSideToggle(id, !projSide.open?.has(id));
    else if (act === "e" || act === "d") { const set = act === "e" ? projSide.more : projSide.off; if (!set.delete(id)) set.add(id); projSideDraw(); }
    else if (act === "s" && projSide.scope !== null) projSideFilter(projSide.scope, id);
    else if (act === "m") { projSideUnpeek(); projSideGo(id); }
    else if (act === "a") projSideScope(id);
    else if (act === "b") projSideScope(null);
    else if (act === "k") { projSideUnpeek(); projSideKid(id); }
    else if (act === "v") projSidePeek(id);
    else if (act === "c") projChooseOwner(projSideRow(id), el);
    else if (act === "n") projSideNew(id);
    else if (act === "o" || act === "f") projSideMenu(el, act, id);
  }
  // Sign-out: forget the tree, the lists' searches, filters and scroll, the groups opened, any pending tab and the menu;
  // the mode and expanded ids stay.
  function projSideReset() {
    projSide.pend = projSide.scope = projSide.list = null;
    projSide.scoped.clear();
    projSide.more.clear();
    projSide.off.clear();
    projSide.cur = "";
    const m = projSide.pop;
    if (m?.matches?.(":popover-open")) m.hidePopover();
    if (m) { m.removeAttribute?.("role"); m.removeAttribute?.("aria-label"); m.textContent = ""; }
    projSide.menu = projSide.shut = null;
    projPatch($("#proj-side-tree"), []);
  }
  // Shows a mode, nothing else (at load, the stored one: no paint and no request).
  function projSideShow(mode) {
    projSide.mode = mode;
    $(".side-scroll")?.classList.toggle("is-by-project", mode === "project");
    const tree = $("#proj-side-tree");
    if (tree) tree.hidden = mode !== "project";
    for (const b of $("#proj-side-switch")?.querySelectorAll("[data-proj-mode]") || []) b.setAttribute("aria-pressed", String(b.dataset.projMode === mode));
  }
  function projSideMode(mode) {
    projSideUnpeek();
    projSideKeep();
    projSideShow(mode);
    store.set("projSideMode", mode);
    projSidePaint();
    projSideRestore();
    if (mode === "project") projSideEnter();
  }
  $("#proj-side-switch")?.addEventListener("click", (e) => {
    const mode = e.target?.closest?.("[data-proj-mode]")?.dataset.projMode;
    if ((mode === "project" || mode === "status") && mode !== projSide.mode) projSideMode(mode);
  });
  $("#proj-side-tree")?.addEventListener("click", projSideClick);
  // The list's search: only its rows and count repaint, so typing (and IME) carries on.
  $("#proj-side-tree")?.addEventListener("input", (e) => {
    if (e.target?.dataset?.psA !== "q" || projSide.scope === null) return;
    projSideState(projSide.scope).q = e.target.value || "";
    projSideRefilter();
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
  projSideShow(projSide.mode);
