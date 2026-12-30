  // ───────────────────────────── projects (#/projects)
  // This hub's own project list. One dialog creates and edits; the list (and the sessions, see
  // 07e) loads when the page opens and is patched from save answers (no background polling).
  // The overview lists projects plus a virtual "uncategorized" entry; #/projects/<id> is a project page.
  const PROJ_NAME_MAX = 16, PROJ_DESC_MAX = 60, PROJ_PAGE = 100;
  const PROJ_FOLDER_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 7.5a2 2 0 0 1 2-2h3.8l2 2.2h7.2a2 2 0 0 1 2 2v7.8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/></svg>`;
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
  // saved list as JSON. info caches GET /api/project-dir for this dialog by machine + path (as typed
  // and canonical) as { p: promise, v: answer once landed }; wtOpen holds rows showing their worktrees.
  // Page (07e): at is the route ("" overview, "inbox", or a project id); sessions (null until loaded),
  // archived (put away by hand, 11a's archiveSession) and roots (and recorded, 07h's history rows) come from GET /api/super/project-sessions (sSeq drops stale answers, sBusy while in flight;
  // sPend counts answers in a row whose talk times were still being read, sTimer asks again for them);
  // sessions are the hub's rows as shown now (07e projLiveRows: a live one's status and title on a copy);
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
    list: null, err: "", seq: 0, pBusy: 0, dlgSeq: 1, busy: 0, editId: "", gen: 0, dirs: [], dirs0: "[]", info: new Map(), wtOpen: new Set(), peekTimer: 0,
    at: "", sessions: null, archived: [], roots: [], recorded: [], sErr: "", sSeq: 0, sBusy: false, sDirty: false, sPend: 0, sTimer: 0, q: "", kinds: new Set(), sts: new Set(), fOpen: false, limit: PROJ_PAGE, rows: [], rootOpen: new Set(), fresh: "",
    idx: null, indexed: null, over: new Map(), facts: [], seen: null,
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

  const projNumHTML = (svg, n, label) => `<span class="proj-dn${n ? "" : " is-empty"}" title="${esc(label)}">${svg}<span aria-hidden="true">${n}</span><span class="visually-hidden">${esc(label)}</span></span>`;
  // Sessions per project id ("" = uncategorized), or null until the sessions land.
  function projCounts() {
    if (!projUI.sessions) return null;
    const m = new Map();
    for (const s of projUI.sessions) m.set(s.project || "", (m.get(s.project || "") || 0) + 1);
    return m;
  }
  const projSessNum = (counts, id) => {
    const n = counts?.get(id) || 0;
    return counts ? projNumHTML(PROJ_CHAT_SVG, n, tx("projects.sessCount", "{n} 个会话", { n })) : "";
  };
  // Colored by n, the order it was made in, so it keeps its color when another is deleted.
  const projIco = (p) => `<span class="proj-ico proj-c${(p.n - 1) % 6}">${PROJ_FOLDER_SVG}</span>`;
  // The row links to the project page; editing stays its own button on the right.
  function projRowHTML(p, counts) {
    const desc = p.description || "", edit = tx("projects.edit", "编辑项目");
    const n = Array.isArray(p.directories) ? p.directories.length : 0;
    return `<div class="proj-item"><a class="proj-row" href="#/projects/${esc(encodeURIComponent(p.id))}">`
      + projIco(p)
      + `<span class="proj-nm"><b>${esc(p.name)}</b><small${desc ? "" : ' class="is-empty"'}>${esc(desc || tx("projects.noDesc", "还没有简介"))}</small></span>`
      + `<span class="proj-nums">${projSessNum(counts, p.id)}${projNumHTML(PROJ_FOLDER_SVG, n, tx("projects.dirCount", "{n} 个工作目录", { n }))}</span></a>`
      + `<button type="button" class="icon-btn proj-edit" data-proj-edit="${esc(p.id)}" title="${esc(edit)}" aria-label="${esc(edit + " · " + p.name)}">${PROJ_EDIT_SVG}</button></div>`;
  }
  // The virtual "uncategorized" entry, always under the projects (also when there are none).
  function projInboxHTML(counts) {
    return `<div class="proj-item"><a class="proj-row" href="#/projects/inbox">`
      + `<span class="proj-ico">${PROJ_INBOX_SVG}</span>`
      + `<span class="proj-nm"><b>${esc(tx("projects.inbox", "未归类"))}</b><small>${esc(tx("projects.inboxDesc", "还没有归入任何项目的会话"))}</small></span>`
      + `<span class="proj-nums">${projSessNum(counts, "")}</span></a></div>`;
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
    const main = list?.length ? `<div class="proj-list" id="proj-rows"></div>`
      : list ? `<div class="proj-empty"><b>${esc(tx("projects.emptyTitle", "还没有项目"))}</b><p>${esc(tx("projects.emptyDesc", "新建一个项目，给相关的工作起个名字。"))}</p>${newBtn("")}</div>`
      : projUI.err ? `<div class="proj-empty" role="alert"><p>${esc(projUI.err)}</p><button type="button" class="btn" data-proj-retry>${esc(tx("projects.retry", "重试"))}</button></div>`
      : `<p class="proj-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`;
    const sFail = projUI.sErr && !projUI.sessions
      ? `<p class="proj-note" role="alert">${esc(projUI.sErr)} <button type="button" class="btn small" data-proj-sretry>${esc(tx("projects.retry", "重试"))}</button></p>` : "";
    return `<div class="proj-page"><header class="proj-head"><div class="proj-head-l">`
      + `<div class="proj-ttl"><h1>${esc(tx("projects.title", "项目"))}</h1><img class="proj-art" src="/calico-nap.svg" alt=""></div>`
      + `<p class="proj-sub">${esc(tx("projects.subtitle", "按项目整理你的工作"))}</p></div>${newBtn(" primary")}</header>${main}`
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
    if (typeof syncReplyOutputReviews === "function") syncReplyOutputReviews();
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
    for (const sel of ["#proj-name", "#proj-desc", "#proj-dir-path"]) {
      const el = $(sel);
      if (el) el.readOnly = on;
    }
    for (const sel of ["#proj-save", "#proj-del", "#proj-dir-add", "#proj-dir-machine"]) {
      const el = $(sel);
      if (el) el.disabled = on;
    }
  }
  function projSetError(e) {
    const box = $("#proj-error");
    if (box) box.textContent = e?.msg || "";
    for (const [field, sel] of [["name", "#proj-name"], ["desc", "#proj-desc"], ["dir", "#proj-dir-path"]]) {
      if (e?.field === field) $(sel)?.setAttribute("aria-invalid", "true");
      else $(sel)?.removeAttribute("aria-invalid");
    }
    // A directory error is said once, in #proj-error; the hint goes back to its plain text.
    if (e?.field === "dir") { clearTimeout(projUI.peekTimer); projHint(); }
  }

  // ── working directories (draft only; the hub stores them on save)
  const projDirKey = (machine, path) => (machine || "") + "\n" + path;
  const projSelMachine = () => $("#proj-dir-machine")?.value || "";
  const projDirTyped = () => $("#proj-dir-path")?.value.trim() || "";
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
  const projWhere = (m) => (!m.id ? tx("projects.dirLocal", "本机") : m.online ? tx("projects.dirOnline", "在线") : tx("projects.dirOffline", "离线"));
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
  // Why a checked directory can't join this draft, or "". dup also refuses one already listed (its repo counts).
  function projDirProblem(machine, v, dup) {
    const st = v?.status;
    if (st === "missing") return tx("projects.dirMissingHere", "这台电脑上没有这个目录");
    if (st === "invalid") return v.error || tx("projects.dirInvalid", "请填写绝对路径，或以 ~ 开头的路径");
    if (st === "error") return tx("projects.dirError", "暂时无法识别这个目录，请稍后再试");
    if (st !== "git" && st !== "plain" && st !== "offline") return tx("projects.dirUnavailable", "无法读取这台电脑上的目录");
    const paths = new Set([v.path, ...projWts(v).map((w) => w.path)]);
    const hits = (d) => (d.machine || "") === machine && paths.has(d.path);
    const owner = (projUI.list || []).find((p) => p.id !== projUI.editId && (p.directories || []).some(hits));
    if (owner) return tx("projects.dirTaken", "已关联到项目「{name}」", { name: owner.name });
    return dup && projUI.dirs.some((d) => !d.removed && hits(d)) ? tx("projects.dirDup", "已在列表中") : "";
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
  function projHint(text, tone = "") {
    const el = $("#proj-dir-hint");
    if (!el) return;
    el.textContent = text ?? (projUI.editId ? tx("projects.dirHint", "选择电脑并填写目录，会自动识别 Git worktree") : tx("projects.dirHintNew", "可以留空，之后在项目设置里添加"));
    el.dataset.tone = tone;
  }
  // A directory row's parts, shared by the dialog and the project page: computer + path (info), its
  // state word (kind; a toggle carrying `toggle` when the repo has several worktrees) and the open worktrees.
  function projDirParts(d, v, m, wantOpen, toggle, removed) {
    const w = projWts(v), open = w.length > 1 && wantOpen, shown = v?.display || d.path;
    const [word, tone] = removed ? [tx("projects.dirRemoved", "保存后移除"), "is-muted"] : projDirState(v);
    return {
      shown,
      info: `<span class="proj-dir-info"><span class="proj-dir-m"><span class="proj-dot${m.online ? " is-on" : ""}"></span>`
        + (m.name ? `<b>${esc(m.name)}</b>` : "") + `<small>${esc(projWhere(m))}</small></span>`
        + `<span class="proj-dir-p mono" title="${esc(d.path)}">${esc(shown)}</span></span>`,
      kind: !removed && w.length > 1
        ? `<button type="button" class="proj-dir-kind" ${toggle} aria-expanded="${open}">${PROJ_BRANCH_SVG}<span>${esc(word)}</span>${PROJ_CHEV_SVG}</button>`
        : `<span class="proj-dir-kind ${tone}" title="${esc(word)}">${tone === "is-git" ? PROJ_BRANCH_SVG : ""}<span>${esc(word)}</span></span>`,
      wts: open ? `<ul class="proj-wts">${w.map((x) => `<li${x.path === v.path ? ' class="is-cur"' : ""}><span title="${esc(projBranch(x))}">${esc(projBranch(x))}</span><span class="mono" title="${esc(x.path)}">${esc(x.display || x.path)}</span></li>`).join("")}</ul>` : "",
    };
  }
  function projDirRowHTML(d, i, ms) {
    const k = projDirKey(d.machine, d.path), at = `data-i="${i}"`;
    const x = projDirParts(d, projUI.info.get(k)?.v, projMachineOf(ms, d.machine), projUI.wtOpen.has(k), `data-proj-dir="wt" ${at}`, d.removed);
    const act = d.removed
      ? `<button type="button" class="btn small" data-proj-dir="undo" ${at}>${esc(tx("projects.dirUndo", "撤销"))}</button>`
      : `<button type="button" class="icon-btn proj-dir-rm" data-proj-dir="rm" ${at} title="${esc(tx("projects.dirRemoveTitle", "从项目移除，不会删除文件"))}" aria-label="${esc(tx("projects.dirRemove", "移除 {path}", { path: x.shown }))}">${PROJ_X_SVG}</button>`;
    return `<li class="proj-dir${d.removed ? " is-removed" : ""}">${x.info}${x.kind}${act}${x.wts}</li>`;
  }
  // focus: selector to focus after painting; by default a focused row button keeps focus.
  function projDirsRender(focus) {
    const list = $("#proj-dir-list");
    if (!list) return;
    const a = document.activeElement;
    if (!focus && a?.dataset?.projDir && list.contains?.(a)) focus = `[data-proj-dir="${a.dataset.projDir}"][data-i="${a.dataset.i}"]`;
    const ms = projMachines();
    list.innerHTML = projUI.dirs.length ? projUI.dirs.map((d, i) => projDirRowHTML(d, i, ms)).join("")
      : `<li class="proj-dir-none">${esc(tx("projects.dirsNone", "还没有关联工作目录"))}</li>`;
    if (focus) list.querySelector?.(focus)?.focus?.();
  }
  // Fresh draft for a newly opened dialog; saved directories get their Git facts right away.
  function projDirsReset(p) {
    const seq = projUI.dlgSeq, sel = $("#proj-dir-machine"), input = $("#proj-dir-path");
    projUI.dirs = (p?.directories || []).map((d) => ({ machine: d.machine || "", path: d.path }));
    projUI.dirs0 = JSON.stringify(projUI.dirs);
    projUI.info = new Map();
    projUI.wtOpen = new Set();
    clearTimeout(projUI.peekTimer);
    sel.innerHTML = projMachineOptsHTML();
    sel.value = "";
    input.value = "";
    const ph = p ? ["projects.dirPathPh", "~/path/to/project"] : ["projects.dirPathPhNew", "留空则不关联目录"];
    input.dataset.i18nPlaceholder = ph[0];
    input.placeholder = tx(...ph);
    $("#proj-dir-list").hidden = $("#proj-dir-add").hidden = !p;
    projHint();
    projDirsRender();
    for (const d of projUI.dirs) projDirInfo(d.machine, d.path).then(() => { if (seq === projUI.dlgSeq) projDirsRender(); });
  }
  function projPeekSoon() {
    clearTimeout(projUI.peekTimer);
    projHint();
    if (projDirTyped()) projUI.peekTimer = setTimeout(() => projPeek(), 350);
  }
  // Check the typed path (after a typing pause, or at once to add it). An answer for a path or
  // computer no longer in the form is dropped, so a slow reply never labels another directory.
  async function projPeek(add = false) {
    const seq = projUI.dlgSeq, machine = projSelMachine(), raw = projDirTyped();
    clearTimeout(projUI.peekTimer);
    if (projUI.busy === seq) return;
    if (!raw) { if (add) $("#proj-dir-path")?.focus(); return; }
    if (!projUI.info.get(projDirKey(machine, raw))?.v) projHint(tx("projects.dirChecking", "正在识别…"));
    const v = await projDirInfo(machine, raw);
    if (seq !== projUI.dlgSeq || projUI.busy === seq || machine !== projSelMachine() || raw !== projDirTyped()) return;
    const bad = projDirProblem(machine, v, true);
    if (bad || !add) {
      const word = v.status === "git" ? ["Git", projGitWord(v)].filter(Boolean).join(" · ")
        : v.status === "offline" ? tx("projects.dirOfflineNote", "电脑离线，上线后核验") : tx("projects.dirPlain", "普通目录");
      projHint(bad || (v.display || v.path) + " · " + word, bad ? "warn" : "ok");
      return;
    }
    const path = v.path || raw, old = projUI.dirs.find((d) => d.machine === machine && d.path === path);
    if (old) old.removed = false;
    else projUI.dirs.push({ machine, path });
    $("#proj-dir-path").value = "";
    $("#proj-dir-path")._dir?.close?.();
    projHint(tx("projects.dirAdded", "已加入列表，保存后生效"), "ok");
    projDirsRender();
  }
  // Directories to send: the draft minus removals, plus a typed path not yet added (never dropped
  // silently). Only a verdict already in hand blocks here; anything else is the hub's call on save.
  function projDirsOut() {
    const list = projUI.dirs.filter((d) => !d.removed).map(({ machine, path }) => ({ machine, path }));
    const machine = projSelMachine(), raw = projDirTyped();
    if (!raw) return { list };
    const v = projUI.info.get(projDirKey(machine, raw))?.v;
    const bad = v && v.status !== "error" && projDirProblem(machine, v, false);
    if (bad) return { bad };
    const path = v?.path || raw;
    if (!list.some((d) => d.machine === machine && d.path === path)) list.push({ machine, path });
    return { list };
  }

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
    if (!projModal.open) projModal.showModal();
    $("#proj-name").focus();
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
    const dirs = projDirsOut();
    if (dirs.bad) {
      projSetError({ field: "dir", msg: dirs.bad });
      $("#proj-dir-path").focus();
      return;
    }
    // Editing sends directories only when they changed (absent keeps the hub's list; [] clears it).
    if (id ? JSON.stringify(dirs.list) !== projUI.dirs0 : dirs.list.length) draft.directories = dirs.list;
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
      // A directory conflict is also a 409; it points at the typed path when there is one, never the name.
      const field = fail.code === "project_directory" ? (projDirTyped() && "dir") : fail.status === 409 && "name";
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
    // Its sessions show where they go at once, those under a live one too (07e's over); the hub's answer follows.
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
  const projDirIn = $("#proj-dir-path");
  // The launch sheet's folder browser, asking this hub (never a paired one) about the chosen computer.
  // autoOpen off: focusing the field (also after a save error) must not cover the buttons and hint.
  if (projDirIn && typeof enhanceDirInput === "function") enhanceDirInput(projDirIn, { getMachine: projSelMachine, local: true, autoOpen: false });
  projDirIn?.addEventListener("input", projPeekSoon);
  // Enter adds the typed path while editing; otherwise (new project, empty field) it submits as before.
  projDirIn?.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" || !projUI.editId || !projDirTyped() || e.defaultPrevented || e.isComposing || e.keyCode === 229) return;
    e.preventDefault();
    projPeek(true);
  });
  $("#proj-dir-machine")?.addEventListener("change", () => { projDirIn?._dir?.refresh?.(); projPeekSoon(); });
  $("#proj-dir-add")?.addEventListener("click", () => projPeek(true));
  $("#proj-dir-list")?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-proj-dir]"), d = projUI.dirs[+b?.dataset.i];
    if (!d || projUI.busy === projUI.dlgSeq) return;
    const act = b.dataset.projDir, k = projDirKey(d.machine, d.path);
    if (act === "wt") projUI.wtOpen[projUI.wtOpen.has(k) ? "delete" : "add"](k);
    else d.removed = act === "rm";
    projDirsRender(`[data-proj-dir="${act === "rm" ? "undo" : act === "undo" ? "rm" : "wt"}"][data-i="${b.dataset.i}"]`);
  });
  // Escape, close button and backdrop all land here; give focus back if its opener was re-rendered.
  // "close" fires async: if a new dialog already opened (and bumped dlgSeq), leave it alone.
  projModal?.addEventListener("close", () => {
    if (projModal.open) return;
    projUI.dlgSeq++;
    clearTimeout(projUI.peekTimer);
    projDirIn?._dir?.close?.();
    const a = document.activeElement;
    if (view === "projects" && (!a || a === document.body)) projFocus(projUI.editId);
  });
