  // ── New personal session, from the sidebar's ＋ or a project page (which presets its project).
  // The picker asks only for a computer (when there is more than one) and an agent, then opens that
  // agent's blank chat (#/new). Local Codex, Claude Code and AGY can prepare in the background. Only the first send
  // creates the session and delivers that message (POST /api/super/project-sessions/new, which files it too).
  // Drafts live in page memory per computer + agent (a quote for another project gets one beside it, ncFind):
  // text and files in ncComposer's scopes, settings in ncDrafts as { machine, kind, project, cwd, picked,
  // autoFor, model, effort, perm, own, info, acts, perms, ready, inited, busy, opening, carry }. carry: a quote that
  // joins the text once it shows (ncCarry). cwd: as sent, which the Hub reads as written for that computer ("~" its home), "" a new folder of its own; picked: the person
  // chose it, else it follows the project (autoFor: the project it was filled in for). A draft's own
  // catalog (info), modes (perms) and start model / effort come once, when ready settles (ncPrepare);
  // the permission mode starts at the agent's own each time, named where known (own, ncOwnPerm), Codex's at ncPermStart. busy: a send holds its settings.
  const NC_API = "/api/super/project-sessions/new";
  const NC_KINDS = { claude: "claude", codex: "codex", agy: "agy", "windows-codex": "codex.exe", doubao: "doubao", cursor: "cursor-agent", pi: "pi", omp: "omp" };
  // Each agent's permission modes, worded as in its own desktop app: [name, what it does, short name].
  const NC_PERM = {
    claude: {
      default: ["Manual", "改文件、执行命令前先问你"], acceptEdits: ["Accept edits", "改文件和常见文件命令不再确认，其他命令仍会问"],
      plan: ["Plan", "先了解情况、给出方案，再动手"], auto: ["Auto", "不逐条确认，由分类器拦下有风险的操作"],
      bypassPermissions: ["Bypass permissions", "跳过几乎所有确认 · 风险高"],
      dontAsk: ["Don't ask"], // shown, not offered
    },
    codex: {
      auto: ["请求批准", "编辑外部文件和使用互联网时始终询问"], "auto-review": ["帮我批准", "仅对检测到的风险操作请求批准"],
      "full-access": ["完全访问权限", "可不受限制地访问互联网和你电脑上的任何文件", "完全访问"],
      custom: ["自定义 (config.toml)", "使用 config.toml 中定义的权限"], // its own setting, or one that is none of these
      "read-only": ["只读"], // shown, not offered
    },
    agy: {
      "request-review": ["Request Review", "每条命令都要你批准"], auto: ["Auto", "自动判断命令能否执行"], bypass: ["Turbo", "不受限制地执行所有命令"],
      acceptEdits: ["Accept edits"], plan: ["Plan"], // shown, not offered
    },
  };
  const projLaunchDlg = $("#proj-launch");
  const projLn = { seq: 0, machine: "", project: null, hash: "", t: null, carry: "", only: null };
  const ncDrafts = new Map();
  const nc = { key: "", bSeq: 0, side: 0 };
  let ncComposer = null, ncInput = null;
  const plEl = (sel) => projLaunchDlg?.querySelector?.(sel) || null;
  const ncKey = (machine, kind) => machine + "\n" + kind;
  function ncDraft() { return ncDrafts.get(nc.key) || null; }
  const ncIn = () => ncInput || $("#nc-input");
  const ncPlugin = (machine, kind) => standalonePluginsFor(machine).find((p) => p.id === kind);
  // Claude Code through another Magpie the Hub's computer found ({ id, label }, launch-prefs): an agent of its own there.
  let ncEngines = [];
  const ncEngine = (machine, kind) => (machine ? null : ncEngines.find((e) => e.id === kind));
  const ncLabel = (kind, machine) => AGENT_LABEL[kind] || ncPlugin(machine, kind)?.label || ncEngine(machine, kind)?.label || kind;
  const ncGlyph = (kind, machine) => (kind in NC_KINDS ? engineGlyph(kind) : ncEngine(machine, kind) ? engineGlyph("claude") : pluginGlyph(ncPlugin(machine, kind) || { id: kind }));
  // A permission mode's name (a session's page shows it too, 12), and the choices of it. Codex's own setting is one of its
  // app's, the last.
  const launchPermText = (id, kind, i, key) => (NC_PERM[kind]?.[id]?.[i] ? tx(`nc.perm.${kind}.${id}${key}`, NC_PERM[kind][id][i]) : "");
  const launchPermLabel = (id, kind) => launchPermText(id, kind, 0, "") || id;
  const launchPermOption = (id, kind, value = id) =>
    `<option value="${esc(value)}" data-short="${esc(launchPermText(id, kind, 2, "Short"))}" data-sub="${esc(launchPermText(id, kind, 1, "Sub"))}">${esc(launchPermLabel(id, kind))}</option>`;
  const launchPermOptions = (ids, kind) => ids.map((id) => launchPermOption(id, kind)).join("");

  // A project by its tree id (PROJ_INBOX = uncategorized; by default the open project page's) as
  // { id ("" = uncategorized), name, ico }, or null.
  function projLaunchTarget(at = view === "projects" ? projUI.at : "") {
    if (!at) return null;
    if (at === PROJ_INBOX) return { id: "", name: tx("projects.inbox", "未归类"), ico: `<span class="proj-ico">${PROJ_INBOX_SVG}</span>` };
    const p = (projUI.list || []).find((x) => x.id === at);
    return p ? { id: p.id, name: String(p.name || p.id), ico: projIco(p) } : null;
  }
  // This hub's computers that are on now ("" is the hub's own), and the agents one can start.
  const ncMachines = () => projMachines().filter((m) => m.online);
  // The picker's: a quoted file's computer only.
  const plMachines = () => ncMachines().filter((m) => projLn.only === null || m.id === projLn.only);
  // Why a quote can't go ("" if it can): its project is gone, or the computer it goes from is off.
  function plRefused(project, machine) {
    if (project === null || (project && !(projUI.list || []).some((p) => p.id === project))) return tx("projects.errGone", "这个项目已不存在");
    if (machine === null || ncMachines().some((m) => m.id === machine)) return "";
    return tx("ext.continueOffline", "{machine} 现在不在线，连上后才能继续。", { machine: projMachines().find((m) => m.id === machine)?.name || machine });
  }
  function ncAgents(machine) {
    return [...Object.keys(NC_KINDS).filter((k) => builtinAgentOn(k, machine)).map((k) => ({ kind: k, cmd: NC_KINDS[k] })),
      ...standalonePluginsFor(machine).filter((p) => p.installed && !(p.id in NC_KINDS)).map((p) => ({ kind: p.id, cmd: p.id })),
      ...(machine || !builtinAgentOn("claude", "") ? [] : ncEngines.map((e) => ({ kind: e.id, cmd: NC_KINDS.claude })))];
  }

  function projLaunchHTML(t) {
    const ms = plMachines(), agents = ncAgents(projLn.machine), close = tx("common.close", "关闭");
    const machines = ms.length < 2 ? "" : `<fieldset class="pl-field"><legend>${esc(tx("launch.machine", "在哪台电脑上"))}</legend><div class="pl-machines">`
      + ms.map((m) => `<label class="pl-machine"><input type="radio" name="pl-machine" value="${esc(m.id)}"${m.id === projLn.machine ? " checked" : ""}><span>${esc(m.name || tx("projects.dirLocal", "本机"))}</span></label>`).join("")
      + `</div></fieldset>`;
    const kinds = !agents.length ? `<p class="pl-empty">${esc(tx("launch.noInstalled", "这台电脑暂未检测到已安装的独立 Agent。"))}</p>`
      : `<div class="pl-kinds">` + agents.map((a) => {
        const key = ncFind(projLn.machine, a.kind, projLn.project, !!projLn.carry), draft = !!key && !!ncComposer?.hasDraft(key);
        return `<button type="button" class="pl-kind" data-pl-kind="${esc(a.kind)}"><span class="pl-icon">${ncGlyph(a.kind, projLn.machine)}</span><span><b>${esc(ncLabel(a.kind, projLn.machine))}</b>`
          + `<small${draft ? ' class="is-draft"' : ""}>${esc(draft ? tx("nc.hasDraft", "有未发送的草稿") : a.cmd)}</small></span></button>`;
      }).join("") + `</div>`;
    return `<header class="sheet-head"><h3 id="proj-launch-title">${esc(tx("projects.launch", "新建会话"))}</h3>`
      + (t ? `<span class="pl-project" title="${esc(t.name)}">${t.ico}<span>${esc(t.name)}</span></span>` : "")
      + `<button type="button" class="icon-btn" data-pl-close aria-label="${esc(close)}" title="${esc(close)}">${PROJ_X_SVG}</button></header>`
      + `<div class="sheet-body">${machines}<fieldset class="pl-field"><legend>${esc(tx("projects.launchAgent", "Agent"))}</legend>${kinds}</fieldset>`
      + `<p class="pl-hint">${esc(tx("nc.pickHint", "选好后进入空白对话，发出第一条消息时才保存会话。"))}</p></div>`;
  }
  function projLaunchPaint() {
    projLaunchDlg.innerHTML = projLaunchHTML(projLn.t);
  }
  // A computer's plugin agents come with its catalog, this one's Magpie engines with the Hub's launch prefs;
  // the picker repaints once both land.
  function projLaunchPlugins() {
    const seq = projLn.seq, machine = projLn.machine;
    Promise.all([loadAgentPlugins(machine), api("/api/super/launch-prefs", { local: true }).then(ncKeepEngines, () => {})]).then(() => {
      if (seq !== projLn.seq || machine !== projLn.machine || !projLaunchDlg.open) return;
      const at = document.activeElement?.dataset?.plKind;
      projLaunchPaint();
      if (at) plEl(`[data-pl-kind="${at.replace(/["\\]/g, "\\$&")}"]`)?.focus();
    }, () => {});
  }
  // fromProject: a project page's button (07e), which presets that project; at: a sidebar project row's ＋ (07f),
  // which presets that one by its tree id from any page. The sidebar's own ＋ keeps a draft's.
  // carry { text, machine }: a quote for project at's draft, added once an agent is picked; machine is the
  // quoted file's computer, the only one offered ("" the hub), or null (a link) for any. Refused, with
  // nothing opened, while that project is gone or that computer off.
  function projLaunchOpen(fromProject, at, carry) {
    if (!projLaunchDlg) return;
    const text = String(carry?.text || ""), only = text && typeof carry.machine === "string" ? carry.machine : null;
    const t = at ? projLaunchTarget(at) : fromProject && !text ? projLaunchTarget() : null, no = text && plRefused(t ? t.id : null, only);
    if (no) { toast(no, "attn"); return; }
    projLn.seq++;
    Object.assign(projLn, { t, project: t ? t.id : null, hash: location.hash, carry: text, only });
    const ms = plMachines();
    if (!ms.some((m) => m.id === projLn.machine)) projLn.machine = ms[0]?.id || "";
    projLaunchPaint();
    if (!projLaunchDlg.open) projLaunchDlg.showModal();
    (plEl("[data-pl-kind]") || plEl('[name="pl-machine"]:checked'))?.focus();
    projLaunchPlugins();
  }
  // Sign-out (07d resetProjects): the picker closes and every draft goes.
  function projLaunchReset() {
    projLn.seq++;
    if (projLaunchDlg?.open) projLaunchDlg.close();
    if (projLaunchDlg) projLaunchDlg.innerHTML = "";
    for (const [key, d] of ncDrafts) {
      ncComposer?.take(key);
      ncRelease(d);
      ncCancelWarm(d);
      ncDropFollowUp(d);
    }
    for (const o of ncTurns.values()) clearTimeout(o.timer);
    ncTurns.clear();
    // A transcript may have arrived before the last launch line unlocks the pane.
    for (const [id, stub] of launchStubs) {
      if (!stub.launch) continue;
      launchingPanes.delete(id);
      launchStubs.delete(id);
      launchSids.delete(id);
    }
    ncDrafts.clear();
    nc.key = "";
    if (view === "new") ncRender();
  }
  projLaunchDlg?.addEventListener("click", (e) => {
    if (e.target?.closest?.("[data-pl-close]")) { projLaunchDlg.close(); return; }
    const b = e.target?.closest?.("[data-pl-kind]");
    if (!b) return;
    const k = projLn.carry ? ncFind(projLn.machine, b.dataset.plKind, projLn.project, true) : null;
    const no = projLn.carry && (plRefused(projLn.project, projLn.machine) || (ncDrafts.get(k)?.busy && ncTaken(k, projLn.project)));
    if (no) { toast(no, "attn"); projLaunchDlg.close(); return; }
    ncStart(projLn.machine, b.dataset.plKind, projLn.project, projLn.carry);
  });
  projLaunchDlg?.addEventListener("change", (e) => {
    if (e.target?.name !== "pl-machine") return;
    projLn.machine = e.target.value;
    projLaunchPaint();
    plEl('[name="pl-machine"]:checked')?.focus();
    projLaunchPlugins();
  });
  projLaunchDlg?.addEventListener("close", () => {
    if (projLaunchDlg.open) return;
    projLn.seq++;
    projLn.carry = "";
    projLaunchDlg.innerHTML = "";
  });
  addEventListener("hashchange", () => { if (projLaunchDlg?.open && location.hash !== projLn.hash) projLaunchDlg.close(); });

  // ── the blank chat
  // machine + kind's draft filed under project (null: any), other than skip.
  const ncFiled = (machine, kind, project, skip = "") =>
    [...ncDrafts].find(([k, x]) => k !== skip && x.machine === machine && x.kind === kind && (project === null || x.project === project))?.[0] || null;
  // The draft machine + kind opens under project (null: the plain ＋, the computer + agent's own, else any
  // left): the one filed there (one per project, ncTaken), else the computer + agent's own, which the pick
  // refiles. A quote (carry) never refiles one holding something for another project: null, it takes a
  // draft of its own beside it, which that project's ＋ finds again. Nor does a task's brief (12f's editTask, no
  // project) join one being sent, which is gone once it starts: one not being sent, else its own the same way.
  function ncFind(machine, kind, project, carry) {
    const key = ncKey(machine, kind), d = ncDrafts.get(key);
    if (project === null) {
      const k = d ? key : ncFiled(machine, kind, null) || key;
      if (!carry || !ncDrafts.get(k)?.busy) return k;
      return [...ncDrafts].find(([, x]) => x.machine === machine && x.kind === kind && !x.busy)?.[0] || (d ? null : key);
    }
    return ncFiled(machine, kind, project) || (!carry || !d || (!d.busy && !ncComposer?.hasDraft(key)) ? key : null);
  }
  // Why draft k keeps its place under project ("" if it can give it up): it is being sent or holds something.
  function ncTaken(k, project) {
    const x = ncDrafts.get(k);
    if (!x || (!x.busy && !ncComposer?.hasDraft(k))) return "";
    return (projLaunchTarget(project || PROJ_INBOX)?.name || project) + " · " + (x.busy ? tx("detail.sending", "发送中") : tx("nc.hasDraft", "有未发送的草稿"));
  }
  // Opens (or goes back to) machine + kind's draft (ncFind); a project page files it under its project.
  function ncStart(machine, kind, project, carry = "") {
    const key = ncFind(machine, kind, project, !!carry) || ncKey(machine, kind) + "\n" + ++nc.side;
    let d = ncDrafts.get(key);
    if (!d) {
      ncDrafts.set(key, d = { machine, kind, project: "", cwd: "", picked: false, autoFor: null, model: "", effort: "", perm: "",
        info: null, acts: NO_ACTS, perms: [], inited: false, busy: false, opening: "", carry: "" });
      d.ready = ncPrepare(d);
    }
    if (!d.busy) ncRelease(d); // returning to edit a failed launch
    if (project !== null && !d.busy) d.project = project;
    if (carry) d.carry = carry;
    nc.key = key;
    if (projLaunchDlg?.open) projLaunchDlg.close();
    if (location.hash === "#/new" && (d.opening || view === "pane")) route();
    else if (view === "new") { ncSyncScope(); ncOpen(); }
    else location.hash = "#/new";
  }
  // A new draft's start values, once: asks the Hub for the last pick here now (another browser's
  // counts; GET /api/super/launch-prefs), what the agent starts with on that computer (its actions:
  // whether a launch takes a model or an effort, the permission modes, whether its pane opens early and its
  // first message shows at once) and the agent's catalog, then takes that model and effort while the
  // catalog still has them. Nothing comes from another draft or an earlier answer; a failed ask leaves
  // the agent's own defaults, and no actions: it starts with none of these.
  async function ncPrepare(d) {
    const [prefs, info] = await Promise.all([
      api("/api/super/launch-prefs", { local: true }).catch(() => null),
      modelsFor(d.kind, d.machine).catch(() => null),
    ]);
    ncKeepEngines(prefs);
    const last = (Array.isArray(prefs?.models) ? prefs.models : []).find((x) => x.machine === d.machine && x.kind === d.kind);
    const acts = d.acts = prefs?.actions?.[d.machine]?.[d.kind] || NO_ACTS;
    d.info = info && typeof info === "object" ? info : {};
    d.perms = Array.isArray(acts.permissions) ? acts.permissions : [];
    d.perm = ncPermStart(d);
    d.model = acts.model && last && (d.info.models || []).some((x) => x.id === last.model) ? last.model : "";
    d.effort = acts.effort && last && effortsFor(d.info, d.kind, d.model).includes(last.effort) ? last.effort : "";
    d.inited = true;
    if (view === "new" && ncDraft() === d) ncRender();
  }
  function ncKeepEngines(prefs) {
    if (Array.isArray(prefs?.engines)) ncEngines = prefs.engines;
  }
  // The project's directories on d's computer that can start a session (as 07d last saw them).
  function ncProjectDirs(d) {
    const p = (projUI.list || []).find((x) => x.id === d.project);
    if (!p) return [];
    const seen = new Map(projUI.roots.filter((r) => r.project === p.id).map((r) => [projDirKey(r.machine, r.path), r]));
    return (p.directories || []).filter((x) => (x.machine || "") === d.machine && ["git", "plain", "offline", "error", undefined].includes(seen.get(projDirKey(d.machine, x.path))?.status))
      .map((x) => ({ path: x.path, display: tildeForMachine(x.path, d.machine), label: p.name }));
  }
  // Until the person picks a directory, it is the project's first usable one there (as linked), else none.
  function ncAutoCwd(d) {
    if (d.busy || d.picked || d.autoFor === d.project || (d.project && !projUI.list)) return;
    d.cwd = ncProjectDirs(d)[0]?.path || "";
    d.autoFor = d.project;
  }

  const ncSettings = (d) => ({ project: d.project, kind: d.kind, machine: d.machine, cwd: d.cwd, model: d.model, effort: d.effort, permission: d.perm });
  const NC_WARM_API = "/api/super/project-sessions/prewarm";
  // A terminal holds a CLI process. Release it when the draft leaves the page,
  // unless its first send is already taking it. The Hub also expires it on its own.
  function ncCancelWarm(d) {
    if (!d?.warm || d.kind === "codex" || d.busy) return;
    api(NC_WARM_API, { body: { kind: d.kind, warm: d.warm.token, cancel: true }, local: true, keepalive: true }).catch(() => {});
    d.warm = null;
  }
  addEventListener("pagehide", () => ncCancelWarm(ncDraft()));
  // Renew only on activity, never send draft contents, and never wait to launch.
  // Codex can prepare its connection before a scratch directory has a name.
  function ncWarm() {
    const d = view === "new" && ncDraft();
    if (!d?.inited || d.busy || d.machine) return;
    if (d.kind !== "codex" && (!d.cwd || !["claude", "agy"].includes(d.kind))) return ncCancelWarm(d);
    const body = ncSettings(d), key = JSON.stringify(body), at = Date.now();
    const prev = d.warm?.key === key ? d.warm : null;
    if (prev && at - prev.at < 30000) return;
    if (!prev) ncCancelWarm(d);
    d.warm = { key, at, token: prev?.token || newOpId() };
    api(NC_WARM_API, { body: { ...body, warm: d.warm.token }, local: true }).catch(() => {});
  }
  // Let a series of settings changes settle before preparing another thread.
  function ncWarmChanged() {
    const d = ncDraft();
    if (d?.warm && d.warm.key !== JSON.stringify(ncSettings(d))) ncCancelWarm(d);
    clearTimeout(nc.warmTimer);
    nc.warmTimer = setTimeout(ncWarm, 200);
  }

  function ncBind() {
    if (ncComposer) return;
    ncInput = composerEditor($("#nc-input"), { want: () => view === "new" && !!ncDraft() });
    ncInput.addEventListener("input", ncWarm);
    // c: the very draft sent, as beforeSend took it ({ key, d }). Its session links go by ID, what comes back of it is as
    // written, and only into it: signed out meanwhile (its files still uploading, its links resolving), a new draft may
    // have its key (gone).
    ncComposer = bindComposer($("#nc-composer"), ncInput, (text, c) => withSessionIDs(text, (t) => ncSend(t, c.key, c.d, text), "new"),
      () => ncDraft()?.machine || "", {
      scope: () => (view === "new" && ncDraft() && nc.key) || "",
      grow: () => grow($("#nc-input")),
      // Once sent (its files may still be uploading), the draft's settings hold until it starts or fails.
      beforeSend: () => {
        const d = ncDraft();
        if (!d || d.busy) return false;
        d.busy = true;
        ncRender();
        return { key: nc.key, d };
      },
      gone: (c) => ncDrafts.get(c.key) !== c.d,
      onSubmit: ncSubmit,
      onError: ({ d }, key, err) => {
        d.busy = false;
        if (view !== "pane" || current !== d.opening) { ncRelease(d); return; }
        launchStubs.get(d.opening).status = "failed";
        ncTurns.get(d.opening).error = err.message;
        renderHead();
        ncNotice(ncTurns.get(d.opening));
        return true;
      },
    });
    bindCiteSuggest(ncInput, { form: $("#nc-composer"), active: () => view === "new" && !!ncInput.editor });
    enhanceDirInput($("#nc-cwd"), {
      getMachine: () => ncDraft()?.machine || "", local: true,
      shortcuts: () => { const d = ncDraft(); return d ? ncProjectDirs(d) : []; },
    });
  }
  // The composer shows the open draft, and none off this page (02 route calls this on every route).
  function ncSyncScope() {
    if (!ncComposer) return;
    for (const d of ncDrafts.values()) if (view !== "new" || d !== ncDraft()) ncCancelWarm(d);
    ncComposer.syncScope();
    ncIn().syncMode?.();
  }
  function ncOpen() {
    ncBind();
    ncSyncScope();
    $("#nc-cwd")._dir?.close();
    ncRender();
    ncCarry();
    if (ncDraft() && !ncDraft().busy && shouldAutoFocusInput()) ncIn().focus({ preventScroll: true });
  }
  // A quote brought along joins its draft once that shows: at the end, on lines of its own, unless those lines
  // are there already; the text, selection and files there stay, and nothing is sent. Into an empty one, the
  // caret goes on the line after it.
  function ncCarry() {
    const d = ncDraft(), q = d?.carry, el = ncIn();
    if (!q || d.busy) return;
    d.carry = "";
    const v = String(el.value || ""), s = el.selectionStart, e = el.selectionEnd;
    if (("\n" + v + "\n").includes("\n" + q + "\n")) return;
    el.setSelectionRange(v.length, v.length);
    insertPastedText(el, v ? (v.endsWith("\n") ? "" : "\n") + q : q + "\n");
    if (v) el.setSelectionRange(s, e);
  }
  function ncRender() {
    const d = ncDraft(), main = $("#nc-main");
    if (!main) return;
    main.classList.toggle("is-empty", !d);
    main.classList.toggle("is-busy", !!d?.busy);
    // A sent draft's box takes nothing more (typing, files, Enter): it would stay behind under this key.
    $("#nc-composer").inert = !!d?.busy;
    $("#nc-discard").hidden = !d;
    if (!d) {
      $("#nc-who").innerHTML = "";
      $("#nc-hero").textContent = tx("nc.emptyTitle", "选一个 Agent 开始新对话");
      return;
    }
    if (!projUI.list && !projUI.pBusy) loadProjects(); // its projRepaint brings the choices (ncProjectsSync)
    const where = d.machine || ncMachines().length > 1 ? projMachines().find((x) => x.id === d.machine)?.name || tx("projects.dirLocal", "本机") : "";
    $("#nc-who").innerHTML = `<span class="nc-ico" aria-hidden="true">${ncGlyph(d.kind, d.machine)}</span><b>${esc(ncLabel(d.kind, d.machine))}</b>`
      + (where ? `<span>· ${esc(where)}</span>` : "");
    $("#nc-hero").textContent = tx("nc.title", "要做点什么？");
    ncIn().placeholder = tx("nc.inputPh", "给 {agent} 发第一条消息", { agent: ncLabel(d.kind, d.machine) });
    $("#nc-discard").disabled = d.busy;
    $("#nc-cwd").readOnly = d.busy;
    $("#nc-cite").disabled = d.busy;
    syncPick($("#nc-cite"));
    ncRenderCtx();
    ncFillModels();
    ncFillPerm();
    ncWarm();
  }
  // Under the box: the project, the directory and its branch.
  function ncRenderCtx() {
    const d = ncDraft();
    if (!d) return;
    ncFillProjects(d);
    ncShowCwd(d);
    ncBranch();
  }
  // The project choices as 07d has them; a directory not picked follows the project (ncAutoCwd). A project deleted
  // meanwhile leaves the draft uncategorized.
  function ncFillProjects(d) {
    const sel = $("#nc-project"), list = projUI.list || [];
    if (!d.busy && projUI.list && !list.some((p) => p.id === d.project)) d.project = "";
    ncAutoCwd(d);
    sel.innerHTML = `<option value="" data-sub="${esc(tx("nc.projectAuto", "按工作目录归类"))}">${esc(tx("projects.inbox", "未归类"))}</option>`
      + list.map((p) => `<option value="${esc(p.id)}">${esc(p.name)}</option>`).join("")
      + (d.project && !list.some((p) => p.id === d.project) ? `<option value="${esc(d.project)}">${esc(tx("projects.loading", "正在加载…"))}</option>` : "");
    sel.value = d.project;
    sel.disabled = d.busy;
    syncPick(sel);
  }
  // 07d's lists changed (projRepaint, also after every sessions load; projUI.onRepaint, below): the open
  // page's project choices follow; the directory and branch are read again only when the directory
  // followed a project in.
  function ncProjectsSync() {
    const d = view === "new" ? ncDraft() : null;
    if (!d) return;
    const cwd = d.cwd, project = d.project;
    ncFillProjects(d);
    if (d.project !== project || d.cwd !== cwd) ncWarmChanged();
    if (d.cwd === cwd) return;
    ncShowCwd(d);
    ncBranch();
  }
  // From the draft's own catalog once it is ready, where its actions say a launch takes a model or an
  // effort; until then the choices wait, disabled.
  function ncFillModels() {
    const d = ncDraft(), mSel = $("#nc-model"), eSel = $("#nc-effort");
    if (!d) return;
    const { effs, html } = d.inited && d.acts.effort ? launchEffortOptions(d.info, d.kind, d.model) : { effs: [], html: "" };
    mSel.innerHTML = d.inited ? launchModelOptions(d.info) : `<option value="">${esc(tx("nc.loading", "读取中…"))}</option>`;
    eSel.innerHTML = html;
    if (!effs.includes(d.effort)) d.effort = "";
    mSel.value = d.model;
    eSel.value = d.effort;
    mSel.hidden = d.inited && !d.acts.model;
    eSel.hidden = !effs.length;
    if (mSel.hidden && pickOpen === mSel) closePick();
    if (eSel.hidden && pickOpen === eSel) closePick();
    mSel.disabled = mSel.hidden || d.busy || !d.inited;
    eSel.disabled = eSel.hidden || d.busy;
    syncPick(mSel);
    syncPick(eSel);
  }
  // The mode a new draft has picked: Codex's reviewer answers for the person, where it can be told to.
  const ncPermStart = (d) => (d.kind === "codex" && d.perms.includes("auto-review") ? "auto-review" : "");
  // Modes the agent starts in there, as its actions list them (none on a computer whose Calico would ignore them).
  function ncFillPerm() {
    const d = ncDraft(), sel = $("#nc-perm");
    if (!d) return;
    const ids = d.inited ? d.perms : [];
    if (!ids.includes(d.perm)) d.perm = "";
    const kind = ncEngine(d.machine, d.kind) ? "claude" : d.kind, modes = launchPermOptions(ids, kind);
    const own = d.own ? tx("nc.permDefaultAs", "默认（{mode}）", { mode: launchPermLabel(d.own, kind) }) : tx("nc.permDefault", "默认权限");
    sel.innerHTML = kind === "codex" ? modes + launchPermOption("custom", kind, "")
      : `<option value="" data-sub="${esc(tx("calico.agentOwnSettingShort", "agent 自己的设置"))}">${esc(own)}</option>` + modes;
    sel.value = d.perm;
    sel.hidden = !ids.length;
    sel.disabled = sel.hidden || d.busy;
    syncPick(sel);
    sel._pick?.classList.toggle("changed", d.perm !== ncPermStart(d));
  }
  // The mode it starts in there when none is picked, as its own settings say; the Hub reads this computer's alone.
  async function ncOwnPerm(d) {
    const q = `kind=${encodeURIComponent(ncEngine(d.machine, d.kind) ? "claude" : d.kind)}&cwd=${encodeURIComponent(d.cwd)}`;
    if (d.machine) return;
    const seq = d.ownSeq = (d.ownSeq || 0) + 1;
    const own = (await api("/api/super/launch-perm?" + q, { local: true }).catch(() => null))?.mode || "";
    if (d.ownSeq !== seq || own === (d.own || "")) return;
    d.own = own;
    if (view === "new" && ncDraft() === d) ncFillPerm();
  }
  // A repository root's branches are its worktrees: picking one starts the session there.
  async function ncBranch() {
    const d = ncDraft(), sel = $("#nc-branch"), note = $("#nc-error"), seq = ++nc.bSeq, path = d?.cwd || "";
    sel.hidden = true;
    syncPick(sel);
    note.textContent = "";
    if (d) ncOwnPerm(d);
    if (!path) return;
    const v = await projDirInfo(d.machine, path);
    if (seq !== nc.bSeq || ncDraft() !== d || d.cwd !== path) return;
    if (v?.status === "missing" || v?.status === "invalid") note.textContent = v.error || tx("projects.dirMissing", "目录不存在");
    const wts = projWts(v);
    if (!wts.length) return;
    sel.innerHTML = wts.map((w) => `<option value="${esc(w.path)}" data-sub="${esc(w.display || w.path)}">${esc(projBranch(w))}</option>`).join("");
    sel.value = wts.some((w) => w.path === v.path) ? v.path : wts[0].path;
    sel.hidden = false;
    sel.disabled = wts.length < 2 || d.busy;
    syncPick(sel);
  }
  // The directory reads as people write it (home as ~), its last part in view.
  function ncShowCwd(d) {
    const el = $("#nc-cwd"), shown = d.cwd ? tildeForMachine(d.cwd, d.machine) : "";
    if (el.value !== shown && document.activeElement !== el) el.value = el.defaultValue = shown; // filled in, not written (11c)
    el.title = shown;
    el.scrollLeft = el.scrollWidth;
  }
  // Typed or picked, the directory goes as the field says it.
  function ncSetCwd(v) {
    const d = ncDraft();
    if (!d || d.busy) return;
    Object.assign(d, { cwd: String(v || "").trim(), picked: true });
    ncShowCwd(d);
    ncBranch();
    ncWarmChanged();
  }
  // An unsent draft anywhere (11c asks before reloading for an update).
  function ncHasDraft() {
    return !!ncComposer && (ncComposer.hasParkedDraft() || !!(nc.key && ncComposer.hasDraft(nc.key)));
  }

  // The first turn is for display only. It never enters the Hub's transcript, its
  // patch offsets, or the queue of follow-ups. It follows this launch to its pane.
  const ncTurns = new Map();
  function ncSubmit({ d }, draft, files) {
    const id = d.opening = (d.local ||= "new:" + newOpId());
    const text = formatWithFiles(files.filter((f) => f.path), draft);
    const msg = { kind: "user", text, started_at: Date.now(), turn_id: "opening" };
    ncTurns.set(id, { msg, local: true });
    launchStubs.set(id, { pane_id: id, unbound: true, is_agent: true, kind: d.kind, machine: d.machine, cwd: d.cwd,
      launch: d, status: "working", actions: { read: true } });
    launchingPanes.add(id);
    route();
  }
  function ncDropFollowUp(d) {
    if (d.local) $("#composer")?._revokeFiles?.(paneComposer.take("p:" + d.local).files);
  }
  function ncRelease(d) {
    if (!d.opening) return;
    launchingPanes.delete(d.opening);
    launchStubs.delete(d.opening);
    ncTurns.delete(d.opening);
    d.opening = "";
  }
  function ncOpening(id, v) {
    const o = ncTurns.get(id);
    if (!o) return null;
    if ((o.sid && v?.sid && o.sid !== v.sid) || (o.binding && v?.binding && o.binding !== v.binding)) {
      clearTimeout(o.timer);
      ncTurns.delete(id);
      return null;
    }
    return o;
  }
  function ncShowOpening(th) {
    th._opening = view === "pane" && current && curMode() === "chat" ? ncOpening(current, find(current)) : null;
    ncNotice(th._opening);
    if (th._opening) {
      th._placeKey = "";
      th._liveEarlier = 0;
      th._fresh = true;
      drawThread([], th);
    }
  }
  function ncNotice(o) {
    const box = $("#launch-notice");
    // Launch replies, the delivery timer and terminal alerts arrive independently.
    // Neither a reply nor a timeout dismisses an outstanding login or trust prompt.
    const st = o && $("#thread")?._startup, alert = st?.alert && startupAlertHtml(st);
    const message = o?.error || (!alert && o?.late && tx("detail.echoUnconfirmed", "未确认送达"));
    const edit = o?.local && o.error ? '<button type="button" class="btn ghost small">' + esc(tx("nc.editRetry", "编辑并重试")) + '</button>' : "";
    box.hidden = !(message || alert);
    setHTML(box, [alert, message && esc(message) + edit].filter(Boolean).join("<br>"));
  }
  $("#launch-notice")?.addEventListener("click", (e) => {
    const d = ncDraft();
    if (!d?.opening || d.opening !== current || d.busy || !e.target.closest("button")) return;
    ncRelease(d);
    route(); // bindComposer already restored the original text and files
  });

  // The first answer is either a pane still starting (NDJSON), or the whole
  // result (including native Codex). Only an explicit refusal restores a draft.
  async function ncSend(text, key, d, draft) {
    const live = () => ncDrafts.get(key) === d;
    if (!live()) throw new Error(tx("nc.gone", "这个新对话已经不在了"));
    const o = ncTurns.get(d.opening);
    if (o.msg.text !== draft) {
      o.msg = { ...o.msg, text: draft }; // uploads have landed
      if (view === "pane" && current === d.opening) drawThread([]);
    }
    await d.ready;
    if (!live()) throw new Error(tx("nc.gone", "这个新对话已经不在了"));
    if (view === "pane" && current === d.opening) renderHead();
    const body = ncSettings(d);
    if (d.warm?.key === JSON.stringify(body)) body.warm = d.warm.token;
    d.warm = null;
    body.prompt = text;
    const gen = projUI.gen, valid = () => projUI.gen === gen;
    const opened = (r, scope) => {
      if (!live()) return;
      const here = view === "pane" && current === d.opening && location.hash === "#/new";
      const id = r.pane_id, sid = scope || noteLaunch(r);
      paneComposer.rekey("p:" + d.opening, sid);
      ncRelease(d);
      ncDrafts.delete(key);
      if (nc.key === key) nc.key = "";
      Object.assign(o, { local: false, sid: r.sid, binding: r.binding });
      ncTurns.set(id, o);
      if (!scope) launchStubs.set(id, { ...r, is_agent: true, kind: d.kind, machine: d.machine, cwd: r.cwd || d.cwd,
        status: r.error ? "error" : "working", actions: { read: true, terminal: !r.backend } });
      launchStubs.get(id).launch = d;
      if (d.cwd) recordRecentDir(d.machine, tildeForMachine(d.cwd, d.machine));
      loadSessions();
      if (here) {
        replaceHash("#/p/" + encodeURIComponent(id));
        route();
      } else {
        const open = () => { if (valid()) location.hash = "#/p/" + encodeURIComponent(id); };
        toast(tx("projects.launchDone", "已创建 {agent} 会话", { agent: ncLabel(d.kind, d.machine) }), "",
          { key: "nc:" + id, action: { label: tx("projects.launchOpen", "打开会话"), run: open } });
      }
      return sid;
    };
    const settled = (last, pane, scope) => {
      if (!valid() || ncTurns.get(pane) !== o) return;
      const id = last?.pane_id || pane;
      if (id !== pane) {
        ncTurns.delete(pane);
        o.binding = last.binding;
        ncTurns.set(id, o);
      }
      const here = () => view === "pane" && current === id && curMode() === "chat";
      if (last?.sent === false || ((last?.error || last?.warning) && !last.sent)) {
        o.error = last.warning || last.error || tx("detail.echoUnconfirmed", "未确认送达");
        paneComposer.putBack(scope, draft);
      } else if (!last) o.late = true;
      if (here()) { ncNotice(o); renderHead(); }
      o.timer = setTimeout(() => {
        if (ncTurns.get(id) !== o) return;
        o.late = true;
        if (here()) { ncNotice(o); renderHead(); }
        // Like the thread cache, keep recent chats even when their tab is away.
        // Never evict a launch in flight or the one being read.
        for (const [k, turn] of ncTurns) {
          if (ncTurns.size <= 20) break;
          if (turn.late && k !== current) ncTurns.delete(k);
        }
      }, PANE_ECHO_TTL_MS);
      return here() && !!o.error;
    };
    let r;
    try {
      r = d.acts.early ? await launchEarly(body, NC_API, { local: true, echo: !!d.acts.echo, draft, current: valid, onFirst: opened, onLast: settled })
        : await api(NC_API, { body, local: true });
      if (!r?.pane_id) throw new Error(tx("nc.gone", "这个新对话已经不在了"));
    } catch (err) {
      if (!err?.data?.pane_id) throw err;
      r = { ...err.data, sent: false, warning: err.message };
    }
    if (!live()) return; // already opened by the first line, or signed out
    const scope = opened(r);
    settled(r, r.pane_id, scope);
    if (r.warning) toast(r.warning, "attn");
  }

  // A draft being sent keeps what it was sent with.
  const ncEditable = () => { const d = ncDraft(); return d && d.inited && !d.busy ? d : null; };
  $("#nc-model")?.addEventListener("change", (e) => { const d = ncEditable(); if (d) d.model = e.target.value; ncFillModels(); ncWarmChanged(); });
  $("#nc-effort")?.addEventListener("change", (e) => { const d = ncEditable(); if (d) d.effort = e.target.value; ncFillModels(); ncWarmChanged(); });
  $("#nc-perm")?.addEventListener("change", (e) => { const d = ncEditable(); if (d) d.perm = e.target.value; ncFillPerm(); ncWarmChanged(); });
  $("#nc-project")?.addEventListener("change", (e) => {
    const d = ncDraft(), v = e.target.value;
    if (!d || d.busy) return;
    // One draft per project here: one there being sent or holding something stays (the choice goes back);
    // an empty one gives way.
    const k = ncFiled(d.machine, d.kind, v, nc.key), no = ncTaken(k, v);
    if (no) { toast(no, "attn"); ncFillProjects(d); return; }
    if (k) { ncDropFollowUp(ncDrafts.get(k)); ncDrafts.delete(k); ncComposer?.take(k); }
    d.project = v;
    ncRenderCtx();
    ncWarmChanged();
  });
  $("#nc-cwd")?.addEventListener("input", (e) => { const d = ncDraft(); if (d && !d.busy) Object.assign(d, { cwd: String(e.target.value || "").trim(), picked: true }); });
  $("#nc-cwd")?.addEventListener("change", (e) => ncSetCwd(e.target.value));
  $("#nc-cwd")?.addEventListener("blur", (e) => { e.target.scrollLeft = e.target.scrollWidth; });
  $("#nc-branch")?.addEventListener("change", (e) => ncSetCwd(e.target.value));
  $("#nc-pick")?.addEventListener("click", () => projLaunchOpen());

  projUI.onRepaint = ncProjectsSync;

  // @: one of the person's own sessions (the sidebar's, as rankSessionCiteCandidates ranks them) goes into
  // the draft at the caret as its link, as typing @ in the box puts it, to edit or send like any text; sent,
  // it becomes the session's ID and the command that reads it (withSessionIDs). Nothing is read, sent or
  // changed anywhere else. The list is drawn as the chip opens (until then it holds only its "@" option, index.html).
  const NC_CITE_MAX = 20;
  function ncFillCite() {
    const sel = $("#nc-cite");
    if (!sel || sel.disabled) return;
    sel._items = rankSessionCiteCandidates("", NC_CITE_MAX);
    sel.innerHTML = `<option value="" data-short="@" disabled>${esc(sel._items.length ? tx("nc.citePick", "选一个会话插入引用") : tx("nc.citeNone", "还没有可以引用的会话"))}</option>`
      + sel._items.map((it) => `<option value="${esc(it.target)}" data-sub="${esc([it.summary, it.when].filter(Boolean).join(" · "))}">${esc(it.label)}</option>`).join("");
    sel.value = "";
    syncPick(sel);
  }
  function ncCite(item) {
    const d = ncDraft(), inp = ncIn();
    if (!SESSION_REF_TARGET_RE.test(String(item?.target || "")) || !d || d.busy) return;
    applySuperInputCiteValue(inp, insertCiteTokenIntoValue(inp.value, inp.selectionStart, inp.selectionEnd, item.label, item.target));
  }
  $("#nc-cite")?._pick?.addEventListener("pointerdown", ncFillCite);
  $("#nc-cite")?._pick?.addEventListener("focus", ncFillCite);
  $("#nc-cite")?.addEventListener("change", (e) => {
    const v = e.target.value, item = v ? e.target._items?.find((it) => it.target === v) : null;
    e.target.value = "";
    syncPick(e.target);
    if (item) ncCite(item);
  });
  $("#nc-discard")?.addEventListener("click", async () => {
    const d = ncDraft();
    if (!d || d.busy) return;
    if (ncComposer?.hasDraft(nc.key) && !await askUser({ icon: "trash", danger: true, title: tx("nc.discardConfirm", "放弃这个新对话？"),
      text: [tx("nc.discardNote", "写好的内容和附件都会丢掉。")], ok: tx("nc.discard", "放弃") })) return;
    if (ncDraft() !== d) return;
    const taken = ncComposer?.take(nc.key);
    $("#nc-composer")?._revokeFiles?.(taken?.files);
    ncCancelWarm(d);
    ncDropFollowUp(d);
    ncDrafts.delete(nc.key);
    nc.key = "";
    goBack(true);
  });
