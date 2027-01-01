  // ───────────────────────────── projects (#/projects)
  // This hub's own project list. One dialog creates and edits; the list (and the sessions, see
  // 07e) loads when the page opens and is patched from save answers (no background polling).
  // The overview lists projects plus a virtual "uncategorized" entry; #/projects/<id> is a project page.
  const PROJ_NAME_MAX = 32, PROJ_DESC_MAX = 60, PROJ_PAGE = 100;
  const projFolderSVG = (front = "") => `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 7.5a2 2 0 0 1 2-2h3.8l2 2.2h7.2a2 2 0 0 1 2 2v7.8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/>${front}</svg>`;
  const PROJ_FOLDER_SVG = projFolderSVG();
  const PROJ_OPEN_FOLDER_SVG = projFolderSVG('<path class="proj-flap" d="M4 17.8 5.7 11.6Q6 10.5 7 10.5h13q1.2 0 .9 1.5l-1.3 5.1Q19.2 19 17.7 19H5.9Q4 19 4 17.8Z"/>');
  const SESSION_PC_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="13" rx="2"/><path d="M12 17v3M8 20h8"/></svg>';
  const PROJ_BRANCH_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6.5" cy="5.5" r="2"/><circle cx="6.5" cy="18.5" r="2"/><circle cx="17.5" cy="7.5" r="2"/><path d="M6.5 7.5v9M17.5 9.5c0 4.5-11 2.5-11 7"/></svg>`;
  const PROJ_CHEV_SVG = `<svg class="proj-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M9.5 6.5l5.5 5.5-5.5 5.5"/></svg>`;
  const PROJ_X_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>`;
  const PROJ_CHAT_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5.5 5h13a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H11l-4.5 3.5V17h-1a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2z"/></svg>`;
  const PROJ_INBOX_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 13.5l2.3-7.1A2 2 0 0 1 8.2 5h7.6a2 2 0 0 1 1.9 1.4l2.3 7.1v4.5a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2z"/><path d="M4 13.5h4.5l1.2 2.2h4.6l1.2-2.2H20"/></svg>`;
  const PROJ_EDIT_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4.5 19.5l.9-4.1L15.6 5.2a1.9 1.9 0 0 1 2.7 0l.5.5a1.9 1.9 0 0 1 0 2.7L8.6 18.6z"/><path d="M13.8 7l3.2 3.2"/></svg>`;
  // list: null until the first load lands. seq drops stale loads. dlgSeq bumps on every
  // dialog open/close so a late save answer never touches a newer dialog; busy = dlgSeq in flight, 0 for none, so dlgSeq starts at 1.
  // gen bumps on sign-out so answers from the old session are dropped.
  // Dialog draft: dirs [{ machine, path, removed }] (a removal stays undoable until saved), dirs0 the
  // saved list as JSON; autoName the name a new project took from its directory. info caches
  // GET /api/project-dir for this dialog by machine + path (as typed
  // and canonical) as { p: promise, v: answer once landed }; wtOpen holds rows showing their worktrees.
  // Page (07e): at is the route ("" overview, "inbox", or a project id); sessions (null until loaded),
  // archived (put away by hand, 11a's archiveSession) and roots (and recorded, 07h's history rows) come from GET /api/super/project-sessions (sSeq drops stale answers, sBusy while in flight;
  // sPend counts answers in a row whose talk times were still being read, sTimer asks again for them);
  // sessions are the hub's rows as shown now (07e projLiveRows: a live one's status and title on a copy);
  // sBase is the sidebar's last network list, before filtering or live overlays. sEdited marks a
  // local move or archive to reconcile even when that list turns out not to have changed.
  // q / kinds / sts / fOpen / limit are the list's search, filters and batch; rows the filtered order
  // on screen; rootOpen the page's directories showing their worktrees.
  // Live rows (07e, 11a): idx maps each listed row's conversation (sid, the ids merged into it) and native session
  // to its index in indexed, the sessions array it was built for; over keeps the hub's row under each one shown live
  // (and the last live title it had); facts what the session store last listed live (11a projLive); seen each
  // native session's status as last compared (07e projAsk, null until an index's first pass).
  // Sidebar (07f, 11a): pBusy is the seq of a project load in flight (0 none);
  // sDirty: a listed session's status changed by status (07e projAsk), cleared by the next session load.
  // fresh: pane_id of the session just started from this page (07g) until its row lands (07e loadSessions,
  // highlighted by that one paint); a route change drops it.
  // onRepaint: what a later module does after the lists change (07g's new-session page), set once that
  // module has run, so a repaint during boot never reaches its state.
  const projUI = {
    list: null, err: "", seq: 0, pBusy: 0, dlgSeq: 1, busy: 0, editId: "", gen: 0, dirs: [], dirs0: "[]", info: new Map(), wtOpen: new Set(), autoName: "",
    at: "", sessions: null, archived: [], roots: [], recorded: [], sErr: "", sSeq: 0, sBusy: false, sDirty: false, sPend: 0, sTimer: 0, q: "", kinds: new Set(), sts: new Set(), fOpen: false, limit: PROJ_PAGE, rows: [], rootOpen: new Set(), fresh: "",
    idx: null, indexed: null, over: new Map(), facts: [], seen: null, liveReady: null, sBase: null, sEdited: false,
    onRepaint: null,
  };
  const projModal = $("#proj-modal"), projForm = $("#proj-form");
  const projLen = (s) => [...s].length;
  // Same rule as the hub: trimmed, ASCII letters case-folded.
  const projKey = (s) => String(s || "").trim().replace(/[A-Z]/g, (c) => c.toLowerCase());
  const projApi = (path, body) => api(path, { body, local: true });
  // A list's rows ([key, html, sig = html]) through 01's patchKeyedList: only a changed row is rewritten, the rest keep
  // their nodes (focus, input, scroll). Shared by the pages (07d, 07e) and the sidebar's tree (07f).
  const projPatch = (box, rows) => box && patchKeyedList(box, rows.map(([key, html, sig = html]) => ({ key, html, sig })), 0);
  // First problem with a draft as { field, msg }, or null; quiet skips "empty name" while typing.
  function projCheck(name, desc, quiet = false) {
    const bad = (field, key, fb, vars) => ({ field, msg: tx(key, fb, vars) });
    if (!name) return quiet ? null : bad("name", "projects.errNameEmpty", "请填写项目名称");
    if (projLen(name) > PROJ_NAME_MAX) return bad("name", "projects.errNameLong", "名称最多 {n} 个字", { n: PROJ_NAME_MAX });
    const k = projKey(name);
    if ((projUI.list || []).some((p) => p.id !== projUI.editId && projKey(p.name) === k)) return bad("name", "projects.errDup", "已有同名项目");
    if (projLen(desc) > PROJ_DESC_MAX) return bad("desc", "projects.errDescLong", "简介最多 {n} 个字", { n: PROJ_DESC_MAX });
    return null;
  }
  function projErrText(err) {
    if (err?.code === "project_directory") return err.message || tx("projects.saveFailed", "保存失败，请重试");
    if (err?.status === 409) return tx("projects.errDup", "已有同名项目");
    if (err?.status === 404) return tx("projects.errGone", "这个项目已不存在");
    return err?.message || tx("projects.saveFailed", "保存失败，请重试");
  }

  const projNumHTML = (n, label) => `<span class="proj-dn${n ? "" : " is-empty"}" title="${esc(label)}"><span aria-hidden="true">${n}</span><span class="visually-hidden">${esc(label)}</span></span>`;
  // Sessions per project id ("" = uncategorized), or null until the sessions land.
  function projCounts() {
    if (!projUI.sessions) return null;
    const m = new Map();
    for (const s of projUI.sessions) m.set(s.project || "", (m.get(s.project || "") || 0) + 1);
    return m;
  }
  const projSessNum = (counts, id) => {
    const n = counts?.get(id) || 0;
    // Reserve the session column while its request is pending, without reporting a zero.
    return counts ? projNumHTML(n, tx("projects.sessCount", "{n} 个会话", { n })) : '<span aria-hidden="true"></span>';
  };
  // Colored by n, the order it was made in, so it keeps its color when another is deleted.
  const projIco = (p, svg = PROJ_FOLDER_SVG) => `<span class="proj-ico proj-c${(p.n - 1) % 6}">${svg}</span>`;
  // The row links to the project page; editing stays its own button on the right.
  function projRowHTML(p, counts) {
    const desc = p.description || "", edit = tx("projects.edit", "编辑项目");
    const n = Array.isArray(p.directories) ? p.directories.length : 0;
    return `<div class="proj-item"><a class="proj-row" href="#/projects/${esc(encodeURIComponent(p.id))}">`
      + projIco(p, PROJ_OPEN_FOLDER_SVG)
      + `<span class="proj-nm"><b>${esc(p.name)}</b>${desc ? `<small>${esc(desc)}</small>` : ""}</span>`
      + `<span class="proj-nums">${projSessNum(counts, p.id)}${projNumHTML(n, tx("projects.dirCount", "{n} 个工作目录", { n }))}</span></a>`
      + `<button type="button" class="icon-btn proj-edit" data-proj-edit="${esc(p.id)}" title="${esc(edit)}" aria-label="${esc(edit + " · " + p.name)}">${PROJ_EDIT_SVG}</button></div>`;
  }
  // The virtual "uncategorized" entry, always under the projects (also when there are none).
  function projInboxHTML(counts) {
    return `<div class="proj-item"><a class="proj-row" href="#/projects/inbox">`
      + `<span class="proj-ico">${PROJ_INBOX_SVG}</span>`
      + `<span class="proj-nm"><b>${esc(tx("projects.inbox", "未归类"))}</b><small>${esc(tx("projects.inboxDesc", "暂时没有归属项目的会话"))}</small></span>`
      + `${projSessNum(counts, "")}${PROJ_CHEV_SVG}</a></div>`;
  }
  function projFocus(id) {
    const body = $("#projects-body");
    const row = [...(body?.querySelectorAll?.("[data-proj-edit]") || [])].find((el) => el.dataset.projEdit === id);
    (row || body?.querySelector?.(".proj-head [data-proj-new]"))?.focus?.();
  }
  // The overview without its rows (projOverviewPaint).
  function projOverviewHTML() {
    const list = projUI.list;
    const newBtn = (cls) => `<button type="button" class="btn${cls}" data-proj-new>${esc(tx("projects.newBtn", "＋ 新建项目"))}</button>`;
    const main = list?.length ? `<div class="proj-columns"><span>${esc(tx("projects.back", "全部项目"))} <span class="proj-count">${list.length}</span></span>`
      + `<span class="proj-nums"><span>${esc(tx("projects.sessions", "会话"))}</span><span>${esc(tx("projects.dirColumn", "目录"))}</span></span></div>`
      + `<div class="proj-list" id="proj-rows"></div>`
      : list ? `<div class="proj-empty"><b>${esc(tx("projects.emptyTitle", "还没有项目"))}</b><p>${esc(tx("projects.emptyDesc", "新建一个项目，给相关的工作起个名字。"))}</p>${newBtn("")}</div>`
      : projUI.err ? `<div class="proj-empty" role="alert"><p>${esc(projUI.err)}</p><button type="button" class="btn" data-proj-retry>${esc(tx("projects.retry", "重试"))}</button></div>`
      : `<p class="proj-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`;
    const sFail = projUI.sErr && !projUI.sessions
      ? `<p class="proj-note" role="alert">${esc(projUI.sErr)} <button type="button" class="btn small" data-proj-sretry>${esc(tx("projects.retry", "重试"))}</button></p>` : "";
    return `<div class="proj-page"><header class="proj-head"><div class="proj-ttl"><h1>${esc(tx("projects.title", "项目"))}</h1>`
      + `<img class="proj-art" src="/calico-nap.svg" alt=""></div>${newBtn(" primary")}</header>${main}`
      + (list ? `<div class="proj-list proj-inbox" id="proj-inbox"></div>` + sFail : "") + `</div>`;
  }
  // The overview's rows by project, with their counts (07e projSessPaint does a page's sessions).
  function projOverviewPaint() {
    const counts = projCounts();
    projPatch($("#proj-rows"), (projUI.list || []).map((p) => [p.id, projRowHTML(p, counts)]));
    projPatch($("#proj-inbox"), [["inbox", projInboxHTML(counts)]]);
  }
  // Paints the overview or a project page (07e): the page only when it changed (a home always: 07h–07k repaint its
  // parts in place), then its rows by key; a rewrite of the same page keeps its session rows. The focused control
  // survives: the search box with its selection, an edit button, else the create button.
  function renderProjects() {
    const body = $("#projects-body");
    if (!body) return projSideSync();
    const a = document.activeElement, inside = a && a !== body && body.contains?.(a);
    const keep = inside ? a.dataset?.projEdit || "" : null, sel = inside && a.id === "proj-q" && [a.selectionStart, a.selectionEnd];
    const html = projUI.at ? projDetailHTML() : projOverviewHTML(), page = body.firstElementChild;
    if (page?._html !== html) {
      const rows = page?._at === projUI.at ? $("#proj-sbody") : null;
      body.innerHTML = html;
      const next = body.firstElementChild, q = $("#proj-q");
      if (next && !next.classList.contains("proj-home")) Object.assign(next, { _html: html, _at: projUI.at });
      if (rows) $("#proj-sbody")?.replaceWith(rows);
      if (rows?.contains(a)) a.focus({ preventScroll: true });
      if (q) q.value = projUI.q;
    }
    if (projUI.at) projSessPaint();
    else projOverviewPaint();
    if (inside && document.activeElement !== a) {
      const q = sel && $("#proj-q");
      if (q) { q.focus(); q.setSelectionRange?.(...sel); }
      else if (keep || !body.contains?.(document.activeElement)) projFocus(keep);
    }
    projSideSync();
  }
  // The sidebar's project tree (07f) follows the page's lists and route, also while the page is closed.
  function projSideSync() {
    if (typeof projSidePaint === "function") projSidePaint();
    if (typeof paMark === "function") paMark();
  }
  // After a list changed: the page when open (it syncs the tree), else the tree; then the status rows' tags (11a)
  // and the new-session page's project choices (07g).
  function projRepaint() {
    if (view === "projects") renderProjects();
    else projSideSync();
    if (typeof projSideTags === "function") projSideTags();
    if (typeof syncExtArchive === "function" && view === "ext") syncExtArchive();
    if (typeof syncReplyReference === "function") syncReplyReference();
    projUI.onRepaint?.();
  }
  async function loadProjects() {
    const seq = ++projUI.seq;
    projUI.pBusy = seq;
    try {
      const r = await projApi("/api/super/projects");
      if (seq !== projUI.seq) return;
      projUI.list = Array.isArray(r?.projects) ? r.projects : [];
      projUI.err = "";
    } catch (err) {
      if (seq !== projUI.seq) return;
      projUI.err = err?.message || tx("projects.loadFailed", "项目列表加载失败");
      if (projUI.list && view === "projects") toast(projUI.err, "attn");
    } finally {
      if (projUI.pBusy === seq) projUI.pBusy = 0;
    }
    projRepaint();
  }
  // Route entry: paint what we have, then refresh projects and sessions once, side by side. A GET already in flight
  // (the tree's, 07f) answers this entry too: a projects one while still current (pBusy === seq; a save outdates it),
  // a sessions one unless a change came since it began (sDirty).
  function openProjects() {
    renderProjects();
    if (!projUI.pBusy || projUI.pBusy !== projUI.seq) loadProjects();
    if (projUI.sDirty || !projUI.sBusy) loadSessions();
  }
  // A save answer is authoritative for that row; it also outdates any load still in flight.
  // With no list yet and the page closed, openProjects loads it on entry.
  function projApply(p) {
    if (!projUI.list) { if (view === "projects") loadProjects(); return; }
    projUI.seq++;
    projUI.list = projUI.list.some((x) => x.id === p.id) ? projUI.list.map((x) => (x.id === p.id ? p : x)) : [...projUI.list, p];
    projRepaint();
  }
  // Sign-out: the dialog lives outside #app, so close it (and the session menus) and forget this
  // session's lists; late answers from before are dropped by gen / seq / sSeq.
  function resetProjects() {
    projUI.gen++;
    if ($("#por-modal")?.open) $("#por-modal").close?.();
    projUI.seq++;
    projUI.sSeq++;
    projUI.liveReady = null;
    projUI.sBase = null;
    projUI.sEdited = false;
    clearTimeout(projUI.sTimer);
    projUI.busy = projUI.pBusy = projUI.sPend = 0;
    projUI.list = null;
    projUI.err = "";
    Object.assign(projUI, { sessions: null, archived: [], roots: [], recorded: [], sErr: "", sBusy: false, sDirty: false, rows: [], fresh: "", idx: null, indexed: null, over: new Map(), facts: [], seen: null });
    projLiveRows(false);
    projUI.rootOpen.clear();
    projQueryReset();
    projCloseSessionMenus();
    closeProjectModal();
    if (typeof projLaunchReset === "function") projLaunchReset();
    if (typeof paReset === "function") paReset(true);
    const body = $("#projects-body");
    if (body) body.textContent = "";
    if (typeof projSideReset === "function") projSideReset();
    if (typeof projSideTags === "function") projSideTags();
  }

  // Fields go read-only (not disabled) while saving so focus and Escape keep working.
  function projLock(on) {
    for (const sel of ["#proj-name", "#proj-desc"]) {
      const el = $(sel);
      if (el) el.readOnly = on;
    }
    for (const sel of ["#proj-save", "#proj-del", "#proj-dir-open"]) {
      const el = $(sel);
      if (el) el.disabled = on;
    }
  }
  function projSetError(e) {
    const box = $("#proj-error");
    if (box) box.textContent = e?.msg || "";
    if (e?.field === "dir") box?.scrollIntoView?.({ block: "nearest" }); // the picker may have pushed it out of view
    for (const [field, sel] of [["name", "#proj-name"], ["desc", "#proj-desc"]]) {
      if (e?.field === field) $(sel)?.setAttribute("aria-invalid", "true");
      else $(sel)?.removeAttribute("aria-invalid");
    }
    const auto = $("#proj-name-auto");
    if (auto) auto.hidden = e?.field === "name" || !projUI.autoName || $("#proj-name").value !== projUI.autoName;
  }

  // ── working directories (draft only; the hub stores them on save)
  const projDirKey = (machine, path) => (machine || "") + "\n" + path;
  const projWts = (v) => (v?.status === "git" && Array.isArray(v.worktrees) ? v.worktrees : []);
  // git reports a detached HEAD as the branch "HEAD".
  const projBranch = (w) => (w?.branch && w.branch !== "HEAD" ? w.branch : tx("projects.dirDetached", "detached"));
  // A git directory in a word: its branch, or how many worktrees its repo has.
  function projGitWord(v) {
    const w = projWts(v);
    return w.length > 1 ? tx("projects.dirWts", "{n} 个 worktree", { n: w.length }) : w.length ? projBranch(w[0]) : "";
  }
  // This hub's own computers ("" is the hub itself); a paired hub's machines are not ours to link.
  function projMachines() {
    const out = [];
    for (const m of state.machines || []) {
      const id = m?.local ? "" : String(m?.id || "");
      if (m && !m.hub && !out.some((x) => x.id === id)) out.push({ id, name: m.alias || m.name || id, online: id ? !!m.online : state.ok !== false });
    }
    if (!out.some((x) => !x.id)) out.unshift({ id: "", name: "", online: state.ok !== false });
    return out;
  }
  const projMachineOf = (ms, id) => ms.find((m) => m.id === id) || { id, name: id, online: false };
  const projWhere = (m) => (!m.id ? tx("projects.dirLocal", "Hub") : m.online ? tx("projects.dirOnline", "在线") : tx("projects.dirOffline", "离线"));
  // This hub's computers as <option>s ("" the hub itself), for picking where a directory (or 07k's output) is.
  const projMachineOptsHTML = () => projMachines().map((m) => `<option value="${esc(m.id)}">${esc([m.name, projWhere(m)].filter(Boolean).join(" · "))}</option>`).join("");

  // GET /api/project-dir once per dialog for each machine + path; only a failed ask is asked again.
  function projDirInfo(machine, path) {
    const cache = projUI.info, k = projDirKey(machine, path), hit = cache.get(k);
    if (hit && hit.v?.status !== "error") return hit.p;
    const e = {};
    e.p = projApi(`/api/project-dir?machine=${encodeURIComponent(machine)}&path=${encodeURIComponent(path)}`).then(
      (r) => r || {},
      (err) => ({ status: err?.status === 400 ? "invalid" : "error", error: err?.message || "" }),
    ).then((v) => {
      e.v = v;
      if (v.path && v.status !== "error") cache.set(projDirKey(machine, v.path), e);
      return v;
    });
    cache.set(k, e);
    return e.p;
  }
  // Whose any of these paths on machine already is: another project's, or on this draft's list (d left out); "" for free.
  function projDirTaken(machine, paths, d) {
    const hits = (x) => x !== d && !x.removed && (x.machine || "") === machine && paths.includes(x.path);
    const owner = (projUI.list || []).find((p) => p.id !== projUI.editId && (p.directories || []).some(hits));
    if (owner) return tx("projects.dirOf", "已属于 {name}", { name: owner.name });
    return projUI.editId && projUI.dirs.some(hits) ? tx("projects.dirDup", "已在列表中") : ""; // a new project's one is replaced
  }
  // Why d, checked as v, can't be linked, or "".
  function projDirProblem(d, v) {
    const st = v?.status;
    if (st === "missing") return tx("projects.dirMissingHere", "这台电脑上没有这个目录");
    if (st === "invalid") return v.error || tx("projects.dirInvalid", "请填写绝对路径，或以 ~ 开头的路径");
    if (st === "error") return tx("projects.dirError", "暂时无法识别这个目录，请稍后再试");
    if (st !== "git" && st !== "plain" && st !== "offline") return tx("projects.dirUnavailable", "无法读取这台电脑上的目录");
    return projDirTaken(d.machine, [v.path, ...projWts(v).map((w) => w.path)], d);
  }
  // A row's directory state as [text, tone]; no answer yet means still checking.
  function projDirState(v) {
    if (!v) return [tx("projects.dirChecking", "正在识别…"), "is-muted"];
    switch (v.status) {
      case "git": return [projGitWord(v) || "Git", "is-git"];
      case "plain": return [tx("projects.dirPlain", "普通目录"), ""];
      case "offline": return [tx("projects.dirUnverified", "未核验"), "is-muted"];
      case "missing": return [tx("projects.dirMissing", "目录不存在"), "is-warn"];
      case "error": return [tx("projects.dirRetry", "暂时无法识别"), "is-muted"];
      default: return [tx("projects.dirUnreadable", "无法读取"), "is-warn"];
    }
  }
  // A directory row's parts, shared by the dialog and the project page: computer + path (info), its
  // state word (kind; a toggle carrying `toggle` when the repo has several worktrees) and the open worktrees.
  // name: said in place of the computer, for a dialog with only one to choose.
  function projDirParts(d, v, m, wantOpen, toggle, removed, name = "") {
    const w = projWts(v), open = w.length > 1 && wantOpen, shown = v?.display || d.path;
    const [word, tone] = removed ? [tx("projects.dirRemoved", "保存后移除"), "is-muted"] : projDirState(v);
    return {
      shown,
      info: `<span class="proj-dir-info"><span class="proj-dir-m">` + (name ? `<b>${esc(name)}</b>` : `<span class="proj-dot${m.online ? " is-on" : ""}"></span>`
        + (m.name ? `<b>${esc(m.name)}</b>` : "") + `<small>${esc(projWhere(m))}</small>`) + "</span>"
        + `<span class="proj-dir-p mono" title="${esc(d.path)}">${esc(shown)}</span></span>`,
      kind: !removed && w.length > 1
        ? `<button type="button" class="proj-dir-kind" ${toggle} aria-expanded="${open}">${PROJ_BRANCH_SVG}<span>${esc(word)}</span>${PROJ_CHEV_SVG}</button>`
        : `<span class="proj-dir-kind ${tone}" title="${esc(word)}">${tone === "is-git" ? PROJ_BRANCH_SVG : ""}<span>${esc(word)}</span></span>`,
      wts: open ? `<ul class="proj-wts">${w.map((x) => `<li${x.path === v.path ? ' class="is-cur"' : ""}><span title="${esc(projBranch(x))}">${esc(projBranch(x))}</span><span class="mono" title="${esc(x.path)}">${esc(x.display || x.path)}</span></li>`).join("")}</ul>` : "",
    };
  }
  function projDirRowHTML(d, i, ms) {
    const k = projDirKey(d.machine, d.path), at = `data-i="${i}"`;
    const x = projDirParts(d, projUI.info.get(k)?.v, projMachineOf(ms, d.machine), projUI.wtOpen.has(k), `data-proj-dir="wt" ${at}`, d.removed, ms.length < 2 && dirName(d.path));
    const act = d.removed
      ? `<button type="button" class="btn small" data-proj-dir="undo" ${at}>${esc(tx("projects.dirUndo", "撤销"))}</button>`
      : `<button type="button" class="icon-btn proj-dir-rm" data-proj-dir="rm" ${at} title="${esc(tx("projects.dirRemoveTitle", "从项目移除，不会删除文件"))}" aria-label="${esc(tx("projects.dirRemove", "移除 {path}", { path: x.shown }))}">${PROJ_X_SVG}</button>`;
    // A new project has one, which another can take the place of.
    const swap = projUI.editId ? "" : `<button type="button" class="btn small" data-proj-dir="change" ${at}>${esc(tx("projects.dirChange", "更换"))}</button>`;
    return `<li class="proj-dir${d.removed ? " is-removed" : ""}">${x.info}${x.kind}${swap}${act}${x.wts}</li>`;
  }
  // focus: selector to focus after painting; by default a focused row button keeps focus.
  function projDirsRender(focus) {
    const list = $("#proj-dir-list");
    if (!list) return;
    const a = document.activeElement;
    if (!focus && a?.dataset?.projDir && list.contains?.(a)) focus = `[data-proj-dir="${a.dataset.projDir}"][data-i="${a.dataset.i}"]`;
    const ms = projMachines(), fresh = !projUI.editId, open = $("#proj-dir-open");
    list.hidden = fresh && !projUI.dirs.length;
    if (open) open.hidden = fresh && !!projUI.dirs.length;
    list.innerHTML = projUI.dirs.length ? projUI.dirs.map((d, i) => projDirRowHTML(d, i, ms)).join("")
      : `<li class="proj-dir-none">${esc(tx("projects.dirsNone", "还没有关联工作目录"))}</li>`;
    if (focus) (list.querySelector?.(focus) || $(focus))?.focus?.();
  }
  // Fresh draft for a newly opened dialog; saved directories get their Git facts right away.
  function projDirsReset(p) {
    const seq = projUI.dlgSeq, open = $("#proj-dir-open");
    projUI.dirs = (p?.directories || []).map((d) => ({ machine: d.machine || "", path: d.path }));
    projUI.dirs0 = JSON.stringify(projUI.dirs);
    projUI.info = new Map();
    projUI.wtOpen = new Set();
    projUI.autoName = "";
    open.dataset.i18n = p ? "projects.dirAdd" : "projects.dirPick";
    open.textContent = p ? tx("projects.dirAdd", "添加目录") : tx("projects.dirPick", "选择工作目录");
    projDirsRender();
    for (const d of projUI.dirs) projDirInfo(d.machine, d.path).then(() => { if (seq === projUI.dlgSeq) projDirsRender(); });
  }
  // A folder picked joins the draft at once, and names a new project that has no name of its own. The hub then says
  // what it is; one that can't be linked leaves again, to the one it took the place of.
  async function projDirPicked(path, machine) {
    const seq = projUI.dlgSeq, d = { machine, path }, name = $("#proj-name"), fresh = !projUI.editId;
    const was = { dirs: projUI.dirs, name: name.value, auto: projUI.autoName };
    projUI.dirs = fresh ? [d] : [...projUI.dirs, d];
    if (fresh && (!name.value.trim() || name.value === projUI.autoName)) name.value = projUI.autoName = dirName(path);
    projDirsRender();
    projSetError(projCheck(name.value.trim(), $("#proj-desc").value.trim(), true));
    if (fresh && !narrow()) { name.focus(); name.select?.(); }
    const v = await projDirInfo(machine, path);
    if (seq !== projUI.dlgSeq || projUI.busy === seq || !projUI.dirs.includes(d)) return;
    const bad = projDirProblem(d, v), back = projUI.dirs.find((x) => x.removed && x.machine === machine && x.path === v.path);
    if (bad || back) projUI.dirs = fresh ? was.dirs : projUI.dirs.filter((x) => x !== d);
    if (bad && fresh && name.value === projUI.autoName) { name.value = was.name; projUI.autoName = was.auto; }
    if (bad) projSetError({ field: "dir", msg: (v.display || path) + " · " + bad });
    else if (back) back.removed = false; // the one just taken off
    else d.path = v.path || path;
    projDirsRender();
  }
  // Directories to send: the draft minus removals.
  const projDirsOut = () => projUI.dirs.filter((d) => !d.removed).map(({ machine, path }) => ({ machine, path }));

  function openProjectModal(id = "") {
    const p = id ? (projUI.list || []).find((x) => x.id === id) : null;
    if (!projModal || (id && !p)) return;
    projUI.dlgSeq++;
    projUI.editId = p ? p.id : "";
    $("#proj-name").value = p?.name || "";
    $("#proj-desc").value = p?.description || "";
    const title = $("#proj-modal-title"), save = $("#proj-save");
    title.dataset.i18n = p ? "projects.edit" : "projects.new";
    title.textContent = p ? tx("projects.edit", "编辑项目") : tx("projects.new", "新建项目");
    save.dataset.i18n = p ? "common.save" : "projects.create";
    save.textContent = p ? tx("common.save", "保存") : tx("projects.create", "创建");
    $("#proj-del").hidden = !p;
    projDirsReset(p);
    projLock(false);
    projSetError(null);
    // A new project starts from its directory, one being edited from its name.
    if (p) $("#proj-desc-field").after($("#proj-dirs-field"));
    else $("#proj-dirs-field").parentNode.prepend($("#proj-dirs-field"));
    if (!projModal.open) projModal.showModal();
    if (p) $("#proj-name").focus();
    else if (!narrow()) projDirPick?.open();
  }
  function closeProjectModal() {
    if (projModal?.open) projModal.close();
  }
  async function submitProject() {
    const seq = projUI.dlgSeq, id = projUI.editId, gen = projUI.gen;
    if (projUI.busy === seq || !projModal?.open) return;
    const draft = { name: $("#proj-name").value.trim(), description: $("#proj-desc").value.trim() };
    const bad = projCheck(draft.name, draft.description);
    if (bad) {
      projSetError(bad);
      $(bad.field === "desc" ? "#proj-desc" : "#proj-name").focus();
      return;
    }
    if (projDirPick?.pending()) { // neither sent as it stands nor dropped unsaid
      projSetError({ field: "dir", msg: tx("projects.dirPending", "目录还没选定：选一个，或按 Esc 取消") });
      projDirPick.focus();
      return;
    }
    projDirPick?.close();
    const dirs = projDirsOut();
    // Editing sends directories only when they changed (absent keeps the hub's list; [] clears it).
    if (id ? JSON.stringify(dirs) !== projUI.dirs0 : dirs.length) draft.directories = dirs;
    projUI.busy = seq;
    projLock(true);
    projSetError(null);
    let saved = null, fail = null;
    try {
      saved = await projApi(id ? "/api/super/projects/" + encodeURIComponent(id) : "/api/super/projects", draft);
    } catch (err) { fail = err; }
    if (gen !== projUI.gen) return;
    if (projUI.busy === seq) projUI.busy = 0;
    if (saved?.id) projApply(saved);
    else if (!fail || fail.status === 404) loadProjects();
    // Attribution follows directories: re-read sessions after a directory change, also off the page
    // (the sidebar's tree and tags use them).
    if (saved?.id && draft.directories) loadSessions();
    const live = seq === projUI.dlgSeq;
    if (fail) {
      if (fail.authRevoked) { closeProjectModal(); return; }
      const msg = projErrText(fail);
      if (!live) { toast(msg, "attn"); return; }
      // A directory conflict is also a 409; it never points at the name.
      const field = fail.code === "project_directory" ? "dir" : fail.status === 409 && "name";
      projSetError({ field: field || "", msg });
      projLock(false);
      return;
    }
    if (live) projModal.close();
    if (live && view === "projects") projFocus(saved?.id || "");
    else if (!id) toast(tx("projects.created", "已创建项目「{name}」", { name: saved?.name || draft.name }));
  }

  // The project session s of project id goes to without it, "" for none: one moved here by hand, back by its directory; the
  // rest, the one that links the nearest folder around theirs, as shown (the hub follows links too, and has the last word).
  function projNext(s, id) {
    if (s.automatic !== id) return s.automatic || "";
    let best = "", to = "";
    for (const r of projUI.roots) {
      if (r.project === id || (r.machine || "") !== (s.machine || "")) continue;
      for (const { display: d } of [r, ...(r.worktrees || [])]) {
        if (d && d.length > best.length && ((s.cwd || "") + "/").startsWith(d.replace(/\/$/, "") + "/")) { best = d; to = r.project; }
      }
    }
    return to;
  }
  // Asks, then deletes project id, from the dialog or the sidebar's menu (07f); its own page gives way to the list.
  async function deleteProject(id) {
    const p = (projUI.list || []).find((x) => x.id === id), gen = projUI.gen, seq = projUI.dlgSeq;
    if (!p || projUI.busy === seq) return;
    const own = (projUI.sessions || []).filter((s) => s.project === id), other = own.filter((s) => projNext(s, id)).length, inbox = own.length - other;
    const go = !projUI.sessions ? tx("projects.delSome", "里面的会话会重新归类，") : (inbox ? tx("projects.delInbox", "{n} 个会话移到「未归类」，", { n: inbox }) : "") + (other ? tx("projects.delOther", "{n} 个会话按目录归到其他项目，", { n: other }) : "");
    if (!await askUser({ icon: "trash", danger: true, title: tx("projects.delConfirm", "删除项目「{name}」？", { name: p.name }), ok: tx("projects.del", "删除项目"),
      text: [go + tx("projects.delKeeps", "对话和电脑上的文件都保留。"), tx("projects.delLoses", "常用链接和产物记录会一起删除，不能恢复。")] }) || gen !== projUI.gen) return;
    projUI.busy = seq;
    projLock(true);
    let fail = null;
    try { await projApi("/api/super/projects/" + encodeURIComponent(id) + "/delete", {}); } catch (err) { fail = err; }
    if (gen !== projUI.gen) return;
    if (projUI.busy === seq) projUI.busy = 0;
    const live = seq === projUI.dlgSeq;
    if (fail && fail.status !== 404) { // 404: gone already, by another page
      if (live) projLock(false);
      if (fail.authRevoked) { closeProjectModal(); return; }
      const msg = fail.message || tx("projects.delFailed", "删除失败，请重试");
      if (live && projModal?.open) projSetError({ msg }); else toast(msg, "attn");
      return;
    }
    projUI.seq++; // a list asked for before still has it
    projUI.list = (projUI.list || []).filter((x) => x.id !== id);
    // Forget the base before editing these rows in place. Its sessions show where
    // they go at once, those under a live one too (07e's over); the hub's answer follows.
    projUI.sBase = null;
    for (const s of [...(projUI.sessions || []), ...[...projUI.over.values()].map((x) => x.base)]) {
      const to = projNext(s, id);
      if (s.project === id) { s.project = to; s.manual = false; }
      if (s.automatic === id) s.automatic = to;
    }
    projUI.roots = projUI.roots.filter((r) => r.project !== id);
    if (live) closeProjectModal();
    loadSessions();
    if (view === "projects" && projUI.at === id) location.replace("#/projects"); // its route paints the list
    else projRepaint();
    toast(tx("projects.deleted", "已删除「{name}」", { name: p.name }));
  }

  $("#projects-body")?.addEventListener("click", (e) => {
    if (projPageClick(e)) return;
    const b = e.target?.closest?.("[data-proj-new], [data-proj-edit], [data-proj-retry]");
    if (!b) return;
    if (b.dataset.projRetry !== undefined) { projUI.err = ""; openProjects(); return; }
    openProjectModal(b.dataset.projEdit || "");
  });
  $("#proj-close")?.addEventListener("click", closeProjectModal);
  $("#proj-cancel")?.addEventListener("click", closeProjectModal);
  $("#proj-del")?.addEventListener("click", () => deleteProject(projUI.editId));
  projForm?.addEventListener("submit", (e) => { e.preventDefault(); submitProject(); });
  projForm?.addEventListener("input", () => {
    if (projUI.busy !== projUI.dlgSeq) projSetError(projCheck($("#proj-name").value.trim(), $("#proj-desc").value.trim(), true));
  });
  // Asks this hub (never a paired one) about the computer chosen.
  const projDirPick = inlineDirPick($("#proj-dir-pick"), $("#proj-dir-open"), {
    local: true, machines: projMachines, taken: projDirTaken, onPick: projDirPicked, stay: () => !projUI.editId && !projUI.dirs.length,
    back: () => $("#proj-dir-list")?.querySelector('[data-proj-dir="change"]'),
  });
  $("#proj-dir-list")?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-proj-dir]"), d = projUI.dirs[+b?.dataset.i];
    if (!d || projUI.busy === projUI.dlgSeq) return;
    const act = b.dataset.projDir, k = projDirKey(d.machine, d.path);
    if (act === "change") { projDirPick?.toggle(); return; }
    if (act === "rm" && !projUI.editId) { // nothing saved to undo
      projUI.dirs = [];
      projDirsRender("#proj-dir-open");
      if (!narrow()) projDirPick?.open();
      return;
    }
    if (act === "wt") projUI.wtOpen[projUI.wtOpen.has(k) ? "delete" : "add"](k);
    else d.removed = act === "rm";
    projDirsRender(`[data-proj-dir="${act === "rm" ? "undo" : act === "undo" ? "rm" : "wt"}"][data-i="${b.dataset.i}"]`);
  });
  // Escape, close button and backdrop all land here; give focus back if its opener was re-rendered.
  // "close" fires async: if a new dialog already opened (and bumped dlgSeq), leave it alone.
  projModal?.addEventListener("close", () => {
    if (projModal.open) return;
    projUI.dlgSeq++;
    projDirPick?.close();
    const a = document.activeElement;
    if (view === "projects" && (!a || a === document.body)) projFocus(projUI.editId);
  });
