  // ───────────────────────────── project home (#/projects/<id>: Overview | Resources | Activity)
  // A real project's page gets tabs: an overview (where work last stopped, follow-ups, 07k's latest outputs |
  // 07j's links, working directories), resources (links and all outputs), and one timeline of the project's sessions
  // and Git commits. GET /api/super/project-activity (commits only; sessions
  // stay 07e's project-sessions) runs when the page opens or its directories change, again on the Activity tab
  // once stale, and on refresh (which also asks 07e's sessions again); never polled or tied to repaints.
  // Read-only: no commit is tied to a session. 07e's recorded rows (sessions this project once had and can't
  // list now) and cached commits (a folder not readable now) are history: marked, never shown as live.
  // key: project id + directories the data is for (a change drops data, answers in flight and the dialog);
  // pid: the project tab / filter / limit belong to; hash: the route it was asked on (leaving drops it);
  // seq drops stale answers, at: when the last one landed; sess: the timeline's listed sessions (no recorded
  // rows) by their data-pa-session index; last: the overview's "where work stopped" as written; follow: its follow-ups
  // (data-pa-follow); box: the live section shown (follow-ups or timeline), its rows kept by key, also over 07d's full repaints;
  // refocus: [element, selector] focused before a repaint, restored by paMark.
  // Commit dialog: dSeq drops stale file lists; dc / di the commit shown and its index; from its opener.
  const PA_PAGE = 50, PA_STALE = 15e3, PA_FILES = 300;
  const PA_HASH_RE = /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/i;
  const paUI = {
    key: "", pid: "", hash: "", linked: new Set(), tab: "overview", filter: "all", limit: PA_PAGE, seq: 0, busy: false, at: 0, data: null, err: "", sess: [], last: "", follow: [], box: null, refocus: null,
    dSeq: 0, dc: null, di: -1, files: null, dErr: "", from: null,
  };
  const paDlg = $("#proj-commit");
  const paSha = (c) => c.hash.slice(0, 7);
  const paBase = (p) => String(p).replace(/[\\/]+$/, "").split(/[\\/]/).pop() || p;
  const paNote = (text, role = "", retry = "", title = "") => `<p class="pa-note"${role ? ` role="${role}"` : ""}${title ? ` title="${esc(title)}"` : ""}>${esc(text)}`
    + (retry ? ` <button type="button" class="btn small" ${retry}>${esc(tx("projects.retry", "重试"))}</button>` : "") + `</p>`;
  // 0 today, 1 yesterday, 2 earlier (07e's groups); an unreadable time is earlier.
  function paDay(t) {
    const n = new Date(), d0 = new Date(n.getFullYear(), n.getMonth(), n.getDate()).getTime();
    return t >= d0 ? 0 : t >= new Date(n.getFullYear(), n.getMonth(), n.getDate() - 1).getTime() ? 1 : 2;
  }
  const paTag = (key, fb, tipKey, tipFb) => `<span class="proj-tag" title="${esc(tx(tipKey, tipFb))}">${esc(tx(key, fb))}</span>`;
  const paCachedTip = () => tx("projects.paCachedTip", "目录暂时读不到，这是上次记录的提交");
  function paTimeHTML(iso, t, day) {
    const when = esc(projWhen(t, day)).replace(/^(\d{4})\//, "<small>$1</small>");
    return `<time datetime="${esc(iso || "")}"${Number.isFinite(t) ? ` title="${esc(new Date(t).toLocaleString())}"` : ""}>${when}</time>`;
  }
  // "今天 14:20", "昨天 09:05", "2025/3/2"; "" for an unreadable time.
  function paWhen(t) {
    if (!Number.isFinite(t)) return "";
    const day = paDay(t);
    return [day === 0 ? tx("projects.today", "今天") : day === 1 ? tx("projects.yesterday", "昨天") : "", projWhen(t, day)].filter(Boolean).join(" ");
  }
  const paSh = (title, right = "", count = 0) => `<div class="sh"><h2>${esc(title)}${count ? `<span class="proj-count">${count}</span>` : ""}</h2>${right}</div>`;
  const paLinks = (p, editing) => (typeof projLinksHTML === "function" ? projLinksHTML(p, editing) : "");
  const paOutputs = (p, all) => (typeof projOutputsHTML === "function" ? projOutputsHTML(p, all) : "");
  // Rows for 01's patchKeyedList, judged by their HTML less their index (attr="i", set on a kept node by paPatch), so a row
  // that only moved keeps its node; a shell keeps its node and its own rows (kids) are patched in turn.
  const paRow = (key, html, attr, i) => (attr ? { key, html, sig: html.replace(` ${attr}="${i}"`, ""), at: [attr, String(i)] } : { key, html, sig: html });
  const paShell = (key, html, kids) => ({ key, html, sig: "", kids });

  // From 07e's projDetailHTML for a real project p (all: its sessions or null): the tabs and the open one. The live
  // section (follow-ups, timeline) is written empty: paMark fills it.
  function paDetail(p, all) {
    const dirs = p.directories || [], key = p.id + "\n" + JSON.stringify(dirs.map((d) => [d.machine || "", d.path]));
    paHold();
    if (p.id !== paUI.pid) Object.assign(paUI, { pid: p.id, tab: "overview", filter: "all", limit: PA_PAGE });
    if (key !== paUI.key) {
      paReset();
      Object.assign(paUI, { key, hash: location.hash, linked: new Set(dirs.map((d) => projDirKey(d.machine, d.path))) });
      if (dirs.length) paLoad();
    }
    const t = paUI.tab;
    const tab = (id, key, fb) => `<button type="button" data-pa-tab="${id}" aria-pressed="${t === id}">${esc(tx(key, fb))}${t === id ? '<span class="pa-line"></span>' : ""}</button>`;
    return {
      tabs: `<div class="pa-tabs">${tab("overview", "projects.overview", "概览")}${tab("resources", "projects.resources", "资料")}`
        + `${tab("activity", "projects.paActivity", "活动")}</div>`,
      body: t === "activity" ? `<section class="pa-activity"></section>`
        : t === "resources" ? `<div class="shelf">${paLinks(p, true)}${paOutputs(p, true)}</div>` : paOverviewHTML(p, all),
    };
  }
  // Empty follow-ups move to the secondary column in paOverviewSync.
  function paOverviewHTML(p, all) {
    return `<div class="pa-overview"><div><section>${paSh(tx("projects.lastStop", "上次停在这里"))}${paUI.last = paLastHTML(all)}</section>`
      + `<section class="pa-follow"></section>${paOutputs(p, false)}</div><div>${paLinks(p, false)}`
      + `<section class="pa-dirs">${paSh(tx("projects.sideDirs", "工作目录"))}${projDirsHTML(p)}</section></div></div>`;
  }
  // Where work last stopped: the newest of the page's sessions (ss, null until they land; "continue" opens ss[0]).
  function paLastHTML(ss) {
    const s = ss?.[0];
    if (!s) return ss ? `<p class="pa-hint">${esc(tx("projects.sessNone", "还没有会话"))}</p>`
      : projUI.sErr ? paNote(projUI.sErr, "alert", "data-proj-sretry") : paNote(tx("projects.sessLoading", "正在加载会话…"), "status");
    const t = Date.parse(s.updated || ""), title = projTitle(s), when = paWhen(t);
    return `<div class="pa-last"><h3 title="${esc(title)}">${esc(title)}</h3><p class="pa-last-m"><span class="proj-sg">${engineGlyph(s.kind || "")}</span><span>${esc(projKindName(s.kind))}</span>`
      + (s.branch ? `<span>${PROJ_BRANCH_SVG}<span>${esc(projBranch(s))}</span></span>` : "")
      + (s.machine ? `<span>${esc(projMachineOf(projMachines(), s.machine).name)}</span>` : "")
      + (when ? `<time datetime="${esc(s.updated)}" title="${esc(new Date(t).toLocaleString())}">${esc(when)}</time>` : "")
      + `</p><button type="button" class="btn small" data-pa-resume>${esc(tx("projects.resume", "继续对话"))}<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 12h15m-6-6 6 6-6 6"/></svg></button></div>`;
  }
  // Sessions of this project (ss) waiting for a reply or stopped on an error, by the status sidebar's live status; each opens itself.
  function paFollowItems(ss) {
    const ms = projMachines();
    paUI.follow = (ss || []).filter((s) => s.status === "confirm" || s.status === "error");
    const rows = paUI.follow.map((s, i) => paRow(projSessKey(s), `<li><button type="button" data-pa-follow="${i}">${projDotHTML(s.status)}`
      + `<span>${esc(projTitle(s))}${s.machine ? ` <small>${esc(projMachineOf(ms, s.machine).name)}</small>` : ""}</span>`
      + `<span class="pa-status" data-proj-status="${s.status}">${esc(projStatusLabel(s.status))}</span>${PROJ_CHEV_SVG}</button></li>`, "data-pa-follow", i));
    return [paRow("sh", paSh(tx("projects.follow", "需要跟进"), "", rows.length)), ...(rows.length ? [paShell("ul", "<ul></ul>", rows)]
      : ss ? [paRow("none", `<p class="pa-hint">${esc(tx("projects.followNone", "没有待确认或出错的会话"))}</p>`)] : [])];
  }
  // Drops the data, answers in flight and the commit dialog; all also forgets the page's tab and filter (and 07j's links,
  // 07k's outputs).
  function paReset(all) {
    paUI.seq++;
    Object.assign(paUI, { key: "", hash: "", linked: new Set(), busy: false, at: 0, data: null, err: "", sess: [], last: "", follow: [], box: null, di: -1, from: null });
    if (all) paUI.pid = "";
    if (all && typeof projLinksReset === "function") projLinksReset();
    if (all && typeof projOutputsReset === "function") projOutputsReset();
    if (paDlg?.open) paDlg.close();
    paUI.dSeq++;
    paUI.dc = null;
    if (paDlg) paDlg.innerHTML = "";
  }
  // 07e projQueryReset: back on the overview.
  function paTabReset() { paUI.tab = "overview"; }

  async function paLoad() {
    const seq = ++paUI.seq, project = paUI.pid;
    paUI.busy = true;
    let r = null, fail = null;
    try {
      r = await projApi("/api/super/project-activity?" + new URLSearchParams({ project }));
    } catch (err) { fail = err; }
    if (seq !== paUI.seq) return;
    paUI.busy = false;
    if (fail) paUI.err = fail.message || tx("projects.paFailed", "提交记录读取失败");
    else {
      const ok = (x) => x && typeof x === "object" && typeof x.path === "string" && x.path !== "";
      // Only the project's own directories: a commit's machine + path go back as they are in its detail query.
      const commits = (Array.isArray(r?.commits) ? r.commits : []).filter((c) => ok(c) && PA_HASH_RE.test(String(c.hash)) && paUI.linked.has(projDirKey(c.machine, c.path)))
        .map((c) => ({ machine: String(c.machine || ""), path: c.path, hash: c.hash, title: String(c.title || ""), time: String(c.time || ""), branch: c.branch ? String(c.branch) : "", cached: c.cached === true }))
        .sort((a, b) => (Date.parse(b.time) || 0) - (Date.parse(a.time) || 0));
      const unavailable = (Array.isArray(r?.unavailable) ? r.unavailable : []).filter(ok);
      paUI.data = { project, commits, unavailable, more: r?.more === true, limit: Number(r?.limit) || PA_PAGE };
      paUI.err = "";
      paUI.at = Date.now();
    }
    paPaint();
  }
  // Patches only the open tab's live section (the overview's follow-ups, the timeline), so focus and the page's scroll stay.
  function paPaint() {
    paHold();
    paMark(true);
  }
  function paFocusSel(a) {
    if (!a?.hasAttribute || !$("#projects-body")?.contains?.(a)) return "";
    const n = ["data-pa-tab", "data-pa-filter", "data-pa-commit", "data-pa-session", "data-pa-refresh", "data-pa-resume", "data-pa-follow"].find((x) => a.hasAttribute(x));
    return n ? `[${n}="${a.getAttribute(n)}"]` : "";
  }
  function paHold() {
    const a = document.activeElement, sel = paFocusSel(a);
    paUI.refocus = sel ? [a, sel] : null;
  }
  // Fills the live section by key from one read of the page's sessions; on the overview, where work stopped follows the
  // same first row. A section 07d just wrote empty gives way to the one kept from before (this page and tab only: a reset
  // drops it), so unchanged rows keep their nodes over full repaints too.
  function paFill(el) {
    const kept = paUI.box, ss = projScope(), act = paUI.tab === "activity";
    if (kept && kept !== el && !kept.isConnected && kept.className === el.className) {
      el.replaceWith(kept);
      el = kept;
    }
    paPatch(paUI.box = el, act ? paActivityItems(ss) : paFollowItems(ss));
    if (!act) paOverviewSync(el, ss);
    return el;
  }
  // Keep the live list in place unless it crosses between empty and actionable.
  function paOverviewSync(follow, ss) {
    const last = $(".pa-overview section"), anchor = paUI.follow.length ? last : $(".pa-dirs");
    if (anchor && anchor.parentElement !== follow.parentElement) {
      if (paUI.follow.length) anchor.after(follow);
      else anchor.before(follow);
    }
    const h = paLastHTML(ss), el = last?.lastElementChild;
    if (h === paUI.last || !el) return;
    paUI.last = h;
    el.outerHTML = h;
  }
  function paPatch(box, items) {
    patchKeyedList(box, items, 0);
    let el = box.firstElementChild;
    for (const it of items) {
      if (!el) return;
      if (it.kids) paPatch(el, it.kids);
      else if (it.at) {
        const [a, v] = it.at, t = el.hasAttribute(a) ? el : el.querySelector(`[${a}]`);
        if (t.getAttribute(a) !== v) t.setAttribute(a, v);
      }
      el = el.nextElementSibling;
    }
  }
  // Fill the open tab and restore keyboard focus if repainting moved it.
  function paMark(fill) {
    const act = paUI.tab === "activity";
    const box = view === "projects" && projUI.at === paUI.pid && (act || paUI.tab === "overview") ? $("#projects-body")?.querySelector?.(act ? ".pa-activity" : ".pa-follow") : null;
    if (box && (fill || box !== paUI.box)) paFill(box);
    const f = paUI.refocus, a = document.activeElement;
    paUI.refocus = null;
    if (f && (!a || a === document.body || !a.isConnected)) (f[0].isConnected ? f[0] : $("#projects-body")?.querySelector?.(f[1]))?.focus?.();
  }

  // Loading, a failed ask (older results stay), folders not read (offline computers, older nodes) and the per-repo cap.
  function paCommitNotes() {
    const d = paUI.data;
    if (!d) return [paRow("nc", paUI.err ? paNote(tx("projects.paFailedMsg", "提交记录读取失败：{msg}", { msg: paUI.err }), "alert", "data-pa-refresh")
      : paNote(tx("projects.paLoading", "正在读取提交…"), "status"))];
    const out = [];
    if (paUI.err) out.push(paRow("nc", paNote(tx("projects.paStale", "刷新失败，显示的是上次的结果：{msg}", { msg: paUI.err }), "alert", "data-pa-refresh")));
    else if (d.unavailable.length) {
      const ms = projMachines(), n = d.unavailable.length, off = d.unavailable.every((u) => !projMachineOf(ms, u.machine || "").online);
      const where = d.unavailable.map((u) => [projMachineOf(ms, u.machine || "").name || tx("projects.dirLocal", "Hub"), u.path].join(" · ")).join("\n");
      out.push(paRow("nc", paNote(off ? tx("projects.paOffline", "电脑离线，暂时读不到 {n} 个目录的提交", { n }) : tx("projects.paUnavailable", "暂时读不到 {n} 个目录的提交", { n }), "", "data-pa-refresh", where)));
    }
    if (d.more) out.push(paRow("cap", paNote(tx("projects.paCap", "每个仓库只显示最近 {n} 条提交", { n: d.limit }))));
    return out;
  }
  // A listed session (x.s) opens itself here (11a projEnterSession); a recorded one (x.r) is history only: no status,
  // never opened, focusable only by script ("show more" moves focus to the first new row).
  function paItem(x, day, ms, multi, mMulti) {
    const s = x.s || x.r;
    if (s) {
      const title = projTitle(s), st = s.status || "";
      const where = [s.cwd || "", s.machine ? projMachineOf(ms, s.machine).name : ""].filter(Boolean).join(" · ");
      return paRow((x.s ? "s:" : "r:") + projSessKey(s), (x.s ? `<button type="button" class="pa-item" data-pa-session="${x.si}">` : `<div class="pa-item" tabindex="-1">`) + paTimeHTML(s.updated, x.t, day)
        + `<span class="pa-node" title="${esc(projKindName(s.kind))}">${engineGlyph(s.kind || "")}</span>`
        + `<span class="pa-info"><b title="${esc(title)}">${esc(title)}</b><small>`
        + (x.r ? paTag("projects.paRecorded", "历史记录", "projects.paRecordedTip", "过去记录的会话信息，原会话现在不在这个项目里或已不可用") : "")
        + (s.branch ? `<span>${PROJ_BRANCH_SVG}<span>${esc(projBranch(s))}</span></span>` : "")
        + (where ? `<span class="mono" title="${esc(where)}">${esc(where)}</span>` : "") + `</small></span>`
        + (x.s && st ? `<span class="pa-status" data-proj-status="${esc(st)}">${projDotHTML(st)}${esc(projStatusLabel(st))}</span>` : "")
        + (x.s ? `</button>` : `</div>`), x.s && "data-pa-session", x.si);
    }
    const c = x.c, m = projMachineOf(ms, c.machine), name = m.name || tx("projects.dirLocal", "Hub");
    const src = multi ? [mMulti ? name : "", paBase(c.path)].filter(Boolean).join(" · ") : "";
    return paRow(["c", c.machine, c.path, c.hash].join("\n"), `<button type="button" class="pa-item" data-pa-commit="${x.i}">${paTimeHTML(c.time, x.t, day)}<span class="pa-node is-commit"></span>`
      + `<span class="pa-info"><b title="${esc(c.title)}">${esc(c.title || paSha(c))}</b><small><span class="mono">${esc(paSha(c))}</span>`
      + (c.cached ? paTag("projects.paCached", "上次记录", "projects.paCachedTip", "目录暂时读不到，这是上次记录的提交") : "")
      + (c.branch ? `<span>${PROJ_BRANCH_SVG}<span>${esc(projBranch(c))}</span></span>` : "")
      + (src ? `<span title="${esc(name + " · " + c.path)}">${esc(src)}</span>` : "") + `</small></span></button>`, "data-pa-commit", x.i);
  }
  // 07e's recorded rows of this project; one the page lists again (moved back, restored) stays out.
  function paRecorded(ss) {
    if (!ss) return [];
    const live = new Set(ss.map(projSessKey));
    return projUI.recorded.filter((s) => s.project === paUI.pid && !live.has(projSessKey(s)));
  }
  // Sessions (07e's ss, no search or filters, then the recorded ones) and commits, newest first, by day, PA_PAGE more at a time.
  function paActivityItems(ss) {
    const rs = paRecorded(ss), d = paUI.data, cs = d ? d.commits : [], f = paUI.filter, items = [];
    if (f !== "commits") {
      for (const s of ss || []) items.push({ s, t: Date.parse(s.updated || "") });
      for (const r of rs) items.push({ r, t: Date.parse(r.updated || "") });
    }
    if (f !== "sessions") cs.forEach((c, i) => items.push({ c, i, t: Date.parse(c.time) }));
    items.sort((a, b) => (b.t || 0) - (a.t || 0));
    let si = 0;
    for (const x of items) if (x.s) x.si = si++;
    paUI.sess = items.filter((x) => x.s).map((x) => x.s);
    const ns = (ss || []).length + rs.length, n = { all: ns + cs.length, sessions: ns, commits: cs.length };
    const chip = (k, key, fb) => paRow(k, `<button type="button" data-pa-filter="${k}" aria-pressed="${f === k}">${esc(tx(key, fb))}<span>${n[k]}</span></button>`);
    const busy = (paUI.busy && paUI.data) || (projUI.sBusy && projUI.sessions);
    const out = [paShell("bar", '<div class="pa-toolbar"></div>', [
      paShell("f", '<div class="pa-filter"></div>', [chip("all", "projects.paAll", "全部"), chip("sessions", "projects.sessions", "会话"), chip("commits", "projects.paCommits", "提交")]),
      paRow("r", `<button type="button" class="btn small" data-pa-refresh aria-keyshortcuts="R" title="${esc(tx("projects.paRefreshTip", "刷新活动 (R)"))}"${busy ? ' aria-busy="true"' : ""}>`
        + `${esc(busy ? tx("projects.paRefreshing", "刷新中…") : tx("projects.paRefresh", "刷新"))}</button>`)])];
    if (f !== "commits" && !ss) out.push(paRow("ns", projUI.sErr ? paNote(projUI.sErr, "alert", "data-proj-sretry") : paNote(tx("projects.sessLoading", "正在加载会话…"), "status")));
    const dirs = paUI.linked.size;
    if (f !== "sessions") out.push(...(dirs ? paCommitNotes() : [paRow("nc", paNote(tx("projects.paNoDirs", "关联工作目录后，这里会显示 Git 提交")))]));
    if (!items.length) {
      const cDone = !dirs || (d && !paUI.err && !d.unavailable.length);
      const done = f === "sessions" ? !!ss : f === "commits" ? dirs && cDone : ss && cDone;
      const none = f === "sessions" ? tx("projects.sessNone", "还没有会话") : f === "commits" ? tx("projects.paNoCommits", "还没有提交") : tx("projects.paNone", "还没有活动");
      if (done) out.push(paRow("none", paNote(none)));
      return out;
    }
    const days = [tx("projects.today", "今天"), tx("projects.yesterday", "昨天"), tx("projects.earlier", "更早")], groups = [[], [], []];
    for (const x of items) groups[paDay(x.t)].push(x);
    const ms = projMachines(), multi = new Set(cs.map((c) => c.machine + "\n" + c.path)).size > 1, mMulti = new Set(cs.map((c) => c.machine)).size > 1;
    let shown = 0;
    groups.forEach((g, day) => {
      const k = Math.min(g.length, paUI.limit - shown);
      if (k <= 0) return;
      out.push(paRow("d" + day, `<h3 class="proj-day">${esc(days[day])} <span class="proj-count">${g.length}</span></h3>`),
        paShell("t" + day, '<div class="pa-time"></div>', g.slice(0, k).map((x) => paItem(x, day, ms, multi, mMulti))));
      shown += k;
    });
    if (items.length > shown) out.push(paRow("more", `<button type="button" class="btn small proj-more-rows" data-pa-more>${esc(tx("projects.paShowMore", "查看更多（还有 {n} 条）", { n: items.length - shown }))}</button>`));
    return out;
  }

  function paTab(t) {
    if (!["overview", "resources", "activity"].includes(t) || !paUI.pid) return;
    if (t === "activity" && paUI.linked.size && !paUI.busy && Date.now() - paUI.at > PA_STALE) paLoad();
    // Measure the visible underline, even mid-transition. Live repaints never start a tab animation.
    const from = t !== paUI.tab && $(".pa-line")?.getBoundingClientRect();
    paUI.tab = t;
    renderProjects();
    const line = from && $(".pa-line");
    if (!line?.animate || !from.width) return;
    const to = line.getBoundingClientRect();
    if (!to.width) return;
    const easing = "cubic-bezier(.22, 1, .36, 1)";
    line.animate([{ transform: `translateX(${from.left - to.left}px) scaleX(${from.width / to.width})` }, { transform: "none" }], { duration: 230, easing });
    $(".pa-tabs + *")?.animate([{ opacity: .5, transform: "translateY(4px)" }, {}], { duration: 200, easing });
  }
  // On the Activity tab also asks again for 07e's sessions (with the recorded rows), so it works without directories.
  function paRefresh() {
    if (paUI.tab === "activity" && !projUI.sBusy) loadSessions();
    if (paUI.linked.size && !paUI.busy) paLoad();
    paPaint();
  }

  // ── commit details: the files come from GET /api/super/project-commit, with only the listed commit's own
  // project, computer, path and hash.
  function paMetaHTML() {
    const c = paUI.dc, t = Date.parse(c.time), m = projMachineOf(projMachines(), c.machine);
    const row = (key, fb, html) => `<dt>${esc(tx(key, fb))}</dt><dd>${html}</dd>`;
    return `<dl class="pa-meta">` + row("projects.paHash", "提交", `<span class="mono">${esc(c.hash)}</span>`)
      + (c.branch ? row("projects.paBranch", "分支", `${PROJ_BRANCH_SVG}<span>${esc(projBranch(c))}</span><small>${esc(tx("projects.paBranchNote", "包含这个提交的工作树分支之一，不一定是提交时所在的分支"))}</small>`) : "")
      + row("projects.paTime", "时间", Number.isFinite(t) ? `<time datetime="${esc(c.time)}">${esc(new Date(t).toLocaleString())}</time>` : "—")
      + row("projects.paWhere", "目录", `<span class="proj-dot${m.online ? " is-on" : ""}"></span>${esc(m.name || tx("projects.dirLocal", "Hub"))} · <span class="mono" title="${esc(c.path)}">${esc(c.path)}</span>`
        + (c.cached ? `<small>${esc(paCachedTip())}</small>` : ""))
      + `</dl>`;
  }
  function paFilesHTML() {
    if (paUI.dErr) return paNote(tx("projects.paFilesFailed", "改动读取失败：{msg}", { msg: paUI.dErr }), "alert", "data-pa-files");
    const fs = paUI.files;
    if (!fs) return paNote(tx("projects.paFilesLoading", "正在读取改动…"), "status");
    if (!fs.length) return paNote(tx("projects.paEmptyCommit", "空提交，没有改动文件"));
    let add = 0, del = 0, bin = 0;
    for (const f of fs) { if (f.binary) bin++; else { add += f.added; del += f.deleted; } }
    const binTag = (text) => `<span class="pa-bin">${esc(text)}</span>`;
    const nums = (a, d) => `<span class="pa-add">+${a}</span><span class="pa-del">−${d}</span>`;
    return `<div class="pa-stats"><b>${esc(tx("projects.paFiles", "改动 {n} 个文件", { n: fs.length }))}</b>${nums(add, del)}${bin ? binTag(tx("projects.paBinaryN", "{n} 个二进制文件", { n: bin })) : ""}</div>`
      + `<ul class="pa-files">${fs.slice(0, PA_FILES).map((f) => `<li><span class="mono" title="${esc(f.path)}">${esc(f.path)}</span>${f.binary ? binTag(tx("projects.paBinary", "二进制")) : nums(f.added, f.deleted)}</li>`).join("")}</ul>`
      + (fs.length > PA_FILES ? paNote(tx("projects.paFilesCut", "只列出前 {n} 个文件", { n: PA_FILES })) : "");
  }
  function paCommitOpen(i, from) {
    const c = paUI.data?.commits[i];
    if (!paDlg || !c) return;
    const close = tx("common.close", "关闭");
    paUI.dSeq++;
    Object.assign(paUI, { dc: c, di: i, from: from || document.activeElement, files: null, dErr: "" });
    paDlg.innerHTML = `<header class="sheet-head"><h3 id="pa-title" title="${esc(c.title)}">${esc(c.title || paSha(c))}</h3>`
      + `<button type="button" class="icon-btn" data-pa-close aria-label="${esc(close)}" title="${esc(close)}">${PROJ_X_SVG}</button></header>`
      + `<div class="sheet-body">${paMetaHTML()}${paFilesHTML()}</div>`
      + `<footer class="sheet-foot"><button type="button" class="btn" data-pa-close>${esc(close)}</button></footer>`;
    if (!paDlg.open) paDlg.showModal();
    paDlg.querySelector?.("[data-pa-close]")?.focus?.();
    paFiles();
  }
  async function paFiles() {
    const seq = ++paUI.dSeq, c = paUI.dc, project = paUI.data?.project;
    if (!c || !project) return;
    paUI.files = null;
    paUI.dErr = "";
    paCommitPaint();
    let r = null, fail = null;
    try {
      r = await projApi("/api/super/project-commit?" + new URLSearchParams({ project, machine: c.machine, path: c.path, hash: c.hash }));
    } catch (err) { fail = err; }
    if (seq !== paUI.dSeq) return;
    const num = (v) => Math.max(0, Math.trunc(Number(v)) || 0);
    if (fail) paUI.dErr = fail.message || tx("projects.paFailed", "提交记录读取失败");
    else paUI.files = (Array.isArray(r?.files) ? r.files : []).filter((f) => f && typeof f.path === "string")
      .map((f) => ({ path: f.path, added: num(f.added), deleted: num(f.deleted), binary: f.binary === true }));
    paCommitPaint();
  }
  // Only the body changes, so the close buttons keep focus; a focused retry hands it to the close button.
  function paCommitPaint() {
    const box = paDlg?.querySelector?.(".sheet-body");
    if (!box || !paUI.dc) return;
    const lost = box.contains?.(document.activeElement);
    box.innerHTML = paMetaHTML() + paFilesHTML();
    if (lost) paDlg.querySelector?.("[data-pa-close]")?.focus?.();
  }

  $("#projects-body")?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-pa-tab], [data-pa-filter], [data-pa-refresh], [data-pa-more], [data-pa-commit], [data-pa-session], [data-pa-resume], [data-pa-follow]");
    const d = b?.dataset;
    if (!d) return;
    if (d.paTab !== undefined) paTab(d.paTab);
    else if (d.paResume !== undefined) { const s = projScope()?.[0]; if (s) projEnterSession(s); }
    else if (d.paFollow !== undefined) { const s = paUI.follow[+d.paFollow]; if (s) projEnterSession(s); }
    else if (d.paFilter !== undefined) {
      if (!["all", "sessions", "commits"].includes(d.paFilter)) return;
      const changed = paUI.filter !== d.paFilter;
      paUI.filter = d.paFilter;
      paUI.limit = PA_PAGE;
      paPaint();
      if (changed) for (const group of paUI.box.querySelectorAll(".pa-time")) group.animate?.([{ opacity: .6 }, { opacity: 1 }], 160);
    } else if (d.paRefresh !== undefined) paRefresh();
    else if (d.paMore !== undefined) {
      const from = paUI.limit;
      paUI.limit += PA_PAGE;
      paPaint();
      $("#projects-body")?.querySelectorAll?.(".pa-activity .pa-item")?.[from]?.focus?.();
    } else if (d.paCommit !== undefined) paCommitOpen(+d.paCommit, b);
    else if (d.paSession !== undefined) {
      const s = paUI.sess[+d.paSession];
      if (s) projEnterSession(s);
    }
  });
  paDlg?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-pa-close], [data-pa-files]");
    if (b?.dataset.paFiles !== undefined) paFiles();
    else if (b) paDlg.close();
  });
  // Escape and the close buttons land here ("close" is queued: a reopened dialog stays). A reset (di -1) moves no focus.
  paDlg?.addEventListener("close", () => {
    if (paDlg.open) return;
    const from = paUI.from, i = paUI.di;
    paUI.dSeq++;
    Object.assign(paUI, { dc: null, di: -1, files: null, dErr: "", from: null });
    paDlg.innerHTML = "";
    if (i < 0) return;
    if (from?.isConnected) from.focus?.();
    else $("#projects-body")?.querySelector?.(`[data-pa-commit="${i}"]`)?.focus?.();
  });
  // Another route (also back / forward with the dialog open) drops the page's data; coming back asks again.
  addEventListener("hashchange", () => { if (paUI.key && location.hash !== paUI.hash) paReset(true); });
  // R refreshes the commits on the Activity tab, outside fields and dialogs.
  addEventListener("keydown", (e) => {
    if ((e.key !== "r" && e.key !== "R") || e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented || e.isComposing || e.keyCode === 229) return;
    const t = e.target;
    if (view !== "projects" || paUI.tab !== "activity" || !paUI.key || t?.isContentEditable || t?.closest?.("input, textarea, select, dialog")) return;
    e.preventDefault();
    paRefresh();
  });
