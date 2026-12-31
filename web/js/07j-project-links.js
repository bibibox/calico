  // ───────────────────────────── project links (the "常用" block of a real project's overview and resources pages)
  // GET /api/super/projects/<id>/links once per page entry (another project, leaving or a reset asks again), and on
  // retry; never polled or tied to repaints. POST to the same path adds {title,url}, edits {id,title,url} or removes
  // {id,remove:true}; every answer is the project's whole list and replaces it. One write at a time.
  // pid: the project the list is for; seq drops stale reads; gen (bumped on a reset or another
  // project) drops write answers; edit: the block painted last is the resources page's editable one.
  // Dialog: dseq bumps on open / close so a late answer never touches a newer dialog; id "" adds; from its opener.
  const PLK_TITLE_MAX = 100, PLK_URL_MAX = 4096;
  const plk = { pid: "", seq: 0, gen: 0, links: null, err: "", edit: false, saving: false, dseq: 0, id: "", from: null };
  const plkDlg = $("#plk-modal");
  const plkSvg = (d) => `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="${d}"/></svg>`;
  const PLK_ART = {
    repo: "M5 3h14v18H5V3zm0 14h14M9 3v14M12 7h4",
    doc: "M5 3h9l5 5v13H5zM14 3v6h5M9 13h6M9 17h5",
    stats: "M4 4v16h16M8 16v-4m5 4V6m5 10V9",
    link: "M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2",
  };
  const plkPath = () => "/api/super/projects/" + encodeURIComponent(plk.pid) + "/links";
  // Only well-formed http(s) rows ever reach an href.
  const plkParse = (r) => (Array.isArray(r?.links) ? r.links : []).filter((x) => x && typeof x.id === "string" && x.id && typeof x.title === "string" && /^https?:\/\//i.test(x.url));
  const plkBtn = (attr, v) => [...($("#projects-body")?.querySelectorAll?.(`.plk [${attr}]`) || [])].find((b) => b.getAttribute(attr) === v);
  const PLK_KEYS = ["data-plk-menu", "data-plk-add", "data-plk-retry", "data-pa-tab", "data-po-open", "data-po-view", "data-po-pin"];
  const plkKey = (a) => { const n = PLK_KEYS.find((k) => a?.hasAttribute?.(k)); return n ? [n, a.getAttribute(n)] : null; };

  // Roughly what a link is, by host and path: a Git repo, a document, a board, or anything else.
  function plkKind(url) {
    let u;
    try { u = new URL(url); } catch { return "link"; }
    const h = u.hostname.toLowerCase(), s = h + u.pathname.toLowerCase();
    if (/(^|\.)(github|gitlab|gitee|bitbucket|codeberg)\.|^(git|code)\./.test(h) || s.endsWith(".git")) return "repo";
    if (/\bdoc[sx]?\b|wiki|notion|confluence|readme|\.md$/.test(s)) return "doc";
    if (/dashboard|grafana|kanban|\bboards?\b|jira|trello|metabase|analytics/.test(s)) return "stats";
    return "link";
  }

  // From the project page (07e/07h) for a real project p: the whole block; editing adds the add / edit / remove controls.
  function projLinksHTML(p, editing) {
    if (p.id !== plk.pid) {
      projLinksReset();
      plk.pid = p.id;
      plkLoad();
    }
    plk.edit = !!editing;
    // A full page repaint drops focus inside this block; hand it to the same control once the page is in.
    const a = document.activeElement, k = a?.closest?.(".plk") ? plkKey(a) : null;
    if (k) queueMicrotask(() => { if (!a.isConnected) plkBtn(...k)?.focus?.(); });
    return `<section class="plk${editing ? " is-edit" : ""}">${plkInner()}</section>`;
  }
  // 07h paReset(true) (sign-out via 07d resetProjects, leaving the page): drops the list, answers in flight and the dialog.
  function projLinksReset() {
    const menu = $("#proj-resource-menu");
    if (menu && isPopoverOpen(menu)) menu.hidePopover();
    plk.seq++;
    plk.gen++;
    plk.dseq++;
    Object.assign(plk, { pid: "", links: null, err: "", saving: false, id: "", from: null });
    if (plkDlg?.open) plkDlg.close();
    // A closed dialog still holds the last draft and error; none of it may carry over to another project.
    $("#plk-form")?.reset?.();
    plkSetError(null);
  }

  async function plkLoad() {
    const seq = ++plk.seq;
    let r = null, fail = null;
    try { r = await projApi(plkPath()); } catch (err) { fail = err; }
    if (seq !== plk.seq) return;
    if (fail) plk.err = fail.message || tx("common.loadFailed", "加载失败");
    else Object.assign(plk, { links: plkParse(r), err: "" });
    plkPaint();
  }
  // Returns { fail } once the answer is in, or { gone } when a reset or another project outdated it.
  async function plkWrite(body) {
    const gen = plk.gen;
    plk.saving = true;
    let r = null, fail = null;
    try { r = await projApi(plkPath(), body); } catch (err) { fail = err; }
    if (gen !== plk.gen) return { gone: true };
    plk.saving = false;
    if (!fail) {
      plk.seq++;
      Object.assign(plk, { links: plkParse(r), err: "" });
      plkPaint();
    }
    return { fail };
  }
  const plkErrText = (err) => err?.message || tx("projects.saveFailed", "保存失败，请重试");

  // Keep the menu outside the page that session refreshes repaint. Rebind to the same row, never its old position.
  function projResourceMore(kind, id, name) {
    const more = tx("projects.more", "更多操作");
    return `<button type="button" class="icon-btn proj-resource-more" data-${kind}-menu="${esc(id)}" popovertarget="proj-resource-menu" aria-haspopup="menu" title="${esc(more)}" aria-label="${esc(more + " · " + name)}">${PROJ_MORE_SVG}</button>`;
  }
  function projResourceDismiss(m, target) {
    const restore = m.contains(document.activeElement);
    m.hidePopover();
    if (restore) target?.focus({ preventScroll: true });
  }
  function projResourcePlace(m) {
    if (!isPopoverOpen(m)) return;
    if (!m._from.isConnected) {
      const { plkMenu, poMenu } = m._from.dataset;
      m._from = plkMenu !== undefined ? plkBtn("data-plk-menu", plkMenu) : poBtn("data-po-menu", poMenu);
      if (!m._from) return projResourceDismiss(m, plkMenu !== undefined ? plkBtn("data-plk-add", "") : poBtn("data-po-add", ""));
    }
    const r = m._from.getBoundingClientRect(), box = $("#projects-body").getBoundingClientRect();
    if (r.bottom <= box.top || r.top >= box.bottom) projResourceDismiss(m, m._from);
    else anchorPopover(m, m._from, { anchorRect: r, align: "end", gap: 4, transformOrigin: true, useVisualViewport: true });
  }
  function projResourceShow(b, items) {
    const m = b.popoverTargetElement;
    if (isPopoverOpen(m)) {
      if (m._from === b) return;
      m.hidePopover();
    }
    m._from = b;
    m.setAttribute("aria-label", b.getAttribute("aria-label"));
    m.innerHTML = items.map(([label], i) => `<button type="button" role="menuitem" value="${i}">${esc(label)}</button>`).join("");
    const close = (action) => {
      const from = m._from;
      m.hidePopover();
      from.focus({ preventScroll: true });
      action?.(from);
    };
    m.onclick = (e) => {
      const item = e.target.closest("button");
      if (item) close(items[item.value][1]);
    };
    m.onkeydown = (e) => {
      if (e.key === "Escape") {
        e.preventDefault();
        close();
        return;
      }
      if (e.key !== "ArrowUp" && e.key !== "ArrowDown") return;
      e.preventDefault();
      const i = +e.target.value + (e.key === "ArrowDown" ? 1 : -1);
      m.children[(i + items.length) % items.length].focus();
    };
    m.onbeforetoggle = (e) => {
      if (e.newState !== "open") return;
      const body = $("#projects-body"), place = () => projResourcePlace(m);
      const resize = new ResizeObserver(place), paint = new MutationObserver(place);
      resize.observe(body);
      paint.observe(body, { childList: true, subtree: true });
      body.addEventListener("scroll", place);
      const frame = requestAnimationFrame(() => {
        place();
        m.firstElementChild.focus({ preventScroll: true });
      });
      m.onbeforetoggle = () => {
        cancelAnimationFrame(frame);
        resize.disconnect();
        paint.disconnect();
        body.removeEventListener("scroll", place);
        m._from = m.onclick = m.onkeydown = m.onbeforetoggle = null;
      };
    };
  }

  function plkRowHTML(x) {
    const k = plkKind(x.url);
    const a = `<a class="plk-link" href="${esc(x.url)}" target="_blank" rel="noopener noreferrer" title="${esc(x.title + "\n" + x.url)}">`
      + `<span class="plk-ico is-${k}">${plkSvg(PLK_ART[k])}</span><span class="plk-t">${esc(x.title)}</span><span class="plk-go">${plkSvg("M6 18 18 6M7 6h11v11")}</span></a>`;
    return `<li>${a}${plk.edit ? projResourceMore("plk", x.id, x.title) : ""}</li>`;
  }
  function plkInner() {
    const more = tx("projects.linksManage", "管理常用资料");
    const act = plk.edit ? `<button type="button" class="btn small" data-plk-add>${esc(tx("projects.linkAdd", "添加链接"))}</button>`
      : `<button type="button" class="icon-btn plk-more" data-pa-tab="resources" title="${esc(more)}" aria-label="${esc(more)}">${plkSvg("M9 6l6 6-6 6")}</button>`;
    const head = `<div class="sh"><h2>${esc(tx("projects.links", "常用"))}</h2>${act}</div>`, ls = plk.links;
    // 07k's pinned outputs go under the links; with some there, no links needs no note.
    const pins = typeof projOutputsPinnedHTML === "function" ? projOutputsPinnedHTML(plk.edit) : "";
    if (!ls) {
      return head + (plk.err ? paNote(tx("projects.linksFailed", "常用链接读取失败：{msg}", { msg: plk.err }), "alert", "data-plk-retry")
        : paNote(tx("projects.loading", "正在加载…"), "status")) + pins;
    }
    if (!ls.length) return head + (pins || paNote(plk.edit ? tx("projects.linksNoneEdit", "把代码仓库、文档、看板等网址添加到这里") : tx("projects.linksNone", "还没有常用链接")));
    return head + `<ul class="plk-list">${ls.map(plkRowHTML).join("")}</ul>` + pins;
  }
  // Repaints only this block (also when 07k's pinned rows change); a focused control keeps focus (a removed row's hands it to the add button).
  function plkPaint() {
    const el = view === "projects" && projUI.at === plk.pid ? $("#projects-body")?.querySelector?.(".plk") : null;
    if (!el) return;
    const a = document.activeElement, k = el.contains?.(a) ? plkKey(a) : null;
    el.innerHTML = plkInner();
    if (k) (plkBtn(...k) || plkBtn("data-plk-add", ""))?.focus?.();
  }

  async function plkRemove(id) {
    const x = plk.links?.find((l) => l.id === id);
    if (!x || plk.saving) return;
    const gen = plk.gen; // another project's list by then: not its link
    if (!await askUser({ icon: "close", title: tx("projects.linkRemoveConfirm", "从常用中移除「{title}」？", { title: x.title }), ok: tx("common.remove", "移除") }) || gen !== plk.gen) return;
    const { fail } = await plkWrite({ id, remove: true });
    if (fail && !fail.authRevoked) toast(tx("projects.linkRemoveFailed", "移除失败：{msg}", { msg: plkErrText(fail) }), "attn");
  }

  // ── add / edit dialog: checks what it can before asking; the hub has the final say.
  // Not a whole http(s) address without credentials (also 07k's outputs).
  function plkUrlBad(url) {
    let u = null;
    try { u = new URL(url); } catch { u = null; }
    return !u || projLen(url) > PLK_URL_MAX || /[\u0000-\u001f\u007f]/.test(url) || !/^https?:$/.test(u.protocol) || !u.hostname || !!u.username || !!u.password;
  }
  function plkCheck(title, url) {
    if (!title) return { field: "name", msg: tx("projects.linkErrName", "请填写名称") };
    if (projLen(title) > PLK_TITLE_MAX) return { field: "name", msg: tx("projects.errNameLong", "名称最多 {n} 个字", { n: PLK_TITLE_MAX }) };
    if (plkUrlBad(url)) return { field: "url", msg: tx("projects.linkErrUrl", "请填写 http:// 或 https:// 开头的完整网址，不含账号密码") };
    return null;
  }
  // Fields go read-only (not disabled) while saving so focus and Escape keep working.
  function plkLock(on) {
    for (const sel of ["#plk-name", "#plk-url"]) { const el = $(sel); if (el) el.readOnly = on; }
    const save = $("#plk-save");
    if (save) save.disabled = on;
  }
  function plkSetError(e) {
    const box = $("#plk-error");
    if (box) box.textContent = e?.msg || "";
    for (const [field, sel] of [["name", "#plk-name"], ["url", "#plk-url"]]) {
      if (e?.field === field) $(sel)?.setAttribute("aria-invalid", "true");
      else $(sel)?.removeAttribute("aria-invalid");
    }
  }
  function plkOpen(id, from) {
    const x = id ? plk.links?.find((l) => l.id === id) : null;
    if (!plkDlg || !plk.pid || plk.saving || (id && !x)) return;
    plk.dseq++;
    Object.assign(plk, { id: x ? x.id : "", from });
    $("#plk-name").value = x?.title || "";
    $("#plk-url").value = x?.url || "";
    const t = $("#plk-title"), [key, fb] = x ? ["projects.linkEdit", "编辑链接"] : ["projects.linkAdd", "添加链接"];
    t.dataset.i18n = key;
    t.textContent = tx(key, fb);
    plkLock(false);
    plkSetError(null);
    if (!plkDlg.open) plkDlg.showModal();
    $("#plk-name").focus();
  }
  async function plkSubmit() {
    const seq = plk.dseq, id = plk.id;
    if (plk.saving || !plkDlg?.open) return;
    const title = $("#plk-name").value.trim(), url = $("#plk-url").value.trim(), bad = plkCheck(title, url);
    if (bad) {
      plkSetError(bad);
      $(bad.field === "url" ? "#plk-url" : "#plk-name").focus();
      return;
    }
    plkLock(true);
    plkSetError(null);
    const r = await plkWrite(id ? { id, title, url } : { title, url });
    if (r.gone || seq !== plk.dseq) return;
    if (r.fail?.authRevoked || !r.fail) { plkDlg.close(); return; }
    // The draft stays as typed, so it can be fixed and sent again.
    plkLock(false);
    plkSetError({ field: "", msg: plkErrText(r.fail) });
  }

  $("#projects-body")?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-plk-add], [data-plk-menu], [data-plk-retry]"), d = b?.dataset;
    if (!d) return;
    if (d.plkRetry !== undefined) {
      plk.err = "";
      plkLoad();
      plkPaint();
    } else if (d.plkMenu !== undefined) projResourceShow(b, [
      [tx("projects.linkEdit", "编辑链接"), (from) => plkOpen(d.plkMenu, from)],
      [tx("projects.linkRemove", "移除链接"), () => plkRemove(d.plkMenu)],
    ]);
    else plkOpen("", b);
  });
  $("#plk-form")?.addEventListener("submit", (e) => { e.preventDefault(); plkSubmit(); });
  $("#plk-form")?.addEventListener("input", () => { if (!plk.saving) plkSetError(null); });
  // Enter in the name moves on to an empty address instead of sending a half-filled form.
  $("#plk-name")?.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" || e.isComposing || e.keyCode === 229 || $("#plk-url").value.trim()) return;
    e.preventDefault();
    $("#plk-url").focus();
  });
  for (const sel of ["#plk-close", "#plk-cancel"]) $(sel)?.addEventListener("click", () => plkDlg.close());
  // Escape and the buttons land here ("close" is queued: a reopened dialog stays). A reset (no opener) moves no focus.
  plkDlg?.addEventListener("close", () => {
    if (plkDlg.open) return;
    const from = plk.from, id = plk.id;
    plk.dseq++;
    plk.from = null;
    if (from) (from.isConnected ? from : plkBtn(id ? "data-plk-menu" : "data-plk-add", id || ""))?.focus?.();
  });
