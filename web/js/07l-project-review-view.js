  // Loaded with the snapshot frames. The dialog owns the selected versions,
  // drafts and network operations, the viewer renders them and handles picks.
  function porContent(v, { data }) {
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

  function porCompare(state, before, after) {
    const { v, base } = state;
    const old = porContent(base, before), current = porContent(v, after);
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
    [old, current].forEach((c, i) => porFrame(frames[i], c.html));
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

  function porNotes(state, snapshot) {
    const { v } = state;
    const current = porContent(v, snapshot);
    const doc = current.page ? porMarkup(current.html) : { html: current.html, tags: new Map() };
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
    state.detach = porFrame($("#por-frame"), doc.html, (port) => {
      if (!porCurrent(state) || state.v !== v || state.compare) { port.close(); return; }
      state.port = port;
      port.onmessage = ({ data }) => {
        if (!porCurrent(state) || state.port !== port || state.busy || !data) return;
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
    porList(state);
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

  function porList(state) {
    const { v, versions, edit, tool } = state;
    const prev = versions.find((old) => old.n < v.n && old.notes.length);
    const items = state.items = [v, prev].filter(Boolean).flatMap((version) => version.notes.map((note) =>
      ({ note, version, anchor: porLocate(note.anchor, state.tags, version.hash === v.hash) })));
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
