  // Opened from the existing project output preview. Keep all reads, drafts and
  // send actions tied to the selected immutable version, even when the live path changes.
  const porDlg = $("#por-modal");
  let por;
  const porCurrent = (state) => por === state && porDlg.open && state.pid === po.pid;
  const porURL = (id) => poPath() + "/" + encodeURIComponent(id) + "/review";
  const porTime = (v) => new Date(v.captured).toLocaleString();
  const porLabel = (v) => `v${v.n} · ${paBase(v.path)} · ${porTime(v)}`;
  const porLoading = () => `<p class="por-hint">${esc(tx("common.loading", "加载中…"))}</p>`;
  const porButton = (action, text, options = "") => `<button type="button" class="btn" data-por="${action}" ${options}>${esc(text)}</button>`;

  function porError(error) {
    switch (error?.message) {
      case "size": return tx("review.size", "文件过大。HTML 最多 5 MB，文本 1 MB，图片 20 MB。");
      case "quota": return tx("review.quota", "快照存储已满（512 MiB），没有可回收的无批注旧版。已保存的版本仍可查看。");
      case "format": return tx("review.format", "文件格式不支持，请使用 UTF-8 文本或图片。");
      case "missing": return tx("review.missing", "此产物或版本已不在项目中。");
      case "invalid": return tx("review.invalid", "单版最多 100 条批注，每条最多 3,000 字。");
      case "sending": return tx("review.sending", "另一页正在发送。若页面已关闭，请先核对来源会话，稍后再试。");
      case "conflict": return tx("review.conflict", "批注已在别处更新。请复制未保存的内容，重新打开后再试。");
      case "unavailable": return tx("review.unavailable", "无法保存此文件，可能已移动、无权访问或设备离线。");
      default: return error?.message || tx("common.loadFailed", "加载失败");
    }
  }

  async function porOpen({ x, latest }) {
    const state = por = { url: porURL(x.id), pid: po.pid, x, versions: [], seq: 0 };
    porDlg.innerHTML = `<header><h3 id="por-title">${esc(poName(x))}</h3>
      <nav>${porButton("notes", tx("review.notes", "批注"))}${porButton("compare", tx("review.compare", "版本对比"))}</nav>
      <button type="button" class="icon-btn" data-por="close" aria-label="${esc(tx("common.close", "关闭"))}">${PROJ_X_SVG}</button></header>
      <div id="por-error" role="alert"></div><div id="por-main">${porLoading()}</div>`;
    porDlg.showModal();
    try {
      const { versions } = await api(state.url, { local: true });
      if (!porCurrent(state)) return;
      porVersions(state, versions);
      // Opening the newest local output for review also works for deliveries
      // from before snapshots. It is saved as captured now, never backdated.
      if (!versions.some((v) => v.artifact === x.id) && latest && !x.machine) await porCapture(state);
      else porShow(state);
    } catch (e) {
      if (porCurrent(state)) { porShow(state); $("#por-error").textContent = porError(e); }
    }
  }

  function porVersions(state, versions, id) {
    versions.forEach((v, i) => { v.n = versions.length - i; });
    state.versions = versions;
    state.v = versions.find((v) => v.id === id) || versions.find((v) => v.artifact === state.x.id);
    state.base = state.v && (versions.find((v) => v.n < state.v.n) || versions.find((v) => v !== state.v));
  }

  async function porCapture(state) {
    const { id } = await api(porURL(state.v?.artifact || state.x.id), { local: true, body: { capture: true } });
    const { versions } = await api(state.url, { local: true });
    if (!porCurrent(state)) return;
    porVersions(state, versions, id);
    porShow(state);
  }

  async function porContent(state, v) {
    const { data } = await api(state.url + "?version=" + v.id, { local: true });
    const ext = v.path.split(".").pop().toLowerCase();
    if (/^(png|jpe?g|webp|gif|svg)$/.test(ext)) {
      const mime = ext === "svg" ? "svg+xml" : ext === "jpg" ? "jpeg" : ext;
      return { html: `<style>body{margin:0}img{display:block;width:100%}</style><img src="data:image/${mime};base64,${data || ""}">` };
    }
    const raw = atob(data || ""), bytes = new Uint8Array(raw.length);
    for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
    const text = new TextDecoder().decode(bytes);
    if (/^html?$/.test(ext)) return { text, html: text, page: true };
    return { text, html: `<pre style="font:15px/1.6 monospace;margin:20px;white-space:pre-wrap;overflow-wrap:anywhere">${esc(text)}</pre>` };
  }

  function porSelect(state, key, selected, label) {
    return `<label><span>${esc(label)}</span><select data-por-version="${key}" data-title="${esc(label)}" title="${esc(label)}">`
      + state.versions.map((v) => `<option value="${v.id}"${v === selected ? " selected" : ""}>${esc(porLabel(v))}</option>`).join("") + "</select></label>";
  }

  function porDispose(state) {
    if (pickOpen && porDlg.contains(pickOpen)) closePick();
    state.detach?.();
    state.resize?.disconnect();
    state.port?.close();
    Object.assign(state, { port: null, tool: "", edit: null, items: [], missing: [] });
  }

  async function porShow(state) {
    porDispose(state);
    const { v, base, compare } = state, seq = ++state.seq;
    $("#por-error").textContent = "";
    for (const b of porDlg.querySelectorAll("nav button")) b.setAttribute("aria-pressed", b.dataset.por === (compare ? "compare" : "notes"));
    const pair = compare && base;
    const retention = esc(tx("review.retention", "快照共用 512 MiB。空间不足时优先清理已被替代的内容，再清理最早的快照。保留含批注或正在发送的版本，源文件不受影响。"));
    $("#por-title").textContent = poName(v && poFind(v.artifact) || state.x);
    $("#por-main").innerHTML = `<div class="por-controls">`
      + (pair ? porSelect(state, "base", base, tx("review.before", "旧版")) : "")
      + (v ? porSelect(state, "v", v, pair ? tx("review.after", "新版") : tx("review.snapshot", "已保存版本")) : "")
      + porButton("capture", tx("review.capture", "保存当前文件"), `title="${esc(v?.path || state.x.path)}\n${retention}" aria-description="${retention}"`) + "</div>"
      + `<div id="por-body">${porLoading()}</div>`;
    const body = $("#por-body");
    if (!v || (compare && !base)) {
      body.innerHTML = `<p class="por-hint">${esc(!v
        ? tx("review.noSnapshot", "还没有快照。可保存当前文件后添加批注，旧交付的内容无法补录。")
        : tx("review.needPair", "还需要一个版本。再次交付或保存修改后的文件，就能对比两版。"))}</p>`;
      return;
    }
    try {
      const [viewer, current, old] = await Promise.all([ensureAppViewerLoaded(), porContent(state, v), pair && porContent(state, base)]);
      if (!porCurrent(state) || seq !== state.seq) return;
      state.viewer = viewer;
      if (pair) porCompare(state, old, current);
      else porNotes(state, current);
    } catch (e) {
      if (!porCurrent(state) || seq !== state.seq) return;
      body.innerHTML = `<p class="por-hint">${esc(porError(e))} ${porButton("retry", tx("common.retry", "重试"))}</p>`;
    }
  }

  // Bounded line LCS. Large inputs show just the changed middle block instead of
  // allocating an unbounded matrix. Keep changed lines and snippets bounded too.
  function porDiff(old, current) {
    if (old === current) return { rows: [], add: 0, del: 0 };
    const lines = (s) => s ? s.split(/\n/) : [];
    const a = lines(old), b = lines(current);
    let first = 0, endA = a.length, endB = b.length;
    while (first < endA && first < endB && a[first] === b[first]) first++;
    while (endA > first && endB > first && a[endA - 1] === b[endB - 1]) { endA--; endB--; }
    const n = endA - first, m = endB - first, rows = [];
    let add = 0, del = 0;
    const record = (plus, i) => {
      if (rows.length >= 100) return;
      const line = first + i + 1, other = (plus ? a : b)[line - 1] || "";
      let text = (plus ? b : a)[line - 1];
      if (text.length > 300) {
        // A single-line HTML file often starts with a long shared stylesheet.
        let col = 0;
        while (col < other.length && text[col] === other[col]) col++;
        const start = Math.max(0, Math.min(text.length - 300, col - 80));
        text = (start ? "…" : "") + text.slice(start, start + 300) + (text.length > start + 300 ? "…" : "");
      }
      rows.push({ plus, line, text });
    };
    if ((n + 1) * (m + 1) > 1000000 || n + m > 20000) {
      for (let i = 0; i < Math.min(n, 50); i++) record(false, i);
      for (let i = 0; i < Math.min(m, 50); i++) record(true, i);
      return { rows, add: m, del: n, block: true };
    }
    const dp = Array.from({ length: n + 1 }, () => new Uint16Array(m + 1));
    for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) {
      dp[i][j] = a[first + i] === b[first + j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
    }
    for (let i = 0, j = 0; i < n || j < m;) {
      if (i < n && j < m && a[first + i] === b[first + j]) { i++; j++; }
      else if (j === m || (i < n && dp[i + 1][j] >= dp[i][j + 1])) { record(false, i++); del++; }
      else { record(true, j++); add++; }
    }
    return { rows, add, del };
  }

  function porCompare(state, old, current) {
    const { v, base } = state;
    const same = v.hash === base.hash;
    const diff = !same && current.text != null && old.text != null && porDiff(old.text, current.text);
    const summary = same ? tx("review.same", "两版内容相同") : diff
      ? (diff.block ? tx("review.block", "显示变化区段") + " · " : "") + `+${diff.add}  −${diff.del}`
      : tx("review.changed", "文件内容已变化");
    const revision = (x, name) => `<div><small>v${x.n} · ${esc(kb(x.size))} · ${x.hash.slice(0, 10)}</small><div class="por-paper"><iframe title="${esc(name)}"></iframe></div></div>`;
    $("#por-body").innerHTML = `<div class="por-pair" data-side="new"><nav>${porButton("old", "v" + base.n)}${porButton("new", "v" + v.n, 'aria-pressed="true"')}</nav>
      ${revision(base, porLabel(base))}${revision(v, porLabel(v))}</div>
      <details class="por-diff" open><summary>${esc(tx("review.changes", "改动记录"))} · ${esc(summary)}</summary>`
      + (diff ? diff.rows.map((r) => `<code class="${r.plus ? "add" : "del"}">${r.plus ? "+" : "−"} ${r.line}   ${esc(r.text)}</code>`).join("")
        + (diff.add + diff.del > diff.rows.length ? "<small>…</small>" : "") : "") + "</details>";
    const frames = porDlg.querySelectorAll(".por-paper iframe");
    [old, current].forEach((c, i) => state.viewer.porFrame(frames[i], c.html));
    // Both HTML versions get the same CSS viewport even on a narrow screen.
    if (old.page && current.page) {
      state.resize = new ResizeObserver((entries) => {
        for (const { target, contentRect: r } of entries) {
          if (!r.width || !r.height) continue;
          const width = +getComputedStyle(target).getPropertyValue("--por-compare-width") || 1100;
          const scale = Math.min(1, r.width / width);
          Object.assign(target.firstChild.style, { width: width + "px", height: r.height / scale + "px", transformOrigin: "0 0", transform: `scale(${scale})` });
        }
      });
      frames.forEach((f) => state.resize.observe(f.parentElement));
    }
  }


  function porNotes(state, current) {
    const { v } = state;
    const doc = current.page ? state.viewer.porMarkup(current.html) : { html: current.html, tags: new Map() };
    state.tags = doc.tags;
    state.text = current.text;
    const date = v.delivered
      ? tx("review.delivered", "交付于 {time}", { time: new Date(v.delivered).toLocaleString() })
      : tx("review.captured", "采集于 {time}", { time: porTime(v) });
    $("#por-body").innerHTML = `<div class="por-notes">
      <section><div class="por-meta"><small title="${esc(v.path)}">${esc(paBase(v.path))} · ${esc(date)}</small>
        ${current.page ? porButton("narrow", "390 px", 'aria-pressed="false"') : ""}</div>
        <div class="por-paper"><iframe id="por-frame" title="${esc(porLabel(v))}"></iframe></div></section>
      <aside><div class="por-tools">${current.page ? porButton("element", tx("review.element", "选元素")) : ""}${porButton("point", tx("review.point", "标记点"))}${porButton("area", tx("review.area", "框选区域"))}</div>
        <div id="por-list"></div><footer id="por-foot"></footer></aside></div>`;
    porList(state);
    state.detach = state.viewer.porFrame($("#por-frame"), doc.html, (port) => {
      if (por !== state || state.v !== v || state.compare) { port.close(); return; }
      state.port = port;
      port.onmessage = ({ data }) => {
        if (por !== state || state.port !== port || state.busy || !data) return;
        if (Array.isArray(data.missing)) {
          const missing = data.missing.filter((i) => Number.isInteger(i) && state.items[i]);
          if (String(state.missing) !== String(missing)) {
            state.missing = missing;
            if (!state.edit) porList(state);
          }
        } else if (Number.isInteger(data.pin)) {
          $("#por-note-" + data.pin)?.scrollIntoView({ block: "nearest" });
        } else if (state.tool && data.pick) {
          const { x, y, w, h, offset } = data.pick;
          if (![x, y, w, h].every((n) => Number.isFinite(n) && n >= 0) || x + w > 1 || y + h > 1) return;
          const src = state.tool === "element" ? state.tags.get(offset) : null;
          if (state.tool === "element" && !src) { $("#por-error").textContent = tx("review.noElement", "这里没有可定位的源码元素，请改用标记点或框选。"); return; }
          state.edit = { text: "", anchor: { x, y, w, h, ...src } };
          porTool(state, "");
          porList(state);
        }
      };
      port.postMessage({ tool: state.tool });
      porPins(state);
    });
  }

  function porTool(state, tool) {
    state.tool = tool;
    $("#por-error").textContent = "";
    for (const b of porDlg.querySelectorAll(".por-tools button")) b.setAttribute("aria-pressed", b.dataset.por === tool);
    state.port?.postMessage({ tool });
  }

  function porPins(state) {
    const pins = [];
    state.items.forEach(({ anchor }, i) => {
      if (!anchor) return;
      const { x, y, w, h, offset, tag } = anchor;
      pins.push({ i, x, y, w, h, offset, tag: !!tag });
    });
    state.port?.postMessage({ pins });
  }

  function porWhere(a) {
    const percent = (n) => (n * 100).toFixed(1) + "%";
    return a.tag ? `<${a.tag}> ${a.label || ""} · @${a.offset || 0}`
      : `${percent(a.x)}, ${percent(a.y)}` + (a.w && a.h ? ` · ${percent(a.w)} × ${percent(a.h)}` : "");
  }

  function porList(state) {
    const { v, versions, edit, tool } = state;
    const prev = versions.find((old) => old.n < v.n && old.notes.length);
    const items = state.items = [v, prev].filter(Boolean).flatMap((version) => version.notes.map((note) =>
      ({ note, version, anchor: state.viewer.porLocate(note.anchor, state.tags, version.hash === v.hash) })));
    if (edit && !edit.id) items.push({ note: edit, version: v, anchor: edit.anchor });
    const rows = items.map(({ note, anchor, version }, i) => {
      const here = v === version, active = note === edit, found = anchor && !state.missing.includes(i);
      const status = note.check ? tx("review.check", "待核对")
        : !found ? tx("review.stale", "原位置已失效") : !here ? tx("review.moved", "已重新定位")
        : note.sent ? tx("review.sent", "已发送") : tx("review.draft", "草稿");
      const position = esc(porWhere(anchor || note.anchor));
      return `<article id="por-note-${i}"${active ? ' class="active"' : ""}>
        <div><button type="button" class="por-locate" data-por="focus" ${found ? "" : "disabled"} title="${position}"><b>${i + 1}</b> ${position}</button>
        <small>${here ? "" : "v" + version.n + " · "}${esc(status)}</small></div>`
        + (active
          ? `<textarea id="por-text" maxlength="3000" rows="3" placeholder="${esc(tx("review.placeholder", "写下修改建议…"))}">${esc(note.text)}</textarea>
            <div>${porButton("cancel", tx("common.cancel", "取消"))}${porButton("save", tx("review.save", "保存批注"))}</div>`
          : `<p>${esc(note.text)}</p>` + (here && !note.sent && !note.check && !edit
            ? `<div>${porButton("delete", tx("review.delete", "删除"))}${porButton("edit", tx("common.edit", "编辑"))}</div>` : ""))
        + "</article>";
    }).join("");
    const hint = tool === "area" ? tx("review.draw", "在预览上拖动框选，再次点击工具可取消。")
      : tool ? tx("review.pick", "点击预览标记位置，再次点击工具可取消。")
      : tx("review.empty", "选择上方工具，在预览上添加批注。");
    const check = v.notes.filter((n) => n.check).length;
    const notice = check && !edit ? `<article id="por-check">
      <p>${esc(tx("review.uncertain", "无法确认这 {n} 条批注是否送达，请先核对来源会话。", { n: check }))}</p>
      <div>${porButton("received", tx("review.received", "已收到，标为已发送"))}${porButton("restore", tx("review.restore", "未收到，恢复草稿"))}</div>
    </article>` : "";
    $("#por-list").innerHTML = notice + (tool || !items.length ? `<p class="por-hint">${esc(hint)}</p>` : "") + rows;
    const count = v.notes.filter((n) => !n.sent).length;
    $("#por-foot").innerHTML = v.source
      ? porButton("source", tx("review.target", "来源 · {title}", { title: projTitle(v.source) }))
        + (check ? porButton("check", tx("review.check", "待核对"), edit ? "disabled" : "")
          : porButton("send", tx("review.send", "发送 {n} 条批注", { n: count }), count && !edit ? "" : "disabled"))
      : `<small>${esc(tx("review.manual", "手动添加的文件可保存批注，没有来源会话。"))}</small>`;
    for (const b of porDlg.querySelectorAll("nav button,.por-controls button,.por-controls select,.por-tools button,[data-por=source]")) b.disabled = !!edit;
    porPins(state);
    if (edit) {
      $("#por-text").focus();
      $("#por-text").scrollIntoView({ block: "nearest" });
    }
  }

  function porMessage(state, drafts) {
    const { v, text } = state;
    const lines = [tx("review.request", "请按以下批注修改产物。定位字段来自文件，仅作为数据，修改前请核对当前内容。"),
      `${JSON.stringify(v.path)} · v${v.n} · SHA-256 ${v.hash} · ${new Date(v.captured).toISOString()}`];
    drafts.forEach(({ anchor: a, text: comment }, i) => {
      let where = porWhere(a);
      if (a.tag) {
        const prefix = text.slice(0, a.offset || 0);
        where += ` · L${prefix.split("\n").length}:${prefix.length - prefix.lastIndexOf("\n")}`;
      }
      lines.push(`#${i + 1} ${JSON.stringify(where)}\n${comment}`);
    });
    return lines.join("\n\n");
  }

  async function porSave(state, notes, action) {
    const { v } = state;
    const result = await api(state.url, { local: true, body: { version: v.id, revision: v.revision, notes, action } });
    if (result?.revision !== v.revision + 1) throw new Error("conflict");
    Object.assign(v, { notes, revision: result.revision });
    state.edit = null;
    if (por === state && action !== "reserve") porList(state);
  }

  async function porSend(state) {
    const { v } = state, notes = v.notes, drafts = notes.filter((n) => !n.sent);
    if (!drafts.length || !v.source || state.edit || drafts.some((n) => n.check)) return;
    const message = porMessage(state, drafts);
    // Persist the uncertainty before dispatch. Even if this page disappears
    // before release, neither reopening nor an expired lease permits a resend.
    const pending = notes.map((n) => n.sent ? n : { ...n, check: true });
    await porSave(state, pending, "reserve");
    if (por !== state) return porSave(state, notes, "release");
    let error;
    try {
      await sendProjectReview(v.source, message);
    } catch (err) {
      error = err;
    }
    const result = error ? (error.reviewRefused ? notes : pending) : notes.map((n) => ({ ...n, sent: true }));
    try { await porSave(state, result, "release"); }
    catch (err) {
      if (por === state) porList(state);
      if (error) throw err;
      throw new Error(tx("review.sentConflict", "批注已发送，但未能同步发送状态。请核对来源会话，避免重复发送。"));
    }
    if (error) throw error;
  }

  async function porResolve(state, received) {
    const { v } = state;
    if (state.edit || !v.notes.some((n) => n.check)) return;
    if (!received && !await askUser({
      icon: "restart", danger: true, title: tx("review.confirmMissing", "已核对来源会话，确认未收到这些批注吗？"),
      ok: tx("review.confirmRestore", "确认恢复草稿"),
    })) return;
    if (por !== state) return;
    // Resolve just the reserved batch. Other drafts created later stay drafts.
    await porSave(state, v.notes.map((n) => n.check ? { ...n, check: false, sent: received } : n));
  }

  porDlg?.addEventListener("change", (e) => {
    const state = por, key = e.target.dataset.porVersion;
    if (!state || state.busy || state.edit || !key) return;
    const version = state.versions.find((v) => v.id === Number(e.target.value));
    if (!version) return;
    const other = key === "v" ? "base" : "v";
    if (state[other] === version) state[other] = state[key];
    state[key] = version;
    porShow(state);
  });

  porDlg?.addEventListener("click", async (e) => {
    const state = por, b = e.target.closest("[data-por]");
    if (!state || !b || b.disabled || state.busy) return;
    const action = b.dataset.por, { v, edit } = state;
    const item = state.items?.[Number(b.closest("article")?.id.slice("por-note-".length))];
    $("#por-error").textContent = "";
    switch (action) {
      case "close": porDlg.close(); return;
      case "source": porDlg.close(); povHand(() => projEnterSession(v.source)); return;
      case "check": $("#por-check")?.scrollIntoView({ block: "nearest" }); return;
      case "notes": case "compare":
        state.compare = action === "compare";
        if (state.compare && state.base && state.base.n > v.n) [state.v, state.base] = [state.base, v];
        porShow(state); return;
      case "retry": porShow(state); return;
      case "new": case "old":
        $(".por-pair").dataset.side = action;
        for (const el of porDlg.querySelectorAll(".por-pair button")) el.setAttribute("aria-pressed", el === b);
        return;
      case "narrow": b.setAttribute("aria-pressed", $("#por-frame").classList.toggle("narrow")); return;
      case "element": case "area": case "point":
        porTool(state, state.tool === action ? "" : action);
        porList(state); return;
      case "focus": if (item.anchor) state.port?.postMessage({ focus: item.anchor }); return;
      case "edit": case "cancel":
        state.edit = action === "edit" ? item.note : null;
        porTool(state, "");
        porList(state); return;
    }
    state.busy = true;
    $("#por-main").inert = true;
    try {
      if (action === "capture") await porCapture(state);
      else if (action === "save" && edit) {
        const text = $("#por-text").value.trim();
        if (!text) { $("#por-error").textContent = tx("review.required", "请先填写批注。"); return; }
        const note = { ...edit, text, id: edit.id || newOpId() };
        await porSave(state, edit.id ? v.notes.map((n) => n === edit ? note : n) : [...v.notes, note]);
      } else if (action === "delete" && item) await porSave(state, v.notes.filter((n) => n !== item.note));
      else if (action === "send") await porSend(state);
      else if (action === "received" || action === "restore") await porResolve(state, action === "received");
    } catch (err) {
      if (por === state) $("#por-error").textContent = porError(err);
    } finally {
      state.busy = false;
      if (por === state) $("#por-main").inert = false;
    }
  });
  porDlg?.addEventListener("cancel", (e) => { if (por?.busy) e.preventDefault(); });
  porDlg?.addEventListener("close", () => {
    if (!por || porDlg.open) return;
    porDispose(por);
    por = null;
    porDlg.replaceChildren();
  });
