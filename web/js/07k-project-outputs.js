  // ───────────────────────────── project outputs (07h's 最近产物 / 全部产物, pinned ones under 07j's 常用)
  // GET /api/super/projects/<id>/artifacts when the page opens (also another project, its directories changing or a
  // session moving between projects: 07e projSessionChanged), on retry and on the resources page's refresh; never
  // polled or tied to repaints. Rows, newest first: files the project's sessions handed over (the hub collects them)
  // and ones added here. POST to the same path adds {title,path,machine} or {title,url}, pins {id,pinned}, removes
  // {id,remove:true} (the record only, never the file), restores {id,restore:true}, links {id,linkWith} or unlinks
  // {id,unlink:true} versions; every answer is both lists {artifacts, removed} and replaces them. One write at a time.
  // Rows sharing a group are versions of one output: one line each (its newest), opening the versions dialog below;
  // removed rows and 常用's pins stay one per row. Removed rows and pins on their own open the file itself; a pinned
  // version opens the dialog on that version, so it is checked there.
  // pid / key: the project and directories the list is for; seq drops stale reads, gen (a reset) write answers and undo offers.
  // rmv: the resources page shows the removed rows instead (never the overview or 常用).
  // Dialog: dseq bumps on open / close so a late answer never touches a newer dialog; from its opener.
  const PO_RECENT = 3;
  const po = { pid: "", key: "", seq: 0, gen: 0, list: null, removed: null, rmv: false, err: "", busy: false, saving: false, dseq: 0, from: null, gsrc: null, groups: [], gix: new Map() };
  const poDlg = $("#po-modal");
  const PO_ART = {
    ...PLK_ART,
    web: "M3 4h18v16H3zM3 8h18M6 6h.5M9 6h.5M9 12l-2 2 2 2m6-4 2 2-2 2",
    pic: "M3 4h18v16H3zM3 17l6-6 4 4 3-3 5 5M15 8h1",
    file: PLK_ART.doc,
  };
  const PO_PIN_SVG = plkSvg("M9 3h6l-1 7 4 4v1H6v-1l4-4-1-7M7 3h10m-5 12v6");
  const poPath = (pid = po.pid) => "/api/super/projects/" + encodeURIComponent(pid) + "/artifacts";
  // A scheme makes it an address (C:\ is a drive, a path poCheck refuses); anything else is a file path.
  const poIsUrl = (s) => /^[a-z][a-z0-9+.-]*:/i.test(s) && !/^[a-z]:[\\/]/i.test(s);
  const poName = (x) => x.title || x.url || paBase(x.path);
  const poFind = (id) => po.list?.find((x) => x.id === id) || po.removed?.find((x) => x.id === id) || null;
  function poBtn(attr, v) {
    return [...($("#projects-body")?.querySelectorAll?.(`.proj-outputs [${attr}]`) || [])].find((b) => b.getAttribute(attr) === v);
  }
  const PO_KEYS = ["data-po-view", "data-po-vers", "data-po-open", "data-po-src", "data-po-pin", "data-po-menu", "data-po-restore", "data-po-removed", "data-po-back", "data-po-add", "data-po-refresh", "data-po-retry", "data-pa-tab"];
  const poKey = (a) => { const n = PO_KEYS.find((k) => a?.hasAttribute?.(k)); return n ? [n, a.getAttribute(n)] : null; };
  const poLists = (r) => ({ list: poParse(r?.artifacts), removed: poParse(r?.removed) });

  // Well-formed rows, once each: a file (path, on this hub or one of its computers) or an http(s) address, never both.
  function poParse(a) {
    const seen = new Set(), str = (v) => (typeof v === "string" ? v : "");
    return (Array.isArray(a) ? a : []).filter((x) => {
      const url = str(x?.url), path = str(x?.path);
      if (!x || typeof x.id !== "string" || !x.id || seen.has(x.id) || (url ? path || !/^https?:\/\//i.test(url) : !path)) return false;
      seen.add(x.id);
      return true;
    }).map((x) => {
      const s = x.source;
      return {
        id: x.id, title: str(x.title), path: str(x.path), url: str(x.url), machine: str(x.machine), at: str(x.at), pinned: x.pinned === true,
        group: str(x.group), previousAt: str(x.previousAt),
        source: s && typeof s.session === "string" && s.session ? { kind: str(s.kind), session: s.session, machine: str(s.machine), title: str(s.title) } : null,
      };
    });
  }
  // Icon and extension: an address by 07j's kinds; a file by its extension (page, picture, table, document, other).
  function poKind(x) {
    if (x.url) return [plkKind(x.url), ""];
    const ext = (/\.([a-z0-9]{1,8})$/i.exec(x.path)?.[1] || "").toLowerCase();
    const k = /^html?$/.test(ext) ? "web" : /^(png|jpe?g|gif|webp|svg)$/.test(ext) ? "pic" : /^(csv|tsv|xlsx?)$/.test(ext) ? "stats"
      : /^(md|markdown|mdx|pdf|txt|docx?)$/.test(ext) ? "doc" : "file";
    return [k, ext.length <= 4 ? ext.toUpperCase() : ""];
  }
  // Where a row is: a file's computer (an offline or unknown one says so), or an address's host.
  function poWhere(x, ms) {
    if (x.url) { try { return new URL(x.url).host; } catch { return x.url; } }
    const m = projMachineOf(ms, x.machine);
    return !m.id ? tx("projects.dirLocal", "Hub") : m.online ? m.name : tx("projects.outOffline", "{name} · 离线", { name: m.name });
  }
  const poTip = (x, ms) => poName(x) + "\n" + (x.url || poWhere(x, ms) + " · " + x.path);
  // A file's numbered name as the hub's artifactVersionRe reads it (spec-v2.md): [its computer, directory, name up to
  // the number and extension; the number], else null.
  function poVerOf(x) {
    const p = x.path, d = p.lastIndexOf("/") + 1, e = p.lastIndexOf("."), ext = e >= d ? p.slice(e) : "";
    const m = /^(.+[-_ .][vV])(\d{1,9})$/.exec(p.slice(d, p.length - ext.length));
    return m && [[x.machine, p.slice(0, d), m[1], ext].join("\0"), +m[2]];
  }
  // The visible rows by group in the list's order (its newest row's place), each newest first, or highest number first
  // when all are one file's numbered names, each number once; nothing else is guessed. gix: a row's id to its group and
  // version number. Once per list.
  function poGroups() {
    if (po.gsrc !== po.list) {
      const by = new Map();
      po.gsrc = po.list;
      po.groups = [];
      po.gix = new Map();
      for (const x of po.list || []) {
        const g = x.group && by.get(x.group);
        if (g) g.push(x);
        else { po.groups.push([x]); if (x.group) by.set(x.group, po.groups.at(-1)); }
      }
      for (const g of po.groups) {
        const vs = g.length > 1 ? g.map(poVerOf) : [], k = vs[0]?.[0];
        if (k && vs.every((v) => v?.[0] === k) && new Set(vs.map((v) => v[1])).size === g.length) {
          const n = new Map(g.map((x, i) => [x, vs[i][1]]));
          g.sort((a, b) => n.get(b) - n.get(a));
          for (const x of g) po.gix.set(x.id, [g, n.get(x)]);
        } else g.forEach((x, i) => po.gix.set(x.id, [g, g.length > 1 ? g.length - i : 0]));
      }
    }
    return po.groups;
  }
  const poGroupOf = (id) => (poGroups(), po.gix.get(id)?.[0] || null);
  // A version's number in its group, its own or by delivery the oldest 1; 0 for a row on its own (removed ones too, v0).
  const poVerN = (x) => (poGroups(), po.gix.get(x.id)?.[1] || 0);
  // A row's name for what acts on it alone (pin, remove), its version said once it has others.
  const poLabel = (x) => { const n = poVerN(x); return n ? poName(x) + " · " + tx("projects.outVer", "第 {n} 版", { n }) : poName(x); };
  // The title: an address opens in a new tab (no opener or referrer); a file in the viewer, on its own computer only.
  const poOpenHTML = (x, cls, inner, tip) => (x.url
    ? `<a class="${cls}" href="${esc(x.url)}" target="_blank" rel="noopener noreferrer" data-po-open="${esc(x.id)}" title="${esc(tip)}">${inner}</a>`
    : `<button type="button" class="${cls}" data-po-open="${esc(x.id)}" title="${esc(tip)}">${inner}</button>`);
  // A toggle: its name stays, aria-pressed says whether it is pinned; the tooltip says what a click does.
  const poPinText = (x) => x.pinned ? tx("projects.outUnpin", "取消固定") : tx("projects.outPin", "固定到常用");
  const poPinHTML = (x, name) => {
    const t = poPinText(x);
    return `<button type="button" class="icon-btn po-pin${x.pinned ? " is-on" : ""}" data-po-pin="${esc(x.id)}" aria-pressed="${x.pinned}" title="${esc(t)}"`
      + ` aria-label="${esc(tx("projects.outPin", "固定到常用") + " · " + name)}">${PO_PIN_SVG}</button>`;
  };

  // From 07h for a real project p: the outputs block, the latest few (overview) or all of them (resources, all).
  function projOutputsHTML(p, all) {
    if (p.id !== po.pid) {
      projOutputsReset();
      po.pid = p.id;
    }
    if (!all) po.rmv = false;
    const key = JSON.stringify((p.directories || []).map((d) => [d.machine || "", d.path]));
    if (key !== po.key) {
      po.key = key;
      poLoad();
    }
    // A full page repaint drops focus inside this block; hand it to the same control once the page is in.
    const a = document.activeElement, k = a?.closest?.(".proj-outputs") ? poKey(a) : null;
    if (k) queueMicrotask(() => { if (!a.isConnected) poBtn(...k)?.focus?.(); });
    return `<section class="proj-outputs">${poInner(all)}</section>`;
  }
  // 07j's 常用 block: this project's pinned rows under the links; editing (resources) adds a way to unpin. A version
  // of a group says which and opens the versions dialog on it, like the list; any other pin opens itself.
  function projOutputsPinnedHTML(editing) {
    const ps = po.pid && po.pid === plk.pid ? (po.list || []).filter((x) => x.pinned) : [];
    if (!ps.length) return "";
    const ms = projMachines();
    return `<ul class="plk-list po-pins">${ps.map((x) => {
      const [k] = poKind(x), ver = poGroupOf(x.id)?.length > 1, tip = poTip(x, ms);
      const inner = `<span class="plk-ico is-${k}">${plkSvg(PO_ART[k])}</span><span class="plk-t">${esc(ver ? poLabel(x) : poName(x))}</span>`
        + (x.url && !ver ? `<span class="plk-go">${plkSvg("M6 18 18 6M7 6h11v11")}</span>` : "");
      const head = ver ? `<button type="button" class="plk-link" data-po-view="${esc(x.id)}" aria-haspopup="dialog" title="${esc(tip)}">${inner}</button>`
        : poOpenHTML(x, "plk-link", inner, tip);
      return `<li>${head}${editing ? `<span class="plk-acts">${poPinHTML(x, poLabel(x))}</span>` : ""}</li>`;
    }).join("")}</ul>`;
  }
  // 07h paReset(true) (sign-out via 07d resetProjects, leaving the page): drops the lists, answers in flight, the dialog
  // and this project's undo / retry toasts.
  function projOutputsReset() {
    po.seq++;
    po.gen++;
    po.dseq++;
    Object.assign(po, { pid: "", key: "", list: null, removed: null, rmv: false, err: "", busy: false, saving: false, from: null, gsrc: null, groups: [], gix: new Map() });
    dismissToastsWhere((el) => el.dataset?.toastTag === "po");
    povReset();
    if (poDlg?.open) poDlg.close();
    $("#po-form")?.reset?.();
    poSetError(null);
  }
  // 07e projSessionChanged: a file outside the project's directories follows its session, so the list may have changed.
  // What was read may belong elsewhere now: drop it (and 常用's pins) so a failed read never shows it again.
  function projOutputsMoved() {
    if (!po.pid) return;
    Object.assign(po, { list: null, removed: null, err: "" });
    povSync();
    poLoad();
  }

  async function poLoad() {
    const seq = ++po.seq;
    po.busy = true;
    let r = null, fail = null;
    try { r = await projApi(poPath()); } catch (err) { fail = err; }
    if (seq !== po.seq) return;
    po.busy = false;
    if (fail) po.err = fail.message || tx("common.loadFailed", "加载失败");
    else { Object.assign(po, poLists(r), { err: "" }); poDropOffers(); }
    poPaint();
  }
  // Returns { fail } once the answer is in, or { gone } when a reset or another project outdated it.
  async function poWrite(body) {
    const gen = po.gen;
    po.saving = true;
    let r = null, fail = null;
    try { r = await projApi(poPath(), body); } catch (err) { fail = err; }
    if (gen !== po.gen) return { gone: true };
    po.saving = false;
    if (!fail) {
      po.seq++;
      Object.assign(po, poLists(r), { err: "", busy: false });
      poDropOffers();
      poPaint();
    }
    return { fail };
  }
  // Undo / retry offers are keyed by row ("po:" + id), so a newer one replaces the older; once fresh lists no longer
  // have the row under 已移除 (restored, added again), its offer goes. Other rows' offers stay.
  function poDropOffers() {
    const ids = new Set(po.removed.map((x) => x.id));
    dismissToastsWhere((el) => el.dataset?.toastTag === "po" && !!el.dataset.toastKey && !ids.has(el.dataset.toastKey.slice(3)));
  }

  // mode: "recent" (overview), "all" (resources, removable) or "removed" (restorable only, never pinned or removed again).
  // g: the row's group, newest first; its newest (x) stands for it, its title and version count open the dialog.
  function poRowHTML(g, mode, ms, dup) {
    const x = g[0], [k, ext] = poKind(x), name = poName(x), label = poLabel(x), t = Date.parse(x.at), when = paWhen(t);
    const rs = tx("projects.outRestore", "恢复");
    const s = x.source, sep = `<span class="po-sep" aria-hidden="true">·</span>`, where = poWhere(x, ms);
    // A name another row shares shows its whole path (or address), so the two can be told apart.
    const meta = x.url && !s ? `<span class="po-where" title="${esc(x.url)}">${esc(x.url)}</span>`
      : [`<span class="po-where">${esc(where)}</span>`, dup ? `<span class="mono" title="${esc(x.url || x.path)}">${esc(x.url || x.path)}</span>` : "",
      s ? `<button type="button" class="po-src" data-po-src="${esc(x.id)}" title="${esc(tx("projects.outSource", "回到原会话"))}">${esc(projTitle(s))}</button>`
        : `<span>${esc(tx("projects.outManual", "手动添加"))}</span>`].filter(Boolean).join(sep);
    const vers = tx("projects.outVers", "{n} 个版本", { n: g.length });
    const head = mode === "removed" ? poOpenHTML(x, "po-t", esc(name), poTip(x, ms))
      : `<button type="button" class="po-t" data-po-view="${esc(x.id)}" aria-haspopup="dialog" title="${esc(poTip(x, ms))}">${esc(name)}</button>`
        + (g.length > 1 ? `<button type="button" class="po-vers" data-po-vers="${esc(x.id)}" aria-haspopup="dialog" aria-label="${esc(vers + " · " + name)}">${esc(tx("projects.outVersShort", "{n} 版", { n: g.length }))}</button>` : "");
    return `<li class="po-row"><span class="plk-ico is-${k}">${plkSvg(PO_ART[k])}${ext ? `<span class="po-ext">${esc(ext)}</span>` : ""}</span>`
      + `<div class="po-data"><div class="po-head">${head}</div><div class="po-meta">${meta}`
      + (when ? `<time datetime="${esc(x.at)}" title="${esc(new Date(t).toLocaleString())}">${esc(when)}</time>` : "")
      + `</div></div>`
      + (mode === "removed" ? `<button type="button" class="btn small" data-po-restore="${esc(x.id)}" aria-label="${esc(rs + " · " + name)}">${esc(rs)}</button>`
        : poPinHTML(x, label) + (mode === "all" ? projResourceMore("po", x.id, label) : ""))
      + `</li>`;
  }
  // The resources page's head: 已移除 (its count once any) and refresh / add, or back to all outputs and refresh.
  function poInner(all) {
    const rv = all && po.rmv, ls = rv ? po.removed : po.list, n = po.removed?.length || 0;
    const title = rv ? tx("projects.outRemovedTitle", "已移除的产物") : all ? tx("projects.allOutputs", "全部产物") : tx("projects.outputs", "最近产物");
    const refresh = `<button type="button" class="btn small" data-po-refresh${po.busy ? ' aria-busy="true"' : ""}>`
      + `${esc(po.busy ? tx("projects.paRefreshing", "刷新中…") : tx("projects.paRefresh", "刷新"))}</button>`;
    const right = rv ? `<span class="po-acts"><button type="button" class="pa-shlink" data-po-back>${esc(tx("projects.outBack", "返回全部产物"))}</button>${refresh}</span>`
      : all ? `<span class="po-acts"><button type="button" class="pa-shlink" data-po-removed>${esc(tx("projects.outRemovedOpen", "已移除"))}`
        + `${n ? ` <span class="po-n">${n}</span>` : ""}</button>${refresh}`
        + `<button type="button" class="btn small" data-po-add aria-haspopup="dialog">${esc(tx("projects.outAdd", "添加产物"))}</button></span>`
      : `<button type="button" class="pa-shlink" data-pa-tab="resources">${esc(tx("projects.allResources", "全部资料"))}${PROJ_CHEV_SVG}</button>`;
    const head = paSh(title, right);
    if (!ls) {
      return head + (po.err ? paNote(tx("projects.outFailed", "产物读取失败：{msg}", { msg: po.err }), "alert", "data-po-retry")
        : paNote(tx("projects.loading", "正在加载…"), "status"));
    }
    const stale = po.err ? paNote(tx("projects.paStale", "刷新失败，显示的是上次的结果：{msg}", { msg: po.err }), "alert", "data-po-retry") : "";
    if (!ls.length) {
      return head + stale + `<p class="pa-hint">${esc(rv ? tx("projects.outNoneRemoved", "没有已移除的产物，移除的记录会留在这里，可以随时恢复")
        : all ? tx("projects.outNoneAll", "会话交付的文件会自动收集到这里，也可以手动添加文件或网址") : tx("projects.noOutputs", "还没有产物"))}</p>`;
    }
    const ms = projMachines(), names = new Map(), mode = rv ? "removed" : all ? "all" : "recent", gs = rv ? ls.map((x) => [x]) : poGroups();
    for (const [x] of gs) names.set(poName(x), (names.get(poName(x)) || 0) + 1);
    return head + stale + `<ul class="po-list">${(all ? gs : gs.slice(0, PO_RECENT)).map((g) => poRowHTML(g, mode, ms, names.get(poName(g[0])) > 1)).join("")}</ul>`;
  }
  // Repaints this block and 07j's 常用 (its pinned rows); a focused control keeps focus. One that went (a removed or
  // restored row's, 已移除 / back after a switch) hands it on to back in the removed view, else 已移除 or add.
  function poPaint() {
    povSync();
    if (view !== "projects" || projUI.at !== po.pid) return;
    plkPaint();
    const el = $("#projects-body")?.querySelector?.(".proj-outputs");
    if (!el) return;
    const a = document.activeElement, k = el.contains?.(a) ? poKey(a) : null;
    el.innerHTML = poInner(paUI.tab === "resources");
    const next = po.rmv ? "data-po-back" : k?.[0] === "data-po-back" ? "data-po-removed" : "data-po-add";
    if (k) (poBtn(...k) || poBtn(next, "") || poBtn("data-pa-tab", "resources"))?.focus?.();
  }

  async function poPin(x) {
    if (!x || po.saving) return;
    const { fail, gone } = await poWrite({ id: x.id, pinned: !x.pinned });
    if (fail && !fail.authRevoked) toast(tx("projects.outPinFailed", "常用没有更新：{msg}", { msg: plkErrText(fail) }), "attn");
    if (!gone && !fail && !x.pinned && poFind(x.id)?.pinned) {
      poBtn("data-po-pin", x.id)?.classList.add("just-pinned");
      (plkBtn("data-po-open", x.id) || plkBtn("data-po-view", x.id))?.classList.add("just-pinned");
    }
  }
  // Confirmed first; done, a toast offers undo for a while. Its toasts are tagged "po" so a reset takes them away, and
  // an offer only acts while its project's list is still the one shown (gen). True once removed.
  async function poRemove(x) {
    if (!x || po.saving) return false;
    const title = poLabel(x), gen = po.gen;
    if (!await askUser({ icon: "close", title: tx("projects.outRemoveConfirm", "从项目资料中移除「{title}」？", { title }),
      text: [tx("projects.outRemoveNote", "只移除这条记录，不会删除原文件。")], ok: tx("common.remove", "移除") }) || gen !== po.gen) return false;
    const { fail, gone } = await poWrite({ id: x.id, remove: true });
    if (gone || fail?.authRevoked) return false;
    if (fail) { toast(tx("projects.linkRemoveFailed", "移除失败：{msg}", { msg: plkErrText(fail) }), "attn"); return false; }
    toast(tx("projects.outRemoved", "已移除「{title}」", { title }), "", { ttl: 7000, tag: "po", key: "po:" + x.id,
      action: { label: tx("common.undo", "撤销"), run: () => { if (gen === po.gen) poRestore(x); } } });
    return true;
  }
  // Undo and the removed list's 恢复 alike; the answer repaints both lists and 常用. A failure (another write still
  // going included) says so and offers to try again.
  async function poRestore(x) {
    if (!x) return;
    const gen = po.gen, { fail, gone } = po.saving ? { fail: new Error(tx("projects.outBusy", "上一项改动还在保存")) } : await poWrite({ id: x.id, restore: true });
    if (gone || !fail || fail.authRevoked) return;
    toast(tx("projects.outRestoreFailed", "没有恢复「{title}」：{msg}", { title: poName(x), msg: plkErrText(fail) }), "attn", { tag: "po", key: "po:" + x.id,
      action: { label: tx("projects.retry", "重试"), run: () => { if (gen === po.gen) poRestore(x); } } });
  }

  // ── add dialog: a file path (on a chosen computer) or an http(s) address, and an optional title; the hub has the final say.
  function poCheck(loc, title) {
    if (!loc) return { field: "loc", msg: tx("projects.outErrLoc", "请填写文件路径或网址") };
    if (poIsUrl(loc) ? plkUrlBad(loc) : !/^~?\//.test(loc) || /[\u0000-\u001f\u007f]/.test(loc)) {
      return { field: "loc", msg: poIsUrl(loc) ? tx("projects.linkErrUrl", "请填写 http:// 或 https:// 开头的完整网址，不含账号密码") : tx("projects.outErrPath", "文件请填写绝对路径或 ~/ 开头的路径") };
    }
    if (projLen(title) > PLK_TITLE_MAX) return { field: "name", msg: tx("projects.errNameLong", "名称最多 {n} 个字", { n: PLK_TITLE_MAX }) };
    return null;
  }
  // The computer only matters for a file, and only when this hub has more than one. 00's picker button follows
  // only option changes, so a hidden flip is handed to it here (not on every keystroke).
  function poSyncMachine() {
    const sel = $("#po-machine"), hide = !!sel && (sel.options.length < 2 || poIsUrl($("#po-loc").value.trim()));
    if (!sel || sel.hidden === hide) return;
    sel.hidden = hide;
    if (typeof syncPick === "function") syncPick(sel);
  }
  // Fields go read-only (not disabled) while saving so focus and Escape keep working.
  function poLock(on) {
    for (const sel of ["#po-loc", "#po-name"]) { const el = $(sel); if (el) el.readOnly = on; }
    for (const sel of ["#po-machine", "#po-save"]) { const el = $(sel); if (el) el.disabled = on; }
  }
  function poSetError(e) {
    const box = $("#po-error");
    if (box) box.textContent = e?.msg || "";
    for (const [field, sel] of [["loc", "#po-loc"], ["name", "#po-name"]]) {
      if (e?.field === field) $(sel)?.setAttribute("aria-invalid", "true");
      else $(sel)?.removeAttribute("aria-invalid");
    }
  }
  function poOpen(from) {
    if (!poDlg || !po.pid || po.saving) return;
    po.dseq++;
    po.from = from;
    $("#po-loc").value = "";
    $("#po-name").value = "";
    const sel = $("#po-machine");
    sel.innerHTML = projMachineOptsHTML();
    sel.value = "";
    poSyncMachine();
    poLock(false);
    poSetError(null);
    if (!poDlg.open) poDlg.showModal();
    $("#po-loc").focus();
  }
  async function poSubmit() {
    const seq = po.dseq;
    if (po.saving || !poDlg?.open) return;
    const loc = $("#po-loc").value.trim(), title = $("#po-name").value.trim(), bad = poCheck(loc, title);
    if (bad) {
      poSetError(bad);
      $(bad.field === "name" ? "#po-name" : "#po-loc").focus();
      return;
    }
    poLock(true);
    poSetError(null);
    const r = await poWrite(poIsUrl(loc) ? { title, url: loc } : { title, path: loc, machine: $("#po-machine").value || "" });
    if (r.gone || seq !== po.dseq) return;
    if (r.fail?.authRevoked || !r.fail) { poDlg.close(); return; }
    // The draft stays as typed, so it can be fixed and sent again.
    poLock(false);
    poSetError({ field: "", msg: plkErrText(r.fail) });
  }

  // ── versions dialog (#pov-modal): a row's group as a bar of versions (oldest first), the selected one's preview,
  // where it is, and what acts on it alone (pin; remove on resources; link / unlink; open; take to a new chat).
  // A preview is read only once the dialog shows, from that file's own computer and path (exact=1, nothing else).
  // There are no copies, so a version other than its group's newest shows (opens, is quoted) only once its file is
  // proven unchanged since delivery (X-File-Mtime-Ms not past at, asked again right before it opens or is quoted)
  // and no newer version has its path; else it says why. The newest is the current file and says so. Addresses are
  // only shown, never fetched here.
  // id: the selected row; ids: its group at the last paint (where to go once it is removed); seq drops stale reads,
  // gen stale link answers; pv: the read { key, st, kind, text, src, mtime, size, err }; box: what the box shows;
  // chk: the seq an open / quote is being checked under (one at a time, dropped with the read).
  const PO_TEXT_MAX = 20000;
  const pov = { id: "", ids: [], from: null, pick: false, seq: 0, gen: 0, pv: null, box: "", chk: -1 };
  const povDlg = $("#pov-modal");
  const POV_KEYS = ["data-pov-review", "data-pov-ver", "data-pov-link", "data-pov-unlink", "data-po-pin", "data-po-rm", "data-pov-cand", "data-pov-src", "data-pov-open", "data-pov-quote", "data-pov-retry", "data-pov-close"];
  const povBtn = (attr, v) => [...(povDlg?.querySelectorAll?.(`[${attr}]`) || [])].find((b) => b.getAttribute(attr) === v) || povDlg?.querySelector?.(`[${attr}]`);
  const povCur = () => (pov.id && po.list?.find((x) => x.id === pov.id)) || null;
  // The selected row, its group (newest first), whether it is the newest and whether a newer one took its path.
  function povCtx() {
    const x = povCur(), g = x && poGroupOf(x.id), i = g ? g.indexOf(x) : -1;
    return i < 0 ? null : { x, g, latest: i === 0, over: !x.url && g.slice(0, i).some((y) => y.path === x.path && y.machine === x.machine) };
  }
  // Why the selected version can't show: null while reading, "" once it can, else the reason.
  function povWhy(c) {
    const { x, latest, over } = c, pv = pov.pv, gone = (why) => (latest ? why : tx("projects.outPvGone", "这一版已无法查看。{why}", { why }));
    if (x.url) return "";
    if (over) return gone(tx("projects.outPvOver", "后来的版本写到了同一个路径，这一版已被覆盖"));
    if (!pv || pv.st === "loading") return null;
    if (pv.st === "error") return tx("projects.outPvFailed", "文件读取失败（{msg}）", { msg: pv.err });
    if (pv.st === "offline") return gone(tx("projects.outPvOffline", "{name} 不在线，读不到这个文件", { name: projMachineOf(projMachines(), x.machine).name }));
    if (pv.st === "missing") return gone(tx("projects.outPvMissing", "文件已不在原来的位置"));
    if (latest) return "";
    const at = Date.parse(x.at);
    if (!Number.isFinite(pv.mtime) || !Number.isFinite(at)) return gone(tx("projects.outPvUnknown", "这台电脑没有给出修改时间，无法确认还是这一版"));
    return pv.mtime > at ? gone(tx("projects.outPvChanged", "文件在交付后已修改，无法核实原内容")) : "";
  }
  const povUsable = (c) => c.latest || povWhy(c) === "";
  // One plain line naming the selected version and where it is (no line breaks or direction marks from its fields).
  function povQuote(x) {
    const text = tx("projects.outQuoteText", "产物「{name}」 {loc}", { name: poLabel(x), loc: x.url || x.path })
      .replace(/[\u202a-\u202e\u2066-\u2069]/g, "").replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/g, " ").trim();
    return { text, machine: x.url ? null : x.machine };
  }

  function povOpen(id, from) {
    if (!povDlg || !po.list?.some((x) => x.id === id)) return;
    povReset();
    Object.assign(pov, { id, from });
    if ($("#pov-q")) $("#pov-q").value = "";
    povPaint();
    if (!povDlg.open) povDlg.showModal();
    povDlg.querySelector?.("[data-pov-close]")?.focus?.();
  }
  // Closing, another project or page: drops the read in flight, the preview (its iframe and image) and link answers.
  function povReset() {
    const shown = !!pov.id;
    if (shown && $("#por-modal")?.open) $("#por-modal").close?.();
    pov.seq++;
    pov.gen++;
    if (pov.pv?.src) URL.revokeObjectURL(pov.pv.src);
    Object.assign(pov, { id: "", ids: [], from: null, pick: false, pv: null, box: "" });
    if (shown && povDlg?.open) povDlg.close();
    for (const s of ["#pov-head", "#pov-cands", "#pov-err", "#pov-vers", "#pov-box", "#pov-info", "#pov-foot"]) { const el = $(s); if (el) el.innerHTML = ""; }
    if ($("#pov-pick")) $("#pov-pick").hidden = true;
  }
  // From poPaint (fresh lists): follows the selected row; once it went, the next of its group, else the dialog closes.
  function povSync() {
    if (!pov.id) return;
    if (!povCur()) {
      const next = pov.ids.find((id) => po.list?.some((x) => x.id === id));
      if (!next) { povDlg.close(); return; }
      Object.assign(pov, { id: next, pick: false });
    }
    povPaint();
  }

  const reviewableFile = (path) => /\.(?:html?|md|markdown|txt|csv|tsv|png|jpe?g|webp|gif|svg)$/i.test(path);

  // Everything follows the selected version, its read (povRead) settled first so nothing shows another's.
  function povPaint() {
    const c = povCtx();
    if (!c) return;
    povRead(c);
    const { x, g } = c, a = document.activeElement, k = povDlg.contains?.(a) ? POV_KEYS.find((n) => a.hasAttribute?.(n)) : null, ka = k && a.getAttribute(k);
    const ms = projMachines(), name = poName(x), label = poLabel(x), id = esc(x.id), pv = pov.pv, use = povUsable(c), close = tx("common.close", "关闭");
    const link = tx("projects.outLink", "关联版本"), unlink = tx("projects.outUnlink", "解除关联"), rm = tx("projects.outRemove", "移除记录");
    pov.ids = g.map((y) => y.id);
    $("#pov-head").innerHTML = `<h3 id="pov-title" title="${esc(name)}">${esc(name)}</h3><span class="pov-acts">`
      + `<button type="button" class="pa-shlink" data-pov-link aria-expanded="${pov.pick}" aria-controls="pov-pick" aria-label="${esc(link + " · " + label)}">${esc(link)}</button>`
      + (g.length > 1 ? `<button type="button" class="pa-shlink" data-pov-unlink="${id}" aria-label="${esc(unlink + " · " + label)}">${esc(unlink)}</button>` : "")
      + (paUI.tab === "resources" ? `<button type="button" class="pa-shlink" data-po-rm="${id}" aria-label="${esc(rm + " · " + label)}">${esc(rm)}</button>` : "")
      + poPinHTML(x, label)
      + `<button type="button" class="icon-btn" data-pov-close title="${esc(tx("common.closeEsc", "关闭 (Esc)"))}" aria-label="${esc(close)}">${PROJ_X_SVG}</button></span>`;
    $("#pov-pick").hidden = !pov.pick;
    if (pov.pick) $("#pov-cands").innerHTML = povCandsHTML(g);
    $("#pov-vers").innerHTML = g.length > 1 ? [...g].reverse().map((y) => {
      const t = tx("projects.outVer", "第 {n} 版", { n: poVerN(y) }) + " · " + poName(y);
      return `<button type="button" data-pov-ver="${esc(y.id)}" aria-pressed="${y === x}" title="${esc(t)}">${esc(t)}</button>`;
    }).join("") : "";
    // Where it is and when: delivered (or added), the file's own change time once read, size; then what the box can't say.
    const t = Date.parse(x.at), prev = Date.parse(x.previousAt), ok = !x.url && pv?.st === "ok" && use;
    const sub = [poWhere(x, ms), !Number.isFinite(t) ? "" : x.source ? tx("projects.outAt", "交付于 {time}", { time: paWhen(t) }) : tx("projects.outAddedAt", "添加于 {time}", { time: paWhen(t) }),
      ok && Number.isFinite(pv.mtime) ? tx("projects.outMtime", "修改于 {time}", { time: paWhen(pv.mtime) }) : "", ok && pv.size ? kb(pv.size) : ""].filter(Boolean);
    const review = reviewableFile(x.path);
    const notes = [ok && c.latest && Number.isFinite(t) && pv.mtime > t ? tx("projects.outPvEdited", "交付后改过，显示的是当前文件") : "",
      Number.isFinite(prev) && review && x.source ? tx("projects.outPrevious", "此路径在 {time} 也交付过文件，只有已保存的版本可以对比。", { time: paWhen(prev) })
        : Number.isFinite(prev) ? tx("projects.outPrevAt", "此路径在 {time} 也交付过文件，未保存当时的内容", { time: paWhen(prev) }) : ""].filter(Boolean);
    $("#pov-info").innerHTML = `<p class="pov-path mono" title="${esc(x.url || x.path)}">${esc(x.url || x.path)}</p>`
      + `<p class="pov-sub">${ok && c.latest ? `<span class="pov-tag">${esc(tx("projects.outPvCurrent", "当前文件"))}</span>` : ""}${sub.map((s) => `<span>${esc(s)}</span>`).join(`<span aria-hidden="true">·</span>`)}</p>`
      + notes.map((s) => `<p class="pov-warn">${esc(s)}</p>`).join("")
      + (review ? `<button type="button" class="btn" data-pov-review="${id}">${esc(tx("projects.outReview", "批注与版本对比"))}</button>` : "");
    const s = x.source, openT = poKind(x)[0] === "web" ? tx("projects.outOpenHtml", "打开交互稿") : tx("projects.outOpen", "打开原件");
    $("#pov-foot").innerHTML = (s ? `<button type="button" class="po-src" data-pov-src="${id}" title="${esc(tx("projects.outSource", "回到原会话"))}">${esc(tx("projects.outFrom", "来源"))} · ${esc(projTitle(s))}</button>`
      : `<span class="pov-src">${esc(tx("projects.outManual", "手动添加"))}</span>`)
      + (x.url ? `<a class="btn" href="${esc(x.url)}" target="_blank" rel="noopener noreferrer" data-pov-open="${id}">${esc(openT)}</a>`
        : `<button type="button" class="btn" data-pov-open="${id}"${use ? "" : " disabled"}>${esc(openT)}</button>`)
      + `<button type="button" class="btn primary" data-pov-quote="${id}"${use ? "" : " disabled"}>${esc(tx("projects.outQuote", "带到新会话"))}</button>`;
    povBox(c);
    if (k) povBtn(k, ka)?.focus?.();
  }
  // Other shown rows (not of this group), each with its whole path or address, matching the filter.
  function povCandsHTML(g) {
    const q = ($("#pov-q")?.value || "").trim().toLowerCase(), ms = projMachines();
    const cs = (po.list || []).filter((y) => !g.includes(y) && (!q || [poName(y), y.path, y.url].some((v) => v.toLowerCase().includes(q))));
    if (!cs.length) return `<li class="pa-hint">${esc(q ? tx("projects.outLinkNoMatch", "没有匹配的产物") : tx("projects.outLinkNone", "项目里没有其他产物可以关联"))}</li>`;
    return cs.map((y) => `<li><button type="button" data-pov-cand="${esc(y.id)}"><span>${esc(poLabel(y))}</span>`
      + `<small class="mono">${esc(y.url || poWhere(y, ms) + " · " + y.path)}</small></button></li>`).join("");
  }

  // Reads the selected version once per what decides it (row, place, newest or not, its computer up), so pov.pv is
  // always the shown version's; a newer read or a reset drops an answer in flight. force: try again.
  function povRead(c, force) {
    const { x, latest, over } = c, on = projMachineOf(projMachines(), x.machine).online;
    const key = JSON.stringify([x.id, x.path, x.machine, x.url, x.at, latest, over, on]);
    if (!force && pov.pv?.key === key) return;
    const seq = ++pov.seq;
    if (pov.pv?.src) URL.revokeObjectURL(pov.pv.src);
    pov.pv = { key, st: x.url || over ? "none" : on ? "loading" : "offline" };
    if (pov.pv.st !== "loading") return;
    povFetch(x).catch((err) => ({ st: "error", err: err?.message || tx("common.loadFailed", "加载失败") })).then((r) => {
      if (seq !== pov.seq) return;
      // An SVG needs its type to show; other pictures are recognized by their bytes.
      if (r.blob) r.src = URL.createObjectURL(new Blob([r.blob], { type: /\.svg$/i.test(x.path) ? "image/svg+xml" : "" }));
      pov.pv = { key, ...r, blob: null };
      povPaint();
    });
  }
  const povFile = (x, as, init) => authFetch("/api/file?path=" + encodeURIComponent(x.path) + (x.machine ? "&machine=" + encodeURIComponent(x.machine) : "")
    + "&exact=1" + (as ? "&as=" + as : ""), { credentials: "same-origin", ...init });
  const povMtime = (res) => { const mt = res.headers.get("X-File-Mtime-Ms") || ""; return /^\d{1,16}$/.test(mt) ? +mt : NaN; };
  async function povFetch(x) {
    const k = poKind(x)[0], as = k === "web" ? "html" : k === "pic" ? "image" : "";
    const res = await povFile(x, as);
    if (res.status === 404) return { st: "missing" };
    if (!res.ok) { let e = {}; try { e = await res.json(); } catch {} throw new Error(e.error || tx("file.cantOpen", "打不开这个文件")); }
    const h = (n) => res.headers.get(n) || "", kind = as === "html" ? "html" : h("X-File-Kind");
    const r = { st: "ok", kind, mtime: povMtime(res), size: +h("X-File-Size") || 0 };
    if (kind === "html" || kind === "text") r.text = await res.text();
    else if (kind === "image") r.blob = await res.blob();
    return r;
  }
  // An older version shown fine may have been overwritten since: right before it opens or is quoted its file is asked
  // again (HEAD, no content). Unless still there and not past at, the read is redone to say why; false either way, as
  // when another click is checking or the read, the selection or the dialog moved on meanwhile.
  async function povCheck(c) {
    if (pov.chk === pov.seq) return false;
    const seq = pov.chk = pov.seq;
    let ok = false;
    try {
      const res = await povFile(c.x, "", { method: "HEAD", cache: "no-store" });
      ok = res.ok && povMtime(res) <= Date.parse(c.x.at);
    } catch {}
    if (seq !== pov.seq || !povDlg.open) return false;
    if (!ok) { povRead(c, true); povPaint(); }
    return ok;
  }
  // Real HTML runs in an opaque-origin frame (scripts only: no same-origin, forms, popups; no cookies or referrer),
  // laid out at desktop width and scaled down by CSS; an image as <img>; text escaped; anything else by its kind.
  function povBoxHTML(c) {
    const { x, latest } = c, why = povWhy(c), pv = pov.pv, [k, ext] = poKind(x), name = esc(poName(x));
    const ico = `<span class="plk-ico is-${k}">${plkSvg(PO_ART[k])}${ext ? `<span class="po-ext">${esc(ext)}</span>` : ""}</span>`;
    if (x.url) return `<div class="pov-note">${ico}<p class="mono">${esc(x.url)}</p><p>${esc(tx("projects.outPvUrl", "网址不会在这里自动打开，需要时点「打开原件」"))}</p></div>`;
    if (why === null) return `<p class="pov-note" role="status">${esc(tx("projects.loading", "正在加载…"))}</p>`;
    if (why) {
      return `<div class="pov-note" role="${latest || pv?.st === "error" ? "status" : "alert"}">${ico}<p>${esc(why)}</p>`
        + (pv?.st === "error" ? `<button type="button" class="btn small" data-pov-retry>${esc(tx("projects.retry", "重试"))}</button>` : "") + `</div>`;
    }
    if (pv.kind === "html") return `<iframe class="pov-frame" sandbox="allow-scripts" credentialless referrerpolicy="no-referrer" tabindex="-1" title="${name}"></iframe>`;
    if (pv.kind === "image") return `<img src="${esc(pv.src)}" alt="${name}">`;
    if (pv.kind === "text") return `<pre class="pov-text">${esc(pv.text.slice(0, PO_TEXT_MAX))}</pre>`;
    return `<div class="pov-note">${ico}<p>${esc(tx("projects.outPvNone", "这种文件没有预览，可以打开原件查看"))}</p></div>`;
  }
  // Rewritten only when it changes (an iframe would reload); the read's key tells two same-looking ones apart.
  function povBox(c) {
    const box = $("#pov-box"), h = povBoxHTML(c), sig = pov.pv?.key + "\n" + h;
    if (!box || sig === pov.box) return;
    pov.box = sig;
    box.innerHTML = h;
    if (h.startsWith("<iframe")) { const f = box.querySelector?.("iframe"); if (f) f.srcdoc = pov.pv.text; }
  }
  // Link / unlink the selected version; the answer regroups (poPaint, povSync). A failure says so in the dialog.
  async function povWrite(body, key, zh) {
    const gen = pov.gen, err = $("#pov-err");
    if (po.saving) { err.textContent = tx("projects.outBusy", "上一项改动还在保存"); return false; }
    err.textContent = "";
    const { fail, gone } = await poWrite(body);
    if (gone || gen !== pov.gen) return false;
    err.textContent = fail && !fail.authRevoked ? tx(key, zh, { msg: plkErrText(fail) }) : "";
    return !fail;
  }
  // Hands off to the viewer, a session or a new chat: closed first, focus left to what opens.
  function povHand(run) {
    povReset();
    run();
  }

  $("#projects-body")?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-po-view], [data-po-vers], [data-po-open], [data-po-src], [data-po-pin], [data-po-menu], [data-po-restore], [data-po-removed], [data-po-back], [data-po-add], [data-po-refresh], [data-po-retry]"), d = b?.dataset;
    if (!d) return;
    const x = poFind(d.poOpen ?? d.poSrc ?? d.poPin ?? d.poMenu ?? d.poRestore);
    if (d.poView !== undefined || d.poVers !== undefined) povOpen(d.poView ?? d.poVers, b);
    // An address opens by its own link.
    else if (d.poOpen !== undefined) { if (x?.path) openFile(x.path, { onlyMachine: x.machine || "" }); }
    else if (d.poSrc !== undefined) { if (x?.source) projEnterSession(x.source); }
    else if (d.poPin !== undefined) poPin(x);
    else if (d.poMenu !== undefined) {
      if (!x) return;
      const items = [[poPinText(x), () => poPin(x)]];
      if (x.source) items.push([tx("projects.outSource", "回到原会话"), () => projEnterSession(x.source)]);
      items.push([tx("projects.outRemove", "移除记录"), () => poRemove(x)]);
      projResourceShow(b, items);
    }
    else if (d.poRestore !== undefined) poRestore(x);
    else if (d.poRemoved !== undefined || d.poBack !== undefined) {
      po.rmv = d.poRemoved !== undefined;
      poPaint();
    }
    else if (d.poAdd !== undefined) poOpen(b);
    else {
      po.err = "";
      if (!po.busy) poLoad();
      poPaint();
    }
  });
  $("#po-form")?.addEventListener("submit", (e) => { e.preventDefault(); poSubmit(); });
  $("#po-form")?.addEventListener("input", () => {
    if (!po.saving) poSetError(null);
    poSyncMachine();
  });
  for (const sel of ["#po-close", "#po-cancel"]) $(sel)?.addEventListener("click", () => poDlg.close());
  // Escape and the buttons land here ("close" is queued: a reopened dialog stays). A reset (no opener) moves no focus.
  poDlg?.addEventListener("close", () => {
    if (poDlg.open) return;
    const from = po.from;
    po.dseq++;
    po.from = null;
    if (from) (from.isConnected ? from : poBtn("data-po-add", ""))?.focus?.();
  });

  // Each action names the version it was drawn for and acts only while that one is still the selected one.
  povDlg?.addEventListener("click", async (e) => {
    const b = e.target?.closest?.(POV_KEYS.map((k) => `[${k}]`).join(", ")), d = b?.dataset, c = povCtx();
    if (!d || !c) return;
    const { x } = c, mine = (v) => v === x.id;
    if (d.povClose !== undefined) povDlg.close();
    else if (d.povReview !== undefined) { if (mine(d.povReview)) porOpen(c); }
    else if (d.povVer !== undefined) {
      if (mine(d.povVer) || !c.g.some((y) => y.id === d.povVer)) return;
      Object.assign(pov, { id: d.povVer, pick: false });
      $("#pov-err").textContent = "";
      povPaint();
    } else if (d.povLink !== undefined) {
      pov.pick = !pov.pick;
      povPaint();
      if (pov.pick) $("#pov-q")?.focus?.();
    } else if (d.povCand !== undefined) {
      if (await povWrite({ id: x.id, linkWith: d.povCand }, "projects.outLinkFailed", "关联失败（{msg}）") && pov.id) {
        pov.pick = false;
        povPaint();
        povDlg.querySelector?.("[data-pov-link]")?.focus?.();
      }
    } else if (d.povUnlink !== undefined) {
      if (mine(d.povUnlink) && await povWrite({ id: x.id, unlink: true }, "projects.outUnlinkFailed", "解除关联失败（{msg}）") && pov.id) povDlg.querySelector?.("[data-pov-link]")?.focus?.();
    } else if (d.poPin !== undefined) { if (mine(d.poPin)) poPin(x); }
    // Removed from this very dialog: it closes, so the modal no longer makes the undo toast inert.
    else if (d.poRm !== undefined) { const gen = pov.gen; if (mine(d.poRm) && await poRemove(x) && gen === pov.gen) povDlg.close(); }
    else if (d.povSrc !== undefined) { if (mine(d.povSrc) && x.source) povHand(() => projEnterSession(x.source)); }
    // An address opens by its own link (a new tab; the dialog stays).
    else if (d.povOpen !== undefined) { if (mine(d.povOpen) && !x.url && povUsable(c) && (c.latest || await povCheck(c))) povHand(() => openFile(x.path, { onlyMachine: x.machine || "" })); }
    else if (d.povQuote !== undefined) { if (mine(d.povQuote) && povUsable(c) && (c.latest || x.url || await povCheck(c))) povHand(() => projLaunchOpen(true, po.pid, povQuote(x))); }
    else if (d.povRetry !== undefined) { povRead(c, true); povPaint(); }
  });
  $("#pov-q")?.addEventListener("input", () => { const c = povCtx(); if (c && pov.pick) $("#pov-cands").innerHTML = povCandsHTML(c.g); });
  // Escape and the close button land here ("close" is queued: a reopened dialog stays); a reset or hand-off has
  // already cleared it, so focus stays where that put it. Else back to the row (repainted: its group's title).
  povDlg?.addEventListener("close", () => {
    if (povDlg.open || !pov.id) return;
    const from = pov.from, ids = pov.ids;
    povReset();
    if (from) (from.isConnected ? from : ids.map((id) => poBtn("data-po-view", id)).find(Boolean))?.focus?.();
  });
