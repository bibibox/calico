  // ── New personal session, from the sidebar's ＋ or a project's (which files it there).
  // ＋ opens a blank chat (#/new) at once, on the agent last sent to. A panel in its composer switches the agent and its
  // model (ncDrawRuns), picks beside it the effort and permission; the row under it the computer, project, folder and branch. The words stay throughout.
  // Local Codex, Claude Code and AGY can prepare in the background. Only the first send
  // creates the session and delivers that message (POST /api/super/project-sessions/new, which files it too).
  // Drafts live in page memory, each project's ＋ finding its own unsent one (ncFind): text and files in ncComposer's
  // scopes, settings in ncDrafts as ncNew has them. any: no computer asked for yet; kind: "" until the Hub's launch
  // prefs name one (ncChoose). carry: a quote that joins the text once it shows (ncCarry). cwd: as sent, which the Hub
  // reads as written for that computer ("~" its home), "" a new folder of its own; picked: the person chose it, else it
  // follows the project there (autoFor: the computer and project it was filled in for). from: the computer it moved from,
  // where a file known by its path alone still is. An agent's catalog (info),
  // modes (perms) and start model / effort come once per draft, when ready settles (ncPrepare); runs: what was picked
  // for the draft's other agents, last: the agent it had on each computer. The permission mode starts at the agent's own each time, named where known (own,
  // ncOwnPerm), Codex's at ncPermStart. busy: a send holds its settings.
  const NC_API = "/api/super/project-sessions/new";
  const NC_KINDS = ["claude", "codex", "agy", "windows-codex", "doubao", "cursor", "pi", "omp"];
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
  const NC_WARN_SVG = '<svg class="nc-warn" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4.5l8.5 15h-17zM12 10v4.5M12 17v.1"/></svg>';
  const ncDrafts = new Map();
  const nc = { key: "", seq: 0, bSeq: 0 };
  let ncComposer = null, ncInput = null;
  const ncNew = (over) => ({ machine: "", kind: "", any: false, project: "", cwd: "", picked: false, autoFor: null, model: "", effort: "", perm: "",
    acts: NO_ACTS, perms: [], runs: {}, last: {}, inited: false, busy: false, opening: "", carry: "", ...over });
  function ncDraft() { return ncDrafts.get(nc.key) || null; }
  const ncShown = (d) => view === "new" && ncDraft() === d;
  const ncIn = () => ncInput || $("#nc-input");
  const ncPlugin = (machine, kind) => standalonePluginsFor(machine).find((p) => p.id === kind);
  // Claude Code through another Magpie the Hub's computer found ({ id, label }, launch-prefs): an agent of its own there.
  let ncEngines = [];
  const ncEngine = (machine, kind) => (machine ? null : ncEngines.find((e) => e.id === kind));
  const ncLabel = (kind, machine) => AGENT_LABEL[kind] || ncPlugin(machine, kind)?.label || ncEngine(machine, kind)?.label || kind;
  // The agent an engine is: Claude Code, whichever Magpie its models come from.
  const ncMain = (machine, kind) => (ncEngine(machine, kind) ? "claude" : kind);
  const ncGlyph = (kind, machine) => (NC_KINDS.includes(kind) ? engineGlyph(kind) : ncEngine(machine, kind) ? engineGlyph("claude") : pluginGlyph(ncPlugin(machine, kind) || { id: kind }));
  // A permission mode's name (a session's page shows it too, 12), and the choices of it. Codex's own setting is one of its
  // app's, the last.
  const launchPermText = (id, kind, i, key) => (NC_PERM[kind]?.[id]?.[i] ? tx(`nc.perm.${kind}.${id}${key}`, NC_PERM[kind][id][i]) : "");
  const launchPermLabel = (id, kind) => launchPermText(id, kind, 0, "") || id;
  const launchPermOption = (id, kind, value = id) =>
    `<option value="${esc(value)}" data-short="${esc(launchPermText(id, kind, 2, "Short"))}" data-sub="${esc(launchPermText(id, kind, 1, "Sub"))}">${esc(launchPermLabel(id, kind))}</option>`;
  const launchPermOptions = (ids, kind) => ids.map((id) => launchPermOption(id, kind)).join("");

  // What a project's drafts are filed under, by its tree id (PROJ_INBOX = uncategorized, ""), or null when it is gone.
  const projLaunchTarget = (at) => (at === PROJ_INBOX ? "" : (projUI.list || []).some((p) => p.id === at) ? at : null);
  // This hub's computers that are on now ("" is the hub's own), and the agents one can start.
  const ncMachines = () => projMachines().filter((m) => m.online);
  // Why a quote can't go ("" if it can): its project is gone, or the computer it goes from is off.
  function plRefused(project, machine) {
    if (project === null) return tx("projects.errGone", "这个项目已不存在");
    if (machine === null || ncMachines().some((m) => m.id === machine)) return "";
    return tx("ext.continueOffline", "{machine} 现在不在线，连上后才能继续。", { machine: projMachines().find((m) => m.id === machine)?.name || machine });
  }
  // The agents a computer can start, by kind: its built-in ones, Claude Code's other Magpies here beside it, and its
  // installed plugins.
  function ncAgents(machine) {
    return [...NC_KINDS.filter((k) => builtinAgentOn(k, machine)).flatMap((k) => (k === "claude" && !machine ? [k, ...ncEngines.map((e) => e.id)] : k)),
      ...standalonePluginsFor(machine).filter((p) => p.installed && !NC_KINDS.includes(p.id)).map((p) => p.id)];
  }

  // at: a project's ＋ (07f), by its tree id; fromProject alone: the open project page's button (07e). The plain ＋ has neither.
  // carry { text, machine }: a quote for project at's draft; machine is the quoted file's computer, which the draft
  // moves to ("" the hub), or null (a link) for any. Refused, with nothing opened, while that project is gone or that computer off.
  function projLaunchOpen(fromProject, at = fromProject && view === "projects" ? projUI.at : "", carry) {
    const text = String(carry?.text || ""), machine = text && typeof carry.machine === "string" ? carry.machine : null;
    const project = at ? projLaunchTarget(at) : null, no = text && plRefused(project, machine);
    if (no) { toast(no, "attn"); return; }
    ncStart(project, { machine, carry: text });
  }
  // Sign-out (07d resetProjects): every draft goes.
  function projLaunchReset() {
    if (ncRunsOpen()) $("#nc-runs").hidePopover();
    for (const p of ncPending.values()) ncFinish(p);
    ncClearStored();
    for (const key of ncDrafts.keys()) ncDrop(key);
    for (const o of ncTurns.values()) clearTimeout(o.timer);
    ncTurns.clear();
    // A transcript may have arrived before the last launch line unlocks the pane.
    for (const [id, stub] of launchStubs) {
      if (!stub.launch) continue;
      launchingPanes.delete(id);
      launchStubs.delete(id);
      launchSids.delete(id);
    }
    nc.key = "";
    if (view === "new") ncRender();
  }

  // ── the blank chat
  // Whether draft key has something to lose; one that doesn't gives way to the next ＋.
  const ncHolds = (key) => !!(ncDrafts.get(key)?.carry || ncComposer?.hasDraft(key));
  function ncDrop(key) {
    const d = ncDrafts.get(key);
    ncComposer?.take(key);
    ncRelease(d);
    ncCancelWarm(d);
    ncDropFollowUp(d);
    ncDrafts.delete(key);
  }
  // The unsent draft of project (null: any), the one last open before the others. on { machine, kind }: with that agent only.
  function ncFind(project, on) {
    return [nc.key, ...ncDrafts.keys()].find((k) => {
      const x = ncDrafts.get(k);
      return x && !x.busy && ncHolds(k) && (project === null || x.project === project) && (!on || (x.machine === on.machine && x.kind === on.kind));
    });
  }
  // Goes back to project's unsent draft, else opens a new one there: with that agent where a kind is asked for (12f), else
  // ncChoose's. machine: the computer a quoted file is on. One being sent is left to it.
  function ncStart(project, { machine = null, kind = "", carry = "" } = {}) {
    let key = ncFind(project, kind && { machine, kind });
    for (const [k, x] of ncDrafts) if (k !== key && !x.busy && !ncHolds(k)) ncDrop(k);
    let d = ncDrafts.get(key);
    if (!d) {
      key = "new" + ++nc.seq;
      d = ncNew({ machine: machine || "", kind, any: machine === null, project: project || "" });
      if (d.any) d.machine = ncOn(d)[0] || "";
      ncDrafts.set(key, d);
      d.ready = ncPrepare(d);
    } else if (machine !== null && machine === d.machine) d.any = false;
    else if (machine !== null) {
      ncMove(d, machine);
      toast(tx("nc.movedFor", "已换到 {machine}，引用的文件在那台电脑上", { machine: ncWhere(machine) }));
    }
    ncRelease(d); // returning to edit a failed launch
    if (carry) d.carry += (d.carry && "\n") + carry;
    nc.key = key;
    if (view === "new") { ncSyncScope(); ncOpen(); }
    else if (location.hash === "#/new") route();
    else location.hash = "#/new";
  }
  // The start values of d's agent, once: what the Hub says as the draft begins (GET /api/super/launch-prefs: the agent last
  // used, each one's last model and effort, another browser's counting too, and what it starts with on that computer, its
  // actions: whether a launch takes a model or an effort, the permission modes, whether its pane opens early and its
  // first message shows at once) and the agent's catalog, then takes that model and effort while the
  // catalog still has them. Nothing comes from another draft or an earlier answer; a failed ask leaves
  // the agent's own defaults, and no actions: it starts with none of these. picked: what this draft had it at before.
  async function ncPrepare(d, picked = {}) {
    const seq = d.seq = (d.seq || 0) + 1, catalog = (localInfo) => d.kind && modelsFor(d.kind, d.machine, { localInfo }).catch(() => null);
    const ask = () => (d.prefs = api("/api/super/launch-prefs", { local: true }).catch(() => null)), asked = catalog();
    const models = () => (Array.isArray(prefs?.models) ? prefs.models : []);
    let prefs = await (d.prefs || ask());
    if (d.seq !== seq) return d.ready; // another agent picked meanwhile
    ncKeepEngines(prefs);
    if (!d.kind) {
      const at = await ncChoose(d, models());
      if (d.seq !== seq) return d.ready;
      ncPlace(d, at.machine, at.kind);
      if (ncShown(d)) ncRender(); // where it goes shows before its catalog is in
    }
    if (prefs && !prefs.actions?.[d.machine]) prefs = await ask(); // a computer that came on since
    if (d.seq !== seq) return d.ready;
    if (!prefs) d.prefs = null; // asked again for the next one
    // Only the initial automatic choice may use the catalog in this reply.
    const info = await (asked || catalog(seq === 1 ? prefs?.info : null));
    if (d.seq !== seq) return d.ready;
    const acts = d.acts = prefs?.actions?.[d.machine]?.[d.kind] || NO_ACTS;
    d.info = info && typeof info === "object" ? info : {};
    d.perms = Array.isArray(acts.permissions) ? acts.permissions : [];
    const pick = { ...models().find((x) => x.machine === d.machine && x.kind === d.kind), ...picked };
    d.perm = picked.permission ?? ncPermStart(d);
    d.model = acts.model && (d.info.models || []).some((x) => x.id === pick.model) ? pick.model : "";
    d.effort = acts.effort && effortsFor(d.info, d.kind, d.model).includes(pick.effort) ? pick.effort : "";
    d.inited = true;
    if (ncShown(d)) ncRenderSettings(d);
  }
  // The computers a draft may still go to: any that is on, with a project those that have its folder. Its own alone once
  // one is picked, a folder there is, or it is sent.
  const ncFree = (d) => d.any && !d.busy && !d.picked;
  function ncOn(d) {
    if (!ncFree(d)) return [d.machine];
    const on = ncMachines().map((m) => m.id), home = on.filter((id) => ncProject(d)?.directories?.some((x) => (x.machine || "") === id));
    return home.length ? home : on;
  }
  // The agent a draft starts on when nobody named one: the last one sent to that can still start, on whichever of those
  // computers that was, else the first that can.
  async function ncChoose(d, models) {
    const free = ncFree(d), on = ncOn(d);
    for (const { machine, kind } of [...models.filter((m) => m.at && on.includes(m.machine)), ...on.map((id) => ({ machine: id }))]) {
      const find = () => ncAgents(machine).find((k) => !kind || k === kind);
      if (!find()) await loadAgentPlugins(machine);
      if (free && !ncFree(d)) return ncChoose(d, models); // sent, or a folder picked, meanwhile
      if (find()) return { machine, kind: find() };
    }
    return { machine: d.machine, kind: "" };
  }
  // On another computer the folder is the project's there; a picked one stays behind.
  function ncPlace(d, machine, kind) {
    if (machine !== d.machine) {
      Object.assign(d, { from: d.from ?? d.machine, cwd: "", picked: false, autoFor: null });
      if (ncShown(d)) $("#nc-cwd")._dir?.close(); // open on the other one's folders
    }
    Object.assign(d, { machine, kind });
  }
  // Another agent for d ("": ncChoose's), here or on another computer, with what this draft had it at before. Claude Code
  // keeps its permission mode whichever Magpie it goes through.
  function ncUse(d, machine, kind) {
    if (d.busy || (machine === d.machine && kind === d.kind)) return;
    ncCancelWarm(d);
    const same = machine === d.machine && ncMain(machine, kind) === ncMain(d.machine, d.kind), at = machine + "\n" + kind;
    d.last[d.machine] = d.kind;
    if (d.inited) d.runs[d.machine + "\n" + d.kind] = { model: d.model, effort: d.effort, permission: d.perm };
    const picked = { ...d.runs[at], ...(same && d.inited ? { permission: d.perm } : {}) };
    ncPlace(d, machine, kind);
    Object.assign(d, { any: false, model: "", effort: "", perm: "", own: "", ownSeq: (d.ownSeq || 0) + 1, acts: NO_ACTS, perms: [], inited: false });
    d.ready = ncPrepare(d, picked);
    if (ncShown(d)) ncRender();
  }
  // On the agent this draft had there before, else the same one: another Magpie is this computer's own, on another one it is
  // that one's Claude Code.
  const ncMove = (d, machine) => ncUse(d, machine, [d.last[machine], d.kind, ncMain(d.machine, d.kind)].find((k) => ncAgents(machine).includes(k)) || "");
  function ncKeepEngines(prefs) {
    if (Array.isArray(prefs?.engines)) ncEngines = prefs.engines;
  }
  const ncProject = (d) => (projUI.list || []).find((x) => x.id === d.project);
  // The project's directories on d's computer that can start a session (as 07d last saw them).
  function ncProjectDirs(d) {
    const p = ncProject(d);
    if (!p) return [];
    const seen = new Map(projUI.roots.filter((r) => r.project === p.id).map((r) => [projDirKey(r.machine, r.path), r]));
    return (p.directories || []).filter((x) => (x.machine || "") === d.machine && ["git", "plain", "offline", "error", undefined].includes(seen.get(projDirKey(d.machine, x.path))?.status))
      .map((x) => ({ path: x.path, display: tildeForMachine(x.path, d.machine), label: p.name }));
  }
  // Until the person picks a directory, it is the project's first usable one there (as linked), else none.
  function ncAutoCwd(d) {
    const at = d.machine + "\n" + d.project;
    if (d.busy || d.picked || d.autoFor === at || (d.project && !projUI.list)) return;
    d.cwd = ncProjectDirs(d)[0]?.path || "";
    d.autoFor = at;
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
    if (!d?.inited || d.busy || d.machine || ncRunsOpen()) return; // still choosing among them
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
    // written, and only into it: signed out meanwhile (its files still uploading, its links resolving), it is gone.
    ncComposer = bindComposer($("#nc-composer"), ncInput, (text, c) => withSessionIDs(text, (t) => ncSend(t, c, text), "new"),
      () => ncDraft()?.machine || "", {
      scope: () => (view === "new" && ncDraft() && nc.key) || "",
      grow: () => grow($("#nc-input")),
      // Once sent (its files may still be uploading), the draft's settings hold until it starts or fails.
      beforeSend: () => {
        const d = ncDraft();
        if (!d || d.busy) return false;
        if (d.inited && !d.kind) { toast(tx("launch.noInstalled", "这台电脑暂未检测到已安装的独立 Agent。"), "attn"); return false; }
        d.busy = true;
        delete d.from; // its files are all where it goes
        const box = $("#nc-composer .cbox")?.getBoundingClientRect(); // with the text still in it
        ncRender();
        return { key: nc.key, d, box };
      },
      gone: (c) => ncDrafts.get(c.key) !== c.d,
      onSubmit: ncSubmit,
      onError: ({ d }, key, err) => ncFailed(key, d, err.message),
    });
    bindCiteSuggest(ncInput, { form: $("#nc-composer"), active: () => view === "new" && !!ncInput.wanted });
    for (const [id, svg] of [["machine", SESSION_PC_SVG], ["project", PROJ_FOLDER_SVG], ["branch", PROJ_BRANCH_SVG], ["perm", NC_WARN_SVG]])
      $("#nc-" + id)._pick?.insertAdjacentHTML("afterbegin", svg);
    enhanceDirInput($("#nc-cwd"), {
      getMachine: () => ncDraft()?.machine || "", local: true,
      shortcuts: () => { const d = ncDraft(); return d ? ncProjectDirs(d) : []; },
      none: () => tx("nc.cwdNew", "不用现有目录，新建一个独立目录"),
    });
  }
  // The composer shows the open draft, and none off this page (02 route calls this on every route).
  function ncSyncScope() {
    if (!ncComposer) return;
    if (view !== "new" && ncRunsOpen()) $("#nc-runs").hidePopover();
    for (const d of ncDrafts.values()) if (view !== "new" || d !== ncDraft()) ncCancelWarm(d);
    ncComposer.syncScope();
    ncIn().syncMode?.();
  }
  function ncOpen() {
    ncBind();
    if (!ncDraft()) return ncStart(null); // reloaded, or back where one was sent from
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
  // No agent could start when it was opened, one can now.
  function ncRevive(d) {
    if (!d.inited || d.kind || d.busy || !ncOn(d).some((id) => ncAgents(id).length)) return;
    d.inited = false;
    d.ready = ncPrepare(d);
  }
  const ncWhere = (machine) => projMachines().find((x) => x.id === machine)?.name || tx("projects.dirLocal", "Hub");
  function ncRender() {
    const d = ncDraft(), main = $("#nc-main");
    if (!main) return;
    main.classList.toggle("is-empty", !d);
    main.classList.toggle("is-busy", !!d?.busy);
    // A sent draft's box takes nothing more (typing, files, Enter): it would stay behind under this key.
    $("#nc-composer").inert = !!d?.busy;
    if (!d) return;
    if (!projUI.list && !projUI.pBusy) loadProjects(); // its projRepaint brings the choices (ncProjectsSync)
    $("#nc-cwd").readOnly = d.busy;
    $("#nc-cite").disabled = d.busy;
    syncPick($("#nc-cite"));
    ncComposer?.rehome(d.from);
    ncRenderCtx();
    ncRenderSettings(d);
  }
  // A catalog arriving changes the controls, not the project, directory
  // or branch. Keep those reads and the agent's permission lookup in flight.
  function ncRenderSettings(d) {
    ncRevive(d); // a computer may have come online during the plugin lookup
    ncIn().placeholder = d.kind ? tx("nc.inputPh", "给 {agent} 发第一条消息", { agent: ncLabel(d.kind, d.machine) }) : tx("nc.inputPhAny", "发第一条消息");
    ncFillRun();
    ncFillPerm();
    ncWarm();
  }
  // Under the box: the computer, the project, the directory and its branch.
  function ncRenderCtx() {
    const d = ncDraft();
    if (!d) return;
    ncFillMachines(d);
    ncFillProjects(d);
    ncShowCwd(d);
    ncBranch();
  }
  // The computers that are on, and the draft's own if it went off; none to pick while there is just the one.
  function ncFillMachines(d) {
    const sel = $("#nc-machine"), on = ncMachines(), ids = on.map((m) => m.id);
    if (!ids.includes(d.machine)) ids.unshift(d.machine);
    sel.innerHTML = ids.map((id) => `<option value="${esc(id)}"${on.some((m) => m.id === id) ? "" : ` data-sub="${esc(tx("projects.dirOffline", "离线"))}"`}>${esc(ncWhere(id))}</option>`).join("");
    sel.value = d.machine;
    sel.hidden = ids.length < 2;
    sel.disabled = sel.hidden || d.busy;
    syncPick(sel);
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
    ncRevive(d);
    ncFillMachines(d);
    ncFillProjects(d);
    if (d.project !== project || d.cwd !== cwd) ncWarmChanged();
    if (d.cwd === cwd) return;
    ncShowCwd(d);
    ncBranch();
  }
  // The agent and its model as one button, and the panel it opens (#nc-runs): the agents down the left by name, the open one's
  // models beside them. Its effort is a pick of its own, there while the model takes one.
  const ncRunsOpen = () => !!$("#nc-runs")?.matches?.(":popover-open");
  // Claude Code through another Magpie goes by that Magpie's name.
  const ncVia = (machine, kind) => ncEngine(machine, kind)?.label.replace(/^Claude Code · /, "") || "";
  const ncShort = (machine, kind) => ncVia(machine, kind) || (kind === "claude" ? "Claude" : ncLabel(kind, machine));
  function ncFillRun() {
    const d = ncDraft(), btn = $("#nc-run"), eSel = $("#nc-effort");
    if (!d) return;
    const { effs, html } = d.inited && d.acts.effort ? launchEffortOptions(d.info, d.kind, d.model) : { effs: [], html: "" };
    if (!effs.includes(d.effort)) d.effort = "";
    eSel.innerHTML = html;
    eSel.value = d.effort;
    eSel.hidden = !effs.length;
    eSel.disabled = eSel.hidden || d.busy;
    if (eSel.hidden && pickOpen === eSel) closePick();
    syncPick(eSel);
    const model = d.inited && d.acts.model && launchModelChoices(d.info).find((m) => m.id === d.model), agent = ncLabel(d.kind, d.machine);
    const name = !d.inited ? tx("nc.loading", "读取中…") : !d.kind ? tx("nc.noAgent", "没有可用的 Agent") : model ? [model.short || model.name, ncVia(d.machine, d.kind)].filter(Boolean).join(" · ") : agent;
    setHTML(btn, `<span class="pv">${d.kind ? `<span class="pi" aria-hidden="true">${ncGlyph(d.kind, d.machine)}</span>` : ""}<span class="pt">${esc(name)}</span></span>`
      + '<svg class="pc" viewBox="0 0 24 24" aria-hidden="true"><path d="M7 10l5 5 5-5"/></svg>');
    btn.title = [tx("nc.runTitle", "Agent 和模型"), d.kind && agent, name !== agent && name].filter(Boolean).join(" · ");
    btn.setAttribute("aria-label", btn.title);
    btn.disabled = d.busy;
    if (ncRunsOpen()) ncDrawRuns();
  }
  function ncDrawRuns() {
    const d = ncDraft(), pop = $("#nc-runs");
    if (!d) return;
    const agents = ncAgents(d.machine), models = () => launchModelChoices(d.info).map((m) => {
      const on = m.id === d.model;
      return `<button type="button" class="po${on ? " on" : ""}" data-run-model="${esc(m.id)}" aria-pressed="${on}" title="${esc([m.name, m.sub].filter(Boolean).join(" · "))}"${on ? " autofocus" : ""}><span class="pl"><span>${esc(m.name)}</span></span>`
        + '<svg class="ck" viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12 4.5 4.5L19 7"/></svg></button>';
    }).join("");
    const html = (agents.length > 1 ? `<div class="nc-rail" role="group" aria-label="Agent">${agents.map((k) =>
      `<button type="button" data-run-agent="${esc(k)}" aria-pressed="${k === d.kind}" aria-label="${esc(ncLabel(k, d.machine))}" title="${esc(ncLabel(k, d.machine))}">${ncGlyph(k, d.machine)}<span>${esc(ncShort(d.machine, k))}</span></button>`).join("")}</div>` : "")
      + `<div class="nc-run">${d.kind ? `<h3>${esc(ncLabel(d.kind, d.machine))}</h3>` : ""}<div class="nc-models">${!agents.length ? `<p>${esc(tx("launch.noInstalled", "这台电脑暂未检测到已安装的独立 Agent。"))}</p>`
        : !d.inited ? `<p>${esc(tx("nc.loading", "读取中…"))}</p>` : !d.acts.model ? `<p>${esc(tx("nc.ownModel", "用哪个模型由它自己的设置决定"))}</p>` : models()}</div></div>`;
    // Drawn again, the button in hand and both lists stay where they are; another agent's models show the one picked.
    const id = (b) => JSON.stringify(b.dataset), at = pop.contains(document.activeElement) && id(document.activeElement), of = d.inited ? d.kind : "";
    const rail = pop.querySelector(".nc-rail")?.scrollTop, list = pop.querySelector(".nc-models")?.scrollTop, same = pop._of === of;
    if (!setHTML(pop, html)) return;
    pop._of = of;
    if (at) [...pop.querySelectorAll("button")].find((b) => id(b) === at)?.focus({ preventScroll: true });
    if (rail) pop.querySelector(".nc-rail").scrollTop = rail;
    if (!same) ncCenter(pop.querySelector(".po.on"));
    else if (list) pop.querySelector(".nc-models").scrollTop = list;
  }
  function ncCenter(el) {
    const box = el?.parentElement;
    if (box) box.scrollTop = el.offsetTop - box.offsetTop - (box.clientHeight - el.offsetHeight) / 2;
  }
  // By the button, on the side with room; a sheet on a phone (10-projects.css).
  function ncPlaceRuns() {
    const pop = $("#nc-runs"), r = $("#nc-run").getBoundingClientRect(), below = innerHeight - r.bottom - 16, up = below < 320 && r.top - 16 > below;
    pop.style.cssText = narrow() ? "" : `left: ${Math.max(8, Math.min(r.left - 8, innerWidth - 404))}px; max-height: ${Math.min(440, up ? r.top - 16 : below)}px; `
      + (up ? `bottom: ${innerHeight - r.top + 8}px` : `top: ${r.bottom + 8}px`);
  }
  $("#nc-runs")?.addEventListener("beforetoggle", (e) => {
    const open = e.newState === "open", d = ncDraft();
    $("#nc-run").setAttribute("aria-expanded", String(open));
    if (!open || !d) return;
    ncDrawRuns();
    ncPlaceRuns();
    loadAgentPlugins(d.machine).then(() => { if (ncShown(d) && ncRunsOpen()) ncDrawRuns(); });
  });
  // On a phone what is around it closes it and does nothing else (10-projects.css); before iOS 18.3 that is not the browser's to do.
  $("#v-new")?.addEventListener("click", (e) => { if (e.target === e.currentTarget && ncRunsOpen()) $("#nc-runs").hidePopover(); });
  $("#nc-runs")?.addEventListener("toggle", (e) => { if (e.newState === "closed") ncWarmChanged(); else for (const on of $("#nc-runs").querySelectorAll('.po.on, .nc-rail [aria-pressed="true"]')) ncCenter(on); });
  addEventListener("resize", () => { if (ncRunsOpen()) ncPlaceRuns(); });
  $("#nc-runs")?.addEventListener("click", (e) => {
    const b = e.target.closest("button"), d = ncDraft();
    if (!b || !d || d.busy) return;
    const { runAgent, runModel } = b.dataset;
    // Another agent keeps the panel open, on its models; a model is the last thing picked.
    if (runAgent !== undefined) return ncUse(d, d.machine, runAgent);
    d.model = runModel;
    $("#nc-runs").hidePopover();
    if (shouldAutoFocusInput()) ncIn().focus({ preventScroll: true });
    ncFillRun();
  });
  $("#nc-runs")?.addEventListener("keydown", (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key], list = step && e.target.closest?.(".nc-rail, .nc-models");
    if (!list) return;
    e.preventDefault();
    const all = [...list.querySelectorAll("button")];
    all[(all.indexOf(e.target) + step + all.length) % all.length].focus();
  });
  // The mode a new draft has picked: Codex's reviewer answers for the person, where it can be told to.
  const ncPermStart = (d) => (d.kind === "codex" && d.perms.includes("auto-review") ? "auto-review" : "");
  // Modes the agent starts in there, as its actions list them (none on a computer whose Calico would ignore them).
  function ncFillPerm() {
    const d = ncDraft(), sel = $("#nc-perm");
    if (!d) return;
    const ids = d.inited ? d.perms : [];
    if (!ids.includes(d.perm)) d.perm = "";
    const kind = ncMain(d.machine, d.kind), modes = launchPermOptions(ids, kind);
    const own = d.own ? tx("nc.permDefaultAs", "默认（{mode}）", { mode: launchPermLabel(d.own, kind) }) : tx("nc.permDefault", "默认权限");
    sel.innerHTML = kind === "codex" ? modes + launchPermOption("custom", kind, "")
      : `<option value="" data-sub="${esc(tx("calico.agentOwnSettingShort", "agent 自己的设置"))}">${esc(own)}</option>` + modes;
    sel.value = d.perm;
    sel.hidden = !ids.length;
    sel.disabled = sel.hidden || d.busy;
    syncPick(sel);
    sel._pick?.classList.toggle("changed", d.perm !== ncPermStart(d));
    sel._pick?.classList.toggle("is-risky", riskyPermission(d.perm || d.own));
  }
  // The mode it starts in there when none is picked, as its own settings say; the Hub reads this computer's alone.
  async function ncOwnPerm(d) {
    const q = `kind=${encodeURIComponent(ncMain(d.machine, d.kind))}&cwd=${encodeURIComponent(d.cwd)}`;
    if (d.machine || !d.kind) return;
    const seq = d.ownSeq = (d.ownSeq || 0) + 1;
    const own = (await api("/api/super/launch-perm?" + q, { local: true }).catch(() => null))?.mode || "";
    if (d.ownSeq !== seq || own === (d.own || "")) return;
    d.own = own;
    if (ncShown(d)) ncFillPerm();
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
    const dirs = ncProject(d)?.directories || [];
    el.placeholder = dirs.length && !dirs.some((x) => (x.machine || "") === d.machine) ? tx("nc.cwdNone", "这台电脑上没有它的目录，发送时新建一个") : tx("nc.cwdPh", "不填则新建独立目录");
    el.title = shown || tx("nc.cwdTitle", "在哪个目录启动");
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
  const ncFirstMessage = (text, at) => ({ kind: "user", text, started_at: at, turn_id: "opening" });
  function ncSubmit(c, draft, files, show = true) {
    const { d } = c;
    Object.assign(c, { draft, files }); // keep the original chips and links until uploads and reference lookups finish
    const id = d.opening = (d.local ||= "new:" + newOpId());
    const text = formatWithFiles(files.filter((f) => f.path), draft);
    const msg = ncFirstMessage(text, Date.now());
    ncTurns.set(id, { msg, local: true });
    launchStubs.set(id, { pane_id: id, unbound: true, is_agent: true, kind: d.kind, machine: d.machine, cwd: d.cwd,
      launch: d, status: "working", actions: { read: true } });
    launchingPanes.add(id);
    if (show) route();
    if (c.box) ncGlide(c.box, files.length > 0);
  }
  // The blank chat turns into the conversation in one move: the box I sent from (from) goes down to the composer's
  // place, the message leaves it for its bubble, and the fish in its button flies on. translate, not transform: the
  // phone's keyboard moves the composer by that (20's kbFlip) as it closes.
  function ncGlide(from, hasFiles) {
    const form = $("#composer"), th = $("#thread");
    playFeed(form, "send");
    if (!gmLive()) return;
    gmIn($("#v-new"), "is-leaving", 0, 160);
    gmIn($("#detail"), "is-arriving", 0, 480);
    th.classList.toggle("with-files", hasFiles);
    // Called before the next paint, and after a long message folded (12c's promptSizes).
    new ResizeObserver((_, once) => {
      once.disconnect();
      if (!$("#detail").classList.contains("is-arriving")) return; // I left before it was drawn
      // Only text flies. With images or files, there or still going up, it all fades in: one not loaded yet has no size to aim by.
      const bubble = () => $("#thread .turn > .msg.user:not(.is-media-only)");
      const box = form.querySelector(".cbox"), to = box.getBoundingClientRect(), m = bubble()?.getBoundingClientRect();
      const grow = from.height - to.height, side = (to.width - from.width) / 2, moves = [];
      const move = (el, start) => {
        const a = el.animate([start, {}], { duration: 480, easing: "cubic-bezier(.32, .72, 0, 1)" });
        moves.push(a);
        return a;
      };
      const run = move(form, { translate: `${from.left - to.left - side}px ${from.bottom - to.bottom}px` });
      move(box, { margin: `${-grow}px ${side}px 0` });
      move(box.querySelector(".cbar"), { marginTop: grow + "px" });
      const start = !hasFiles && m && { translate: `${from.left - m.left}px ${from.top - m.top}px`, backgroundColor: getComputedStyle(box).backgroundColor };
      let msg = null;
      const fly = () => {
        const el = start && bubble();
        if (!el || el === msg) return;
        const a = move(msg = el, start);
        if (run.startTime !== null) a.startTime = run.startTime;
      };
      fly();
      // The thread is drawn again on the way: the transcript's own line goes on where the bubble was, flying or fading
      // in, and another session opened meanwhile stands still.
      const redraws = new MutationObserver(() => {
        if ($("#detail").classList.contains("is-arriving")) {
          if (run.startTime !== null) for (const a of th.getAnimations({ subtree: true })) if (a.animationName === "nc-in") a.startTime = run.startTime;
          return fly();
        }
        redraws.disconnect();
        for (const a of moves) a.cancel();
      });
      redraws.observe(th, { childList: true, subtree: true });
      run.onfinish = () => redraws.disconnect();
    }).observe(form);
  }
  function ncFailed(key, d, message) {
    d.busy = false;
    if (view !== "pane" || current !== d.opening) {
      ncRelease(d);
      toast(message, "attn", { action: { label: tx("nc.editRetry", "编辑并重试"), run: () => {
        if (ncDrafts.get(key) !== d || d.busy) return;
        nc.key = key;
        if (location.hash === "#/new") { route(); ncOpen(); }
        else location.hash = "#/new";
      } } });
      return true;
    }
    if ($("#composer")?.dataset.feed) playFeed($("#composer"), "stop"); // no run to wait for
    launchStubs.get(d.opening).status = "failed";
    Object.assign(ncTurns.get(d.opening), { error: message, unknown: false });
    renderHead();
    ncNotice(ncTurns.get(d.opening));
    return true;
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
    if ((o.sid && v?.sid && sidOf(o) !== sidOf(v)) || (o.binding && v?.binding && o.binding !== v.binding)) {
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
    const message = o?.error || (o?.unknown && tx("detail.sendUnknown", "没法确定这条消息是否已经送到；请先在会话里核对，再决定是否重发"))
      || (!alert && o?.late && tx("detail.echoUnconfirmed", "未确认送达"));
    const button = (action, label) => '<button type="button" class="btn ghost small" data-launch="' + action + '">' + esc(label) + '</button>';
    const edit = o?.local && o.error ? button("edit", tx("nc.editRetry", "编辑并重试")) : "";
    const check = o?.unknown ? button("check", tx("nc.check", "重新核对")) + button("draft", tx("detail.putBackDraft", "放回草稿")) : "";
    box.hidden = !(message || alert);
    setHTML(box, [alert, message && esc(message) + edit + check].filter(Boolean).join("<br>"));
  }
  $("#launch-notice")?.addEventListener("click", (e) => {
    const b = e.target.closest("button[data-launch]");
    if (!b) return;
    const o = ncTurns.get(current), p = ncPending.get(o?.op);
    if (p && p.o === o && o.unknown) {
      if (b.dataset.launch === "check") return ncCheck(p);
      if (b.dataset.launch === "draft") return ncPutBack(p);
    }
    const d = ncDraft();
    if (d?.opening === current && !d.busy) {
      ncRelease(d);
      route();
    }
  });

  // A launch has its own operation ID, unrelated to the optional warm token.
  // A reload of this history entry can look it up. Only a submitted message
  // waiting for its receipt lives in tab storage, never a credential or blob.
  const ncPending = new Map();
  const NC_STORED = "calico.launch.", NC_WAIT = 10 * 60 * 1000;
  const ncOwner = () => window.__calicoCache?.tokenFingerprint(authBackup.get());
  const ncExpired = (op) => Date.now() - Number(op.slice(0, 13)) > NC_WAIT;
  function ncClearStored() {
    try {
      for (const key of Object.keys(sessionStorage)) if (key.startsWith(NC_STORED)) sessionStorage.removeItem(key);
    } catch {}
  }
  function ncSave(p) {
    const { op, d, draft, paths, pane, o } = p;
    try {
      p.owner ||= ncOwner();
      if (!p.owner) return;
      sessionStorage.setItem(NC_STORED + op, JSON.stringify({ owner: p.owner, settings: ncSettings(d), draft, paths, sent: p.sent, pane, sid: o.sid, binding: o.binding, unknown: o.unknown }));
      if (view === "pane" && current === (pane || d.opening)) history.replaceState({ ...history.state, ncLaunch: op }, "");
    } catch {} // storage unavailable: the in-memory check still works
  }
  function ncClearOffer(o) {
    if (o.op) dismissToastsWhere((el) => el.dataset?.toastKey === "nc:" + o.op);
    delete o.op;
    o.unknown = o.late = false;
  }
  function ncFinish(p) {
    ncPending.delete(p.op);
    clearTimeout(p.timer);
    p.abort?.abort();
    if (p.pane) launchingPanes.delete(p.pane);
    ncClearOffer(p.o);
    try { sessionStorage.removeItem(NC_STORED + p.op); } catch {}
  }
  // Boot checks every launch left in this tab, including those started
  // while another page showed. Only the same history entry follows one.
  function ncRestoreLaunch() {
    if (SPLIT_PAGE || SIDE_PAGE) return;
    let keys;
    try { keys = Object.keys(sessionStorage); } catch { return; }
    for (const key of keys) {
      if (!key.startsWith(NC_STORED)) continue;
      const op = key.slice(NC_STORED.length);
      if (ncPending.has(op)) continue;
      let saved;
      try {
        saved = JSON.parse(sessionStorage.getItem(key));
        if (!saved?.settings?.kind || !saved.owner || saved.owner !== ncOwner() || !Array.isArray(saved.paths) || typeof saved.draft !== "string") continue;
      } catch { continue; }
      ncResume(op, saved);
    }
  }
  function ncResume(op, saved) {
    const { settings, draft, paths, pane, sid, binding } = saved;
    const d = ncNew({ ...settings, op, perm: settings.permission, busy: true, picked: true }), key = "new" + ++nc.seq;
    if (!pane && !sid) {
      const show = location.hash === "#/new" && history.state?.ncLaunch === op && !ncDraft()?.busy && !ncHolds(nc.key);
      ncBind();
      if (show) nc.key = key;
      ncDrafts.set(key, d);
      ncSubmit({ d }, draft, paths.map(sentFile), show);
      d.ready = ncPrepare(d, settings);
    }
    const o = pane || sid ? { sid, binding } : ncTurns.get(d.opening);
    const p = { op, key, d, draft, paths, sent: saved.sent, pane, o, scope: sidOf(o), gen: projUI.gen, misses: 0, owner: saved.owner };
    ncPending.set(op, p);
    if (pane && sid && !ncMoved({ pane_id: pane, sid, binding })) {
      if (!saved.unknown) launchingPanes.add(pane);
      const th = $("#thread");
      if (view === "pane" && current === pane && th?._msgs?.length) th._chatView?.checkLaunch?.();
      else if (view === "pane" && current === pane) {
        o.msg = ncFirstMessage(formatWithFiles(paths.map(sentFile), draft), Number(op.slice(0, 13)));
        ncTurns.set(pane, o);
        if (th) ncShowOpening(th);
      }
    }
    ncCheck(p);
  }
  function ncMoved(r) {
    const v = (state.agents || []).find((a) => a.pane_id === r.pane_id);
    return v && ((v.sid && r.sid && sidOf(v) !== sidOf(r)) || (v.binding && r.binding && v.binding !== r.binding));
  }
  // The first user line can precede or follow an uncertain receipt. A
  // subsequent message (even the same words) cannot confirm this send.
  function ncReadFirst(id, v, msgs, readMore) {
    if (!v?.sid || (id && !v.binding) || !msgs?.length) return;
    for (const p of ncPending.values()) {
      if (p.seen || !p.scope || sidOf(p.o) !== sidOf(v)) continue;
      // Only a receipt routed by SID has given up the original pane binding.
      if (p.pane && (p.pane !== id || p.o.binding !== v.binding)) continue;
      const first = msgs.find((m) => m.first && m.kind === "user");
      if (!first) return readMore?.();
      if (!first.text) return;
      const sent = p.sent || p.o.msg?.text || formatWithFiles(p.paths.map(sentFile), p.draft);
      if (first.text.trim() !== sent.trim() && (echoWords(first.text) !== echoWords(sent) || echoHasImage(first.text) !== echoHasImage(sent))) continue;
      p.seen = true;
      if (p.o.unknown) ncFinish(p); // a launch still in flight keeps its lock until its answer
    }
  }
  // The local conversation goes away; follow-up text and chips go with
  // the same sid even if the session is already in history.
  function ncTransfer(p, scope) {
    paneComposer.rekey("p:" + p.d.opening, scope);
    ncRelease(p.d);
    ncDrafts.delete(p.key);
    if (nc.key === p.key) nc.key = "";
  }
  // No delivery proof: only an explicit click restores text and chips.
  // putBack prepends to any follow-up already in this conversation.
  function ncPutBack(p) {
    if (ncPending.get(p.op) !== p || !p.o.unknown) return;
    ncFinish(p);
    const files = p.paths.map(sentFile);
    p.o.unknown = false;
    if (p.scope) {
      paneComposer.putBack(p.scope, p.draft, files);
      if (ncTurns.get(current) === p.o) ncNotice(p.o);
      const dest = sidRoute(p.o, !p.pane);
      if (dest) location.hash = dest;
    } else {
      p.d.busy = false;
      ncComposer.putBack(p.key, p.draft, files);
      ncRelease(p.d);
      nc.key = p.key;
      if (location.hash === "#/new") { route(); ncOpen(); }
      else location.hash = "#/new";
    }
  }
  function ncUnknown(p) {
    const { d, pane, o } = p;
    // The receipt may follow a history read or a first patch on a new pane.
    // Only the still-open reader can vouch for the messages on screen.
    if (!p.seen && !o.unknown && p.scope) {
      if (view === "pane") $("#thread")?._chatView?.checkLaunch?.();
      if (view === "ext") $("#x-thread")?._histOpen?.checkLaunch?.();
    }
    if (p.seen) return ncFinish(p);
    if (pane) launchingPanes.delete(pane);
    if (o.unknown) return;
    Object.assign(o, { op: p.op, unknown: true, late: true });
    ncSave(p);
    if (view === "pane" && current === (pane || d.opening) && ncTurns.get(current) === o) {
      ncNotice(o);
      renderHead();
    } else toast(tx("detail.sendUnknown", "没法确定这条消息是否已经送到；请先在会话里核对，再决定是否重发"), "attn",
      { key: "nc:" + p.op, action: { label: tx("detail.putBackDraft", "放回草稿"), run: () => ncPutBack(p) } });
  }
  // The final receipt can name a replacement pane even if the NDJSON
  // carrying that change never made it. Follow only this same conversation.
  function ncRebound(p, r) {
    const { pane, o, d } = p;
    const here = view === "pane" && current === pane && !ncMoved({ pane_id: pane, ...o });
    const stub = launchStubs.get(pane);
    if (stub?.launch === d) {
      launchStubs.delete(pane);
      launchStubs.set(r.pane_id, { ...stub, ...r });
    }
    launchSids.delete(pane);
    noteLaunch(r);
    ncSettled(p, r);
    if (here) { replaceHash("#/p/" + encodeURIComponent(r.pane_id)); route(); }
  }
  // A launch may have named a pane and subsequently failed before there
  // was a session. Its prompt must never be offered to the leftover shell.
  function ncRefused(p, reason) {
    ncFinish(p);
    const { key, d, pane, scope, draft, paths } = p, files = paths.map(sentFile);
    if (scope) {
      if (ncTurns.get(pane) === p.o) ncTurns.delete(pane);
      if (launchStubs.get(pane)?.launch === d) launchStubs.delete(pane);
      ncBind();
      ncDrafts.set(key, d);
      d.ready ||= ncPrepare(d, ncSettings(d));
      d.local ||= "new:" + newOpId();
      paneComposer.rekey(scope, "p:" + d.local);
      if (view === "pane" && current === pane && !ncMoved({ pane_id: pane, ...p.o })) {
        nc.key = key;
        replaceHash("#/new");
        ncSubmit({ d }, draft, files);
      }
    }
    ncComposer.putBack(key, draft, files);
    ncFailed(key, d, reason);
  }
  // A broken or suspended POST need not have failed. Ask only for its receipt,
  // including when it broke between the two lines of an early launch.
  async function ncCheck(p) {
    if (p.checking || ncPending.get(p.op) !== p) return;
    clearTimeout(p.timer);
    p.checking = true;
    const r = liveSessionView(await api("/api/super/project-sessions/launch", {
      local: true, headers: opHeaders(p.op), timeout: 6000,
    }).catch(() => null));
    // On reload the receipt can beat both lists. A cached pane may have
    // closed elsewhere; check the local state and history before following.
    const bySID = r?.sid && (!r.pane_id || ncMoved(r) || (p.scope && !p.pane));
    if (ncPending.get(p.op) === p && bySID && (!r.pane_id || !sidRoute(r))) {
      await Promise.all([resyncLocalState(), refreshLocalList("hist")]);
    }
    p.checking = false;
    if (ncPending.get(p.op) !== p) return;
    const wrongSid = r?.sid && p.o.sid && sidOf(p.o) !== sidOf(r);
    if (wrongSid) {
      ncUnknown(p);
    } else if (bySID) {
      // After closure, even a fresh state read can still list the old pane.
      // A receipt without a binding and a matching history row supersede it.
      const dest = sidRoute(r, !r.pane_id);
      if (!dest && r.delivery === "rejected") return ncRefused(p, r.error);
      if (!dest && ["written", "confirmed", "held"].includes(r.delivery)) {
        if (!p.scope) ncTransfer(p, sidOf(r));
        ncFinish(p);
        if (view === "pane" && current === p.d.local) route();
        if (ncTurns.get(current) === p.o) { p.o.unknown = p.o.late = false; ncNotice(p.o); }
        toast(tx("nc.sentNoRoute", "首条消息已提交，暂时找不到会话记录"), "attn");
        return;
      }
      if (dest && r.delivery !== "accepted") {
        if (!p.scope) ncTransfer(p, sidOf(r));
        if (view === "pane" && current === (p.pane || p.d.local)) { replaceHash(dest); route(); }
        if (r.delivery === "unknown") {
          if (!p.scope || p.pane) p.o.unknown = false;
          if (p.pane) launchingPanes.delete(p.pane);
          p.pane = "";
          p.scope = sidOf(r);
          Object.assign(p.o, { sid: r.sid, local: false });
          ncUnknown(p);
        } else {
          ncFinish(p);
          if (r.delivery === "rejected") {
            paneComposer.putBack(sidOf(r), p.draft, p.paths.map(sentFile));
            ncToast(p, r, r.error);
          }
        }
        return;
      }
    } else if (r?.pane_id && r.sid && r.binding) {
      if (!p.pane) {
        p.abort?.abort(); // GET learned the binding first
        ncBound(p, r);
      }
      if (r.delivery !== "accepted") {
        if (p.pane !== r.pane_id) ncRebound(p, r);
        else ncSettled(p, r);
        return;
      }
    } else if (r?.delivery === "rejected") {
      ncRefused(p, r.error);
      return;
    }
    // Bound polling for a missing receipt. A launch still known to be
    // running needs another lookup even if the tab slept past that limit.
    const expired = ncExpired(p.op);
    if (!wrongSid && r?.delivery === "accepted") {
      p.misses = 0;
      // The Hub is still launching. Withdraw any offer made while offline,
      // including a saved one whose pane boot deliberately left unlocked.
      const { pane, o, d } = p;
      if (o.op || (pane && !launchingPanes.has(pane))) {
        ncClearOffer(o);
        if (pane && (!r.pane_id || (r.pane_id === pane && r.binding === o.binding))
          && !ncMoved({ pane_id: pane, ...o })) launchingPanes.add(pane);
        ncSave(p);
        if (view === "pane" && current === (pane || d.opening) && ncTurns.get(current) === o) {
          ncNotice(o);
          renderHead();
        }
      }
    } else if (++p.misses >= 2 || (expired && r)) {
      // Even after the polling window, retry one transport failure before
      // unlocking. An explicit unknown receipt can still return the draft.
      ncUnknown(p);
      if (expired || !ncPending.has(p.op)) return;
    }
    p.timer = setTimeout(() => ncCheck(p), expired || p.o.unknown ? 10000 : 1500);
  }
  function ncCheckPending() {
    if (!document.hidden) for (const p of ncPending.values()) ncCheck(p);
  }
  for (const event of ["online", "pageshow", "visibilitychange"]) addEventListener(event, ncCheckPending);

  function ncToast(p, r, error = "") {
    const open = () => {
      if (p.gen !== projUI.gen) return;
      const dest = r.sid && sidRoute(r, !r.pane_id);
      if (dest) location.hash = dest;
      else if (r.pane_id && !ncMoved(r)) location.hash = "#/p/" + encodeURIComponent(r.pane_id);
    };
    toast(error || tx("projects.launchDone", "已创建 {agent} 会话", { agent: ncLabel(p.d.kind, p.d.machine) }), error ? "attn" : "",
      { key: "nc:" + (r.sid || r.pane_id), action: { label: tx("projects.launchOpen", "打开会话"), run: open } });
  }
  function ncBound(p, r, scope) {
    const { d, o } = p;
    const here = view === "pane" && current === d.opening && location.hash === "#/new";
    const id = p.pane = r.pane_id;
    p.scope = scope || noteLaunch(r);
    ncTransfer(p, p.scope);
    Object.assign(o, { local: false, sid: r.sid, binding: r.binding, late: false, unknown: false });
    ncTurns.set(id, o);
    if (!scope) launchStubs.set(id, { ...r, is_agent: true, kind: d.kind, machine: d.machine, cwd: r.cwd || d.cwd,
      status: r.error ? "error" : "working", actions: { read: true, terminal: !r.backend } });
    launchStubs.get(id).launch = d;
    if (r.starting || r.delivery === "accepted") {
      launchingPanes.add(id);
      ncSave(p);
    }
    if (d.cwd) recordRecentDir(d.machine, tildeForMachine(d.cwd, d.machine));
    loadSessions();
    if (here) {
      replaceHash("#/p/" + encodeURIComponent(id));
      route();
    } else if (r.delivery !== "rejected") ncToast(p, r);
  }
  function ncSettled(p, last) {
    if (ncPending.get(p.op) !== p) return;
    if (!last) { launchingPanes.add(p.pane); ncCheck(p); return true; }
    if (last.delivery === "rejected" && !last.sid && last.error) { ncRefused(p, last.error); return true; }
    const { o, scope, pane } = p, id = last.pane_id || pane;
    if (id !== pane && ncTurns.get(pane) === o) {
      ncTurns.delete(pane);
      ncTurns.set(id, o);
    }
    if (id !== pane) o.binding = last.binding;
    if (last.delivery === "unknown") {
      clearTimeout(p.timer);
      launchingPanes.delete(pane);
      p.pane = id;
      ncUnknown(p);
      return;
    }
    ncFinish(p);
    const refused = last.delivery === "rejected" || (!last.delivery && (last.sent === false || ((last.error || last.warning) && !last.sent)));
    const here = () => view === "pane" && current === id && curMode() === "chat";
    if (refused) {
      paneComposer.putBack(scope, p.draft, p.paths.map(sentFile));
      o.error = last.warning || last.error || tx("detail.echoUnconfirmed", "未确认送达");
      if (!here() || ncTurns.get(id) !== o) ncToast(p, { pane_id: id, sid: o.sid, binding: last.binding || o.binding }, o.error);
    }
    if (ncTurns.get(id) !== o) return refused;
    o.unknown = o.late = false;
    if (here()) { ncNotice(o); renderHead(); }
    ncAwaitLine(id, o);
    return refused;
  }
  // A first message that went in, and no transcript shows a while later, says so.
  function ncAwaitLine(id, o) {
    o.timer = setTimeout(() => {
      if (ncTurns.get(id) !== o) return;
      o.late = true;
      if (view === "pane" && current === id && curMode() === "chat") { ncNotice(o); renderHead(); }
      // Like the thread cache, keep recent chats even when their tab is away.
      // Never evict a launch in flight or the one being read.
      for (const [k, turn] of ncTurns) {
        if (ncTurns.size <= 20) break;
        if (turn.late && k !== current) ncTurns.delete(k);
      }
    }, PANE_ECHO_TTL_MS);
  }

  async function ncSend(text, { key, d, draft, files }, shown) {
    const live = () => ncDrafts.get(key) === d;
    if (!live()) throw new Error(tx("nc.gone", "这个新对话已经不在了"));
    const o = ncTurns.get(d.opening);
    if (o.msg.text !== shown) {
      o.msg = { ...o.msg, text: shown }; // uploads have landed
      if (view === "pane" && current === d.opening) drawThread([]);
    }
    await d.ready;
    if (!live()) throw new Error(tx("nc.gone", "这个新对话已经不在了"));
    if (!d.kind) throw new Error(tx("launch.noInstalled", "这台电脑暂未检测到已安装的独立 Agent。"));
    const stub = launchStubs.get(d.opening); // sent before its agent was known
    if (stub) Object.assign(stub, { kind: d.kind, machine: d.machine });
    if (view === "pane" && current === d.opening) renderHead();
    const body = ncSettings(d);
    if (d.warm?.key === JSON.stringify(body)) body.warm = d.warm.token;
    d.warm = null;
    body.prompt = text;
    const op = d.op = newOpId(), abort = new AbortController();
    const p = { op, key, d, draft, paths: files.map((f) => f.path), o, gen: projUI.gen, misses: 0, abort };
    if (text !== shown) p.sent = text; // session references expanded before sending
    const valid = () => ncPending.get(op) === p && !abort.signal.aborted && projUI.gen === p.gen;
    ncPending.set(op, p);
    ncSave(p);
    p.timer = setTimeout(() => ncCheck(p), 8000);
    let r;
    try {
      r = d.acts.early ? await launchEarly(body, NC_API, { op, signal: abort.signal, local: true, echo: !!d.acts.echo, draft: shown,
        current: valid, onFirst: (r, scope) => ncBound(p, r, scope), onLast: (last) => ncSettled(p, last) })
        : await api(NC_API, { body, local: true, headers: opHeaders(op), signal: abort.signal });
      if (!r && valid()) throw Object.assign(new Error(tx("nc.gone", "这个新对话已经不在了")), { delivery: "rejected" });
    } catch (err) {
      if (!valid()) return;
      if (err?.data?.pane_id) r = { ...err.data, sent: false, warning: err.message };
      // A transport timeout can look like a refusal to delivered(). Only
      // an explicit refusal, including an older Hub's 4xx, is safe here.
      else if (err.data?.delivery === "rejected" || (!err.data?.delivery && !err.transient && (err.delivery === "rejected" || (err.status >= 400 && err.status < 500)))) {
        ncFinish(p);
        throw err;
      } else {
        ncCheck(p);
        return;
      }
    }
    if (!valid() || !live()) return; // opened by the first line, recovered, or signed out
    if (!r?.pane_id) { ncCheck(p); return; }
    ncBound(p, r);
    ncSettled(p, r);
    if (r.warning) toast(r.warning, "attn");
  }

  // A draft being sent keeps what it was sent with.
  const ncEditable = () => { const d = ncDraft(); return d && d.inited && !d.busy ? d : null; };
  $("#nc-effort")?.addEventListener("change", (e) => { const d = ncEditable(); if (d) d.effort = e.target.value; ncFillRun(); ncWarmChanged(); });
  $("#nc-perm")?.addEventListener("change", (e) => { const d = ncEditable(); if (d) d.perm = e.target.value; ncFillPerm(); ncWarmChanged(); });
  $("#nc-project")?.addEventListener("change", (e) => {
    const d = ncDraft(), v = e.target.value;
    if (!d || d.busy) return;
    // One unsent draft per project, or the other would be out of reach: an empty one goes to it, this one stays where it is.
    if ([...ncDrafts].some(([k, x]) => k !== nc.key && !x.busy && x.project === v && ncHolds(k))) {
      if (!ncHolds(nc.key)) return ncStart(v);
      toast((ncProject({ project: v })?.name || tx("projects.inbox", "未归类")) + " · " + tx("nc.hasDraft", "有未发送的草稿"), "attn");
      return ncFillProjects(d);
    }
    d.project = v;
    ncRenderCtx();
    ncWarmChanged();
  });
  $("#nc-machine")?.addEventListener("change", (e) => { const d = ncDraft(); if (d) ncMove(d, e.target.value); });
  $("#nc-cwd")?.addEventListener("input", (e) => { const d = ncDraft(); if (d && !d.busy) Object.assign(d, { cwd: String(e.target.value || "").trim(), picked: true }); });
  $("#nc-cwd")?.addEventListener("change", (e) => ncSetCwd(e.target.value));
  $("#nc-cwd")?.addEventListener("blur", (e) => { e.target.scrollLeft = e.target.scrollWidth; });
  $("#nc-branch")?.addEventListener("change", (e) => ncSetCwd(e.target.value));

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
