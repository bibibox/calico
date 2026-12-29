  // Personal conversations: the header describes the turn, the strip below the editor its environment.
  function sessionStatus(el, status, text, error = "") {
    el.className = "status " + status;
    el.hidden = !status || ["idle", "done", "shell", "unknown"].includes(status);
    el.title = error ? `${text}：${error}` : text || "";
    const busy = status === "working" || status === "starting";
    const confirm = status === "blocked" && text === STATUS_LABEL.blocked;
    const label = confirm
      ? `<span class="session-long">${esc(tx("detail.sessionBlocked", "等待确认"))}</span><span class="session-short">${esc(tx("detail.sessionBlockedShort", "待确认"))}</span>`
      : esc(text || "");
    const jump = confirm && el.id === "d-status";
    setHTML(el, jump ? `<button type="button" class="session-confirm">${label}</button>`
      : busy ? `<span class="session-spin" role="img" aria-label="${esc(text)}"></span>`
      : `<span class="dot ${esc(status)}" aria-hidden="true"></span>${label}`);
  }

  $("#d-status")?.addEventListener("click", (e) => {
    if (!e.target.closest(".session-confirm")) return;
    const card = $("#q-card:not([hidden]), #live:not([hidden]) .ask");
    if (!card) { $("#viewer").focus(); return; }
    card.scrollIntoView({ block: "nearest" });
    card.querySelector("button:enabled, textarea:enabled, input:enabled")?.focus();
  });

  function clearSessionHead(prefix) {
    const env = $("#" + prefix + "-env");
    env._location = null;
    env._key = "";
    for (const name of ["info", "location"]) {
      const pop = $("#" + prefix + "-" + name);
      if (isPopoverShown(pop)) pop.hidePopover();
    }
  }

  function syncSessionHead(prefix, row, kind, status, editable) {
    const env = $("#" + prefix + "-env");
    const key = row && JSON.stringify([row.hub, row.sid, row.pane_id || row.id, row.session]);
    if (env._key !== key) {
      if (env._key) clearSessionHead(prefix);
      env._key = key;
    }
    if (prefix === "d" && status !== "working" && isPopoverShown(planPanel)) planPanel.hidePopover();
    setHTML($("#" + prefix + "-engine"), kind ? engineGlyph(kind) : "");
    $("#" + prefix + "-agent").textContent = kind ? engineDisplayName(kind) : "";
    $("#" + prefix + "-full-title").textContent = $("#" + prefix + "-name").textContent;
    if (prefix === "x") sessionStatus($("#x-state"), status, STATUS_LABEL[status]);
    env.hidden = !row || !editable;
    if (env.hidden) return;
    const machine = machineName(row.machine);
    const loc = env._location;
    const moved = !loc || loc.row.cwd !== row.cwd || loc.row.machine !== row.machine;
    if (moved || loc.machine !== machine || (loc.working && status !== "working")) {
      env._location = { row: asSent(row), machine, working: status === "working", branch: moved ? "" : loc.branch };
      drawSessionLocation(env);
      readSessionBranch(env);
    } else loc.working = status === "working";
  }

  // Refresh on opening a conversation, when its work ends, and on inspecting the path.
  // A late reply from a different session or computer never replaces the current one.
  async function readSessionBranch(env) {
    const loc = env._location, row = loc.row, peer = rowHub(row);
    if (!row.cwd || peer === false || loc.pending) return;
    loc.pending = true;
    const q = new URLSearchParams({ path: row.cwd, machine: bareId(row.machine, row.hub), containing: "1" });
    const info = await api("/api/project-dir?" + q, { peer, local: true, timeout: 5000 }).catch(() => null);
    loc.pending = false;
    if (env._location !== loc) return;
    const tree = info?.worktrees?.find((t) => t.path === info.path);
    loc.branch = tree ? projBranch(tree) : "";
    drawSessionLocation(env);
  }
  function drawSessionLocation(env) {
    const { machine, row: { cwd }, branch } = env._location;
    const computer = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="13" rx="2"/><path d="M12 17v3M8 20h8"/></svg>';
    const item = (icon, text) => text ? `<span>${icon}<span>${esc(text)}</span></span>` : "";
    setHTML(env, item(computer, machine) + item(PROJ_FOLDER_SVG, cwd && (cwd === "/" ? cwd : base(cwd))) + item(PROJ_BRANCH_SVG, branch));
    const pop = $("#" + env.id[0] + "-location");
    const field = (label, value) => value ? `<div><span>${esc(label)}</span><span class="mono">${esc(value)}</span></div>` : "";
    setHTML(pop, field(tx("set.machine", "电脑"), machine) + field(tx("set.cwd", "目录"), cwd)
      + field(tx("detail.sessionBranch", "分支"), branch)
      + (cwd ? `<button type="button" class="btn ghost small">${esc(tx("detail.copyFullPath", "复制完整路径"))}</button>` : ""));
  }

  for (const prefix of ["d", "x"]) {
    const env = $("#" + prefix + "-env"), location = $("#" + prefix + "-location");
    location?.addEventListener("click", async (e) => {
      if (!e.target.closest("button")) return;
      const cwd = env._location.row.cwd;
      location.hidePopover();
      try { await copy(cwd); toast(tx("common.copied", "已复制")); }
      catch (err) { toast(err.message, "error"); }
    });
    for (const pop of [$("#" + prefix + "-info"), location]) {
      pop?.addEventListener("toggle", (e) => {
        if (e.newState !== "open") return;
        if (pop === location) readSessionBranch(env);
        const trigger = $(`[popovertarget="${pop.id}"]`);
        anchorPopover(pop, trigger, { fixed: true, resetOppositeAxis: true, useVisualViewport: true,
          aboveMode: "bottom", maxHeight: { preferBelow: 340, min: 80, max: 560 } });
      });
    }
  }
  // Keep the same developer tabs and key controls accessible from More on phones.
  const compactHead = window.matchMedia?.("(max-width: 760px)");
  function placeSessionModes() {
    const tabs = $("#mode-seg"), menu = $("#more-menu");
    if (compactHead.matches) menu?.prepend?.(tabs);
    else if (tabs?.parentElement === menu) menu.parentElement.before(tabs);
  }
  if (compactHead) {
    compactHead.addEventListener?.("change", placeSessionModes);
    placeSessionModes();
  }
  $("#more-keys")?.addEventListener("click", () => $("#kbd-toggle").click());
  $("#more-side")?.addEventListener("click", () => $("#d-side").click());
  $("#more-split")?.addEventListener("click", () => $("#detail .sp-open").click());
