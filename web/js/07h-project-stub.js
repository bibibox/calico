  // Only real project pages need the three tabs. Start alongside the list
  // request. On completion paint the current route, never the initiating one.
  let projectHome, projectHomeLoading, projectHomeError;
  function projectHomeReady() { return !!projectHome; }
  async function loadProjectHome() {
    if (projectHome || projectHomeLoading) return;
    projectHomeLoading = true;
    projectHomeError = null;
    try {
      projectHome = await loadLazyScriptBundle("app-projects.js", () => window.__calicoRegisterProjects(buildAppProjectsHost()));
    } catch (err) {
      projectHomeError = err;
    }
    projectHomeLoading = false;
    if (view === "projects" && projUI.list?.some((p) => p.id === projUI.at)) renderProjects();
  }
  function paDetail(p, all) {
    if (projectHome) return projectHome.paDetail(p, all);
    const body = projectHomeError
      ? `<div class="proj-empty" role="alert"><p>${esc(lazyFailText(projectHomeError, tx("common.panelLoadFailed", "面板组件加载失败，请重试")))}</p><button type="button" class="btn" data-proj-home-retry>${esc(tx("projects.retry", "重试"))}</button></div>`
      : `<p class="proj-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`;
    return { tabs: "", body };
  }
  $("#projects-body")?.addEventListener("click", (e) => {
    if (!e.target.closest?.("[data-proj-home-retry]")) return;
    loadProjectHome();
    renderProjects();
  });
  function paMark() { projectHome?.paMark(); }
  function paReset(all) { projectHome?.paReset(all); }
  function paTabReset() { projectHome?.paTabReset(); }
  function paPaint() { projectHome?.paPaint(); }
  function paTab(tab) { projectHome.paTab(tab); }
  function projOutputsMoved() { projectHome?.projOutputsMoved(); }
  function povHand(run) { projectHome.povHand(run); }
