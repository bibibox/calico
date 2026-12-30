  // ───────────────────────────── file viewer (side pane and wide page) and fullscreen image lightbox (/app-viewer.js)
  const CSV_EXT = /\.(csv|tsv)$/i;
  const TSV_EXT = /\.tsv$/i;
  const CSV_NUM_RE = /^[+-]?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?%?$/;
  function fileRelContextFromOpts(opts = {}) {
    const cwd = String(opts.cwd || "").trim();
    const rel = String(opts.rawRelPath || "").trim();
    return cwd && rel ? { cwd, rel } : null;
  }
  function fileRelQuerySuffix(relCtx) {
    if (!relCtx || !relCtx.cwd || !relCtx.rel) return "";
    return "&cwd=" + encodeURIComponent(relCtx.cwd) + "&rel=" + encodeURIComponent(relCtx.rel);
  }
  async function findFileCandidates(candidates, tries = fileTries(), relQS = "") {
    for (const m of tries) {
      for (const p of candidates) {
        const f = await fetchFile(p, m, relQS);
        if (f) return { file: f, reqPath: p };
      }
    }
    return null;
  }
  async function fetchHtmlFileCandidates(candidates, tries = fileTries(), relQS = "") {
    for (const m of tries) {
      for (const p of candidates) {
        const hf = await fetchHtmlFile(p, [m], relQS);
        if (hf) return { file: hf, reqPath: p };
      }
    }
    return null;
  }
  async function probeVideoFileCandidates(candidates, tries = fileTries(), relQS = "") {
    for (const m of tries) {
      for (const p of candidates) {
        const vf = await probeVideoFile(p, [m], relQS);
        if (vf) return { file: vf, reqPath: p };
      }
    }
    return null;
  }
  const FILE_NAV_MAX = 30;
  function captureFileNavEntry() {
    if (!__S.fvCur) return null;
    const p = __S.fvCur.path || __S.fvCur.reqPath || "";
    if (!p) return null;
    const body = $("#fv-body");
    return {
      path: p,
      reqPath: __S.fvCur.reqPath || p,
      machine: __S.fvCur.machine || "",
      name: cleanAttachName(p),
      scrollTop: body ? Math.max(0, Math.round(body.scrollTop || 0)) : 0,
      scrollLeft: body ? Math.max(0, Math.round(body.scrollLeft || 0)) : 0,
      csvMode: __S.fvCur.isCsv ? (__S.fvCur.viewMode || "table") : "",
      csvPage: __S.fvCur.isCsv ? (__S.fvCur.csvPage || 0) : 0,
    };
  }
  function renderFileErrorHtml(msg, attemptedPath = "", { allowNavBack = false, isWide = false } = {}) {
    const pathHtml = attemptedPath ? `<p class="fv-err-path">${esc(attemptedPath)}</p>` : "";
    let btnHtml = "";
    if (allowNavBack && __S.fileNavStack.length > 0) {
      const prev = __S.fileNavStack[__S.fileNavStack.length - 1];
      const prevName = prev?.name || cleanAttachName(prev?.path || prev?.reqPath || "");
      const lbl = prevName ? tx("file.navBackTo", "返回 {name}", { name: prevName }) : tx("file.navBack", "返回上一个文件");
      btnHtml = `<button type="button" class="fv-err-back" data-fv-nav-back><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M15 18l-6-6 6-6"/></svg><span>${esc(lbl)}</span></button>`;
    } else if (isWide && __S.navCur > 0) {
      const lbl = tx("file.navBack", "返回上一个文件");
      btnHtml = `<button type="button" class="fv-err-back" data-rv-nav-back><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M15 18l-6-6 6-6"/></svg><span>${esc(lbl)}</span></button>`;
    }
    return `<div class="fv-err"><p class="fv-note">${esc(msg)}</p>${pathHtml}${btnHtml}</div>`;
  }
  let fvAnchorSeq = 0, fvAnchorPulseTimer = 0;
  function normalizeMdAnchorText(raw) {
    return String(raw || "")
      .replace(/^\[[ xX~/]\]\s*/, "")
      .replace(/[\u200b-\u200d\ufeff]/g, "")
      .replace(/\s+/g, " ")
      .replace(/[…]+$/, "")
      .trim()
      .toLowerCase();
  }
  function stripMdLineForAnchor(rawLine) {
    let s = String(rawLine || "").trim();
    s = s.replace(/^#{1,6}\s+/, "");
    s = s.replace(/^[-*+•]\s+/, "");
    s = s.replace(/^\d+[.)]\s+/, "");
    s = s.replace(/^`?\[[ xX~/]\]`?\s+/, "");
    s = s.replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1");
    s = s.replace(/\[([^\]]+)\]\([^)]*\)/g, "$1");
    s = s.replace(/`([^`]+)`/g, "$1");
    s = s.replace(/\*\*\*([^*]+)\*\*\*/g, "$1");
    s = s.replace(/\*\*([^*]+)\*\*/g, "$1");
    s = s.replace(/~~([^~]+)~~/g, "$1");
    s = s.replace(/(^|[\s(（])\*([^*\n]+)\*/g, "$1$2");
    return normalizeMdAnchorText(s);
  }
  function findMarkdownAnchorTarget(rootEl, rawText, anchor) {
    if (!rootEl || !anchor || typeof rootEl.querySelectorAll !== "function") return null;
    const normTitle = normalizeMdAnchorText(anchor.title || "");
    const normObj = normalizeMdAnchorText(anchor.objective || "");
    const lineNum = Number(anchor.line) || 0;
    const wantKind = anchor.kind === "heading" ? "heading" : "item";

    let rawNorm = "";
    let rawKind = wantKind;
    let rawOrd = -1;
    if (lineNum > 0 && rawText) {
      const rawLines = String(rawText).replace(/\r\n?/g, "\n").split("\n");
      let inFence = false;
      let hIdx = -1;
      let liIdx = -1;
      for (let i = 0; i < rawLines.length; i++) {
        const l = rawLines[i];
        const t = l.trim();
        if (/^(?:`{3,}|~{3,})/.test(t)) { inFence = !inFence; continue; }
        if (inFence) continue;
        const isH = /^#{1,4}\s+/.test(l);
        const isLi = /^\s*(?:[-*+•]|\d+[.)])\s+/.test(l);
        if (isH) hIdx++;
        if (isLi) liIdx++;
        if (i + 1 === lineNum) {
          rawNorm = stripMdLineForAnchor(l);
          if (isH) { rawKind = "heading"; rawOrd = hIdx; }
          else if (isLi) { rawKind = "item"; rawOrd = liIdx; }
          break;
        }
      }
    }

    const headings = [...(rootEl.querySelectorAll("h1, h2, h3, h4, h5, h6") || [])];
    const items = [...(rootEl.querySelectorAll("li") || [])];
    const allNodes = [...(rootEl.querySelectorAll("h1, h2, h3, h4, h5, h6, li") || [])];
    const objByNode = new Map();
    let curHeadingNorm = "";
    for (const n of allNodes) {
      if (/^H[1-6]$/i.test(n.tagName || "")) curHeadingNorm = normalizeMdAnchorText(n.textContent || "");
      else objByNode.set(n, curHeadingNorm);
    }

    const primaryList = rawKind === "heading" ? headings : items;
    const fallbackList = rawKind === "heading" ? items : headings;

    const matchesText = (elNorm) => {
      if (!elNorm) return false;
      if (rawNorm && (elNorm === rawNorm || elNorm.startsWith(rawNorm) || rawNorm.startsWith(elNorm))) return true;
      if (normTitle && (elNorm === normTitle || elNorm.startsWith(normTitle) || elNorm.includes(normTitle))) return true;
      return false;
    };

    if (rawOrd >= 0 && rawOrd < primaryList.length) {
      const direct = primaryList[rawOrd];
      if (matchesText(normalizeMdAnchorText(direct.textContent || ""))) return direct;
    }

    const pickBest = (list, useOrd) => {
      let best = null, bestScore = 0;
      for (let i = 0; i < list.length; i++) {
        const el = list[i];
        const elNorm = normalizeMdAnchorText(el.textContent || "");
        if (!elNorm) continue;
        let score = 0;
        if (rawNorm && elNorm === rawNorm) score = 120;
        else if (normTitle && elNorm === normTitle) score = 110;
        else if (normTitle && elNorm.startsWith(normTitle)) score = 95;
        else if (rawNorm && rawNorm.length >= 4 && (elNorm.startsWith(rawNorm) || rawNorm.startsWith(elNorm))) score = 85;
        else if (normTitle && normTitle.length >= 2 && elNorm.includes(normTitle)) score = 75;
        else if (rawNorm && rawNorm.length >= 8 && elNorm.includes(rawNorm.slice(0, 24))) score = 65;
        if (score <= 0) continue;
        if (normObj) {
          const hNorm = objByNode.get(el) || "";
          if (hNorm && (hNorm === normObj || hNorm.includes(normObj) || normObj.includes(hNorm))) score += 12;
        }
        if (useOrd && rawOrd >= 0) {
          score += Math.max(0, 8 - Math.abs(i - rawOrd));
        }
        if (score > bestScore) { bestScore = score; best = el; }
      }
      return best;
    };

    return pickBest(primaryList, true) || pickBest(fallbackList, false) || null;
  }
  function scrollIntoViewSettled(target, scroller, behavior) {
    if (!target || typeof target.scrollIntoView !== "function") return Promise.resolve();
    let res;
    try {
      res = target.scrollIntoView({ behavior, block: "center", inline: "nearest" });
    } catch {
      try { res = target.scrollIntoView(); } catch { return Promise.resolve(); }
    }
    if (res && typeof res.then === "function") return res;
    if (behavior !== "smooth" || !scroller || typeof scroller.addEventListener !== "function") {
      return Promise.resolve();
    }
    return new Promise((resolve) => {
      let tid = 0;
      const done = () => {
        clearTimeout(tid);
        scroller.removeEventListener("scrollend", done);
        scroller.removeEventListener("scroll", onScroll);
        resolve();
      };
      const onScroll = () => {
        clearTimeout(tid);
        tid = setTimeout(done, 100);
      };
      scroller.addEventListener("scrollend", done, { once: true });
      scroller.addEventListener("scroll", onScroll, { passive: true });
      tid = setTimeout(done, 110);
    });
  }
  function pulseMarkdownAnchor(rootEl, target) {
    if (!target?.classList) return;
    if (fvAnchorPulseTimer) { clearTimeout(fvAnchorPulseTimer); fvAnchorPulseTimer = 0; }
    for (const prev of rootEl?.querySelectorAll?.(".is-anchor-pulse") || []) {
      prev.classList.remove("is-anchor-pulse");
    }
    void target.offsetWidth;
    target.classList.add("is-anchor-pulse");
    fvAnchorPulseTimer = setTimeout(() => {
      fvAnchorPulseTimer = 0;
      target.classList?.remove("is-anchor-pulse");
    }, 2500);
  }
  function applyFileAnchor(bodyEl, seqId, rawText, anchor) {
    const rootEl = bodyEl?.querySelector?.("#fv-code-src") || bodyEl;
    const target = findMarkdownAnchorTarget(rootEl, rawText, anchor);
    if (!target) return false;
    const anchorId = ++fvAnchorSeq;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const behavior = reduced ? "auto" : "smooth";
    const run = async () => {
      if (anchorId !== fvAnchorSeq || seqId !== __S.fileSeq || !target.isConnected) return;
      await scrollIntoViewSettled(target, bodyEl, behavior);
      if (anchorId !== fvAnchorSeq || seqId !== __S.fileSeq || !target.isConnected) return;
      pulseMarkdownAnchor(rootEl, target);
    };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(() => { run(); });
    else run();
    return true;
  }
  function applyFileScroll(bodyEl, seqId, opts = {}) {
    if (!bodyEl) return;
    if (opts.anchor && !opts.restoringFileNav) {
      if (applyFileAnchor(bodyEl, seqId, __S.fvCur?.rawText || "", opts.anchor)) return;
    }
    const top = opts.restoringFileNav ? Math.max(0, Number(opts.restoreScrollTop) || 0) : 0;
    const left = opts.restoringFileNav ? Math.max(0, Number(opts.restoreScrollLeft) || 0) : 0;
    if (opts.restoringFileNav || !opts.preResetScroll) {
      bodyEl.scrollTop = top;
      bodyEl.scrollLeft = left;
    }
    if (opts.restoringFileNav && (top > 0 || left > 0) && typeof requestAnimationFrame === "function") {
      requestAnimationFrame(() => {
        if (seqId === __S.fileSeq && bodyEl) {
          bodyEl.scrollTop = top;
          bodyEl.scrollLeft = left;
        }
      });
    }
  }
  function videoLimitNote(downloadable) {
    return downloadable
      ? tx("file.videoTooBig", "视频超过 100 MB，无法在线预览（可点右上角下载原件）。")
      : tx("file.videoDownloadAtHub", "视频超过 100 MB，请直接打开文件所在的 Hub 下载原件。");
  }
  async function readDownloadBlob(res, limitMessage) {
    if (+res.headers.get("Content-Length") > FILE_DL_MAX || +res.headers.get("X-File-Size") > FILE_DL_MAX) {
      await res.body?.cancel();
      throw new Error(limitMessage);
    }
    if (res.body === null) return new Blob([]);
    const reader = res.body.getReader();
    const chunks = [];
    let size = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        size += value.byteLength;
        if (size > FILE_DL_MAX) {
          await reader.cancel();
          throw new Error(limitMessage);
        }
        chunks.push(value);
      }
    } finally {
      reader.releaseLock();
    }
    return new Blob(chunks, { type: res.headers.get("Content-Type") || "" });
  }
  const fileDownloadRoute = cur => fileReadRoute(cur.reqPath, cur.machine, (cur.exact ? EXACT_QS : "") + "&download=1");
  async function downloadCurFile(cur) {
    if (!cur?.reqPath) return;
    const fileName = baseFileName(cur.path || cur.reqPath);
    let r;
    try { r = fileDownloadRoute(cur); } catch (err) { toast(err.message, "attn"); return; }
    const buffered = !!r.hub;
    const limitMessage = cur.kind === "video" ? videoLimitNote(false) : tx("file.dlTooBig", "文件超过 100 MB，无法通过网页直接下载");
    if ((buffered || cur.kind !== "video") && (cur.size > FILE_DL_MAX || cur.blob?.size > FILE_DL_MAX)) {
      toast(limitMessage, "attn");
      return;
    }
    if (buffered) {
      try {
        const res = await fetch(r.url, {
          headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {},
          credentials: r.hub ? "omit" : "same-origin",
        });
        const blob = await readDownloadBlob(res, limitMessage);
        if (!res.ok) {
          let e = {};
          try { e = JSON.parse(await blob.text()); } catch {}
          throw new Error(e.error || tx("file.dlFailed", "下载失败"));
        }
        triggerBlobDownload(blob, fileName);
      } catch (err) {
        toast(err.message || tx("file.dlFailed", "下载失败"), "attn");
      }
      return;
    }
    const a = document.createElement("a");
    a.href = r.url;
    a.download = fileName;
    a.style.display = "none";
    document.body.append(a);
    a.click();
    a.remove();
  }
  async function fetchFullTextForCopy(cur) {
    const r = fileDownloadRoute(cur);
    const res = await authFetch(r.url, {
      headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {},
      credentials: r.hub ? "omit" : "same-origin",
    }, !!r.hub);
    if (res.status === 401 && !r.hub) { showLogin(); throw new Error("unauthorized"); }
    if (!res.ok) {
      let e = {};
      try { e = await res.json(); } catch {}
      throw new Error(e.error || tx("file.fetchRawFailed", "拉取完整原文失败"));
    }
    const full = await res.text();
    cur.rawText = full;
    cur.truncated = false;
    return full;
  }
  function syncFileBar(prefix, { langLabel = "", isHtml = false, modeSeg = false, activeMode = "table", copyable = false, copyTitle = tx("file.copyAll", "复制全文"), downloadable = false, wideHref = "" }) {
    const lEl = $("#" + prefix + "-lang"), cWrap = $("#" + prefix + "-copy-wrap"), cBtn = $("#" + prefix + "-copy");
    const dlBtn = $("#" + prefix + "-dl"), wideBtn = prefix === "fv" ? $("#fv-wide") : null;
    const segEl = $("#" + prefix + "-mode-seg");
    const sbTag = prefix === "fv" ? $("#fv-sandbox-tag") : null;
    if (lEl) {
      lEl.hidden = !langLabel;
      lEl.textContent = langLabel;
      lEl.classList.toggle("is-html", !!isHtml);
    }
    if (sbTag) sbTag.hidden = !isHtml;
    if (prefix === "fv" && $("#fv-note")) {
      $("#fv-max").hidden = !(isHtml && copyable);
      $("#fv-note").hidden = $("#fv-max").hidden || !noteComposer();
    }
    if (segEl) {
      segEl.hidden = !modeSeg;
      if (modeSeg) {
        segEl.querySelectorAll("button").forEach((b) => {
          const m = b.dataset[prefix + "Mode"] || "";
          const on = m === activeMode;
          b.classList.toggle("on", on);
          b.setAttribute("aria-pressed", on ? "true" : "false");
        });
      }
    }
    if (dlBtn) dlBtn.hidden = !downloadable;
    if (cWrap) cWrap.hidden = !copyable;
    if (cBtn) {
      cBtn.title = copyTitle;
      cBtn.setAttribute("aria-label", copyTitle);
      cBtn.removeAttribute("data-copied");
    }
    if (wideBtn) {
      wideBtn.hidden = !wideHref;
      if (wideHref) {
        wideBtn.href = wideHref;
        const lbl = isHtml ? tx("file.openHtmlNewTab", "在新标签打开 HTML") : tx("file.openWide", "新标签宽屏阅读");
        wideBtn.title = lbl;
        wideBtn.setAttribute("aria-label", lbl);
      }
    }
  }
  function renderDelimitedStage(prefix, cur, body, cut) {
    const srcId = prefix + "-code-src";
    body.classList.remove("is-code", "is-html", "is-csv");
    if (cur.viewMode === "raw") {
      renderCodeBody(body, cur.reqPath, cur.rawText || "", cut, srcId, prefix === "rv");
      return;
    }
    body.classList.add("is-csv");
    const parsed = cur.csvParsed || (cur.csvParsed = parseDelimitedTable(cur.rawText || "", cur.csvDelimiter || ","));
    const totalRows = parsed.rows.length;
    const totalCols = parsed.colCount;
    const totalPages = Math.max(1, Math.ceil(totalRows / CSV_PAGE_SIZE));
    const page = Math.max(0, Math.min(totalPages - 1, cur.csvPage || 0));
    cur.csvPage = page;
    const start = page * CSV_PAGE_SIZE;
    const end = Math.min(totalRows, start + CSV_PAGE_SIZE);
    const slice = parsed.rows.slice(start, end);
    const kindTag = cur.csvDelimiter === "\t" ? "TSV" : "CSV";
    const moreSign = (parsed.capped || cur.truncated) ? "+" : "";
    const metaInfo = tx("file.csvMeta", "{kind} · {rows}{more} 行 · {cols} 列{range}{capped}", { kind: kindTag, rows: totalRows, more: moreSign, cols: totalCols, range: totalRows > CSV_PAGE_SIZE ? tx("file.csvRange", " · 显示第 {start}–{end} 行", { start: start + 1, end }) : "", capped: parsed.capped ? tx("file.csvCapped", "（已安全限行前 {max} 行）", { max: CSV_MAX_PARSE_ROWS }) : "" });
    const pagerHtml = totalPages > 1
      ? `<div class="csv-pager"><button type="button" data-csv-page="${page - 1}"${page <= 0 ? " disabled" : ""}>${esc(tx("file.prevPage", "上一页"))}</button><span>${esc(tx("file.pageOf", "第 {page} / {total} 页", { page: page + 1, total: totalPages }))}</span><button type="button" data-csv-page="${page + 1}"${page >= totalPages - 1 ? " disabled" : ""}>${esc(tx("file.nextPage", "下一页"))}</button></div>`
      : "";
    if (!totalCols) {
      body.innerHTML = `<div class="csv-stage"><div class="csv-meta-bar"><span class="csv-meta-info">${esc(metaInfo)}</span></div><div class="csv-empty">${esc(tx("file.csvEmpty", "表格为空"))}</div>${cut}</div>`;
      syncElVH(body.querySelector?.(".csv-stage"));
      return;
    }
    const thHtml = `<th class="csv-rn" scope="col">#</th>` + parsed.headers.map((h) => `<th scope="col" title="${esc(h)}">${esc(h)}</th>`).join("");
    const trHtml = slice.length
      ? slice.map((r, ri) => {
          const rn = start + ri + 1;
          const tds = r.map((cell) => {
            const val = cell ?? "";
            const trimmed = val.trim();
            const cls = !trimmed ? " is-empty" : (!val.includes("\n") && CSV_NUM_RE.test(trimmed) ? " is-num" : "");
            return `<td class="${cls.trim()}">${esc(val)}</td>`;
          }).join("");
          return `<tr><th class="csv-rn" scope="row">${rn}</th>${tds}</tr>`;
        }).join("")
      : `<tr><td colspan="${totalCols + 1}" class="csv-empty">${esc(tx("file.csvHeadersOnly", "仅有表头，暂无数据行"))}</td></tr>`;
    body.innerHTML = `<div class="csv-stage"><div class="csv-meta-bar"><span class="csv-meta-info" title="${esc(metaInfo)}">${esc(metaInfo)}</span>${pagerHtml}</div><div class="csv-wrap" tabindex="0" role="region" aria-label="${esc(tx("file.csvRegionAria", "{name} 表格预览", { name: baseFileName(cur.path || cur.reqPath) }))}"><table class="csv-table"><thead><tr>${thHtml}</tr></thead><tbody>${trHtml}</tbody></table></div>${cut}</div>`;
    syncElVH(body.querySelector?.(".csv-stage"));
  }
  function renderCodeBody(body, path, text, cut, srcId, wrapCard = false) {
    const lang = detectCodeLang(path, true);
    const norm = text.replace(/\r\n/g, "\n").replace(/\n$/, "");
    let lines = 1;
    for (let i = 0; i < norm.length && lines <= HL_MAX_LINES + 1; i++) if (norm.charCodeAt(i) === 10) lines++;
    let inner = "";
    if (lang && norm.length <= HL_MAX_BYTES && lines <= HL_MAX_LINES) {
      const nums = Array.from({ length: lines }, (_, i) => i + 1).join("\n");
      body.classList.add("is-code");
      inner = `<div class="fv-code"><div class="fv-ln" aria-hidden="true">${nums}</div><pre class="fv-pre"><code id="${srcId}">${highlightCode(norm, lang.id)}</code></pre></div>`;
    } else if (lang) {
      body.classList.add("is-code");
      inner = `<pre class="fv-pre fv-large" id="${srcId}">${esc(norm)}</pre>`;
    } else if (wrapCard) {
      body.classList.add("is-code");
      inner = `<pre class="fv-pre fv-large" id="${srcId}">${esc(text)}</pre>`;
    } else {
      inner = `<pre class="fv-pre" id="${srcId}">${esc(text)}</pre>`;
    }
    body.innerHTML = wrapCard ? `<div class="rv-code-card">${inner}</div>${cut}` : `${inner}${cut}`;
    return lang;
  }
  async function openFile(path, opts = {}) {
    const rawInput = String(path || "").trim();
    const exact = typeof opts.onlyMachine === "string";
    const candidates = opts.invalid ? [] : buildFileOpenCandidates(rawInput, exact ? {} : opts);
    const primaryPath = candidates[0] || rawInput;
    // cwd/rel context for the backend one-level subdir fallback (Worker
    // drawer clicks under a multi-repo workspace root).
    const relQS = exact ? EXACT_QS : fileRelQuerySuffix(fileRelContextFromOpts(opts));
    if (!opts.invalid && IMG_EXT.test(primaryPath)) { openLightbox([exact ? { path: primaryPath, machine: opts.onlyMachine, exact } : { path: primaryPath }], 0); return; }
    // dock: beside the chat, as a page the drawer goes back to.
    if (!opts.invalid && HTML_EXT.test(primaryPath) && !opts.dock && !opts.restoringFileNav) return openHtmlPage(path, opts);
    const body = $("#fv-body");
    if (!opts.invalid && __S.fvCur) {
      const sameCur = (__S.fvCur.path && __S.fvCur.path === primaryPath) || (__S.fvCur.reqPath && __S.fvCur.reqPath === primaryPath);
      if (sameCur) {
        if (opts.anchor && !opts.forceReload && __S.fvCur.kind === "text" && MD_EXT.test(__S.fvCur.path || __S.fvCur.reqPath || primaryPath) && body?.querySelector?.("#fv-code-src")) {
          showFilePane(opts);
          applyFileScroll(body, __S.fileSeq, opts);
          return;
        }
        if (opts.fromFileNav) {
          if (body) body.scrollTop = 0;
          return;
        }
      }
    }
    const prevEntry = opts.fromFileNav ? captureFileNavEntry() : null;
    if (opts.fromFileNav) {
      if (prevEntry) {
        __S.fileNavStack.push(prevEntry);
        if (__S.fileNavStack.length > FILE_NAV_MAX) __S.fileNavStack.shift();
        if (isDrawerHistorySyncEnabled()) pushDrawerHistoryDepth(totalDrawerReturnDepth());
      }
    } else if (!opts.restoringFileNav) {
      if (__S.fileNavStack.length && isDrawerHistorySyncEnabled() && !__S.drawerReturnStack.length && currentDrawerHistoryDepth() > 0) {
        __S.drawerHistoryGen++;
      }
      __S.fileNavStack = [];
    }
    const seq = ++__S.fileSeq;
    __S.fvCur = null;
    __S.fvLastReqPath = primaryPath;
    __S.fvLastMachine = exact ? opts.onlyMachine : opts.machine || "";
    body.classList.remove("is-code", "is-html", "is-csv");
    const initMachine = exact ? opts.onlyMachine : opts.machine || fileContextMachine() || "";
    const isHtml = HTML_EXT.test(primaryPath);
    const isVideo = VIDEO_EXT.test(primaryPath);
    const vExt = isVideo ? (cleanAttachName(primaryPath).split(".").pop() || "mp4").toUpperCase() : "";
    syncFileBar("fv", { isHtml, langLabel: isHtml ? "HTML" : vExt, wideHref: opts.invalid ? "" : (isHtml ? htmlFileURL(primaryPath, initMachine, relQS) : wideFileHash(primaryPath, initMachine, exact)) });
    $("#fv-name").textContent = cleanAttachName(primaryPath || rawInput);
    $("#fv-path").textContent = primaryPath || rawInput;
    $("#fv-path").title = primaryPath || rawInput;
    if (opts.invalid || !candidates.length) {
      showFilePane(opts);
      syncFileBar("fv", {});
      body.innerHTML = renderFileErrorHtml(tx("file.invalidPath", "无效或越界的文件路径，无法打开。"), rawInput, { allowNavBack: true });
      return;
    }
    body.innerHTML = `<p class="fv-note muted">${esc(tx("common.reading", "读取中…"))}</p>`;
    showFilePane(opts);
    const tries = exact ? [opts.onlyMachine] : fileTries(opts.machine !== undefined ? opts.machine : null);
    if (isVideo) {
      let hit = null;
      try {
        hit = await probeVideoFileCandidates(candidates, tries, relQS);
      } catch (e) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { allowNavBack: true }); return; }
      if (seq !== __S.fileSeq) return;
      if (!hit) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { allowNavBack: true }); return; }
      const vf = hit.file, usedPath = vf.resolvedPath || hit.reqPath;
      const where = (__S.state.machines || []).length > 1 || vf.machine ? machineName(vf.machine) + " · " : "";
      $("#fv-path").textContent = where + vf.path + (vf.size ? " · " + fmtSize(vf.size) : "");
      $("#fv-path").title = vf.path;
      __S.fvCur = { reqPath: usedPath, path: vf.path, machine: vf.machine || "", kind: "video", size: vf.size, rawText: "", truncated: false, exact };
      __S.fvLastReqPath = vf.path || usedPath;
      __S.fvLastMachine = vf.machine || "";
      syncFileBar("fv", { langLabel: vExt, downloadable: vf.downloadable, wideHref: wideFileHash(usedPath, vf.machine || "", exact) });
      if (vf.tooBig) {
        body.innerHTML = `<p class="fv-note">${esc(videoLimitNote(vf.downloadable))}</p>`;
        if (__S.view === "calico") syncActiveFileMarks($("#super-thread"), vf.path || usedPath);
        return;
      }
      body.innerHTML = `<div class="fv-video"><video class="att-video-el" controls playsinline webkit-playsinline preload="metadata" width="640" height="360" aria-label="${esc(tx("file.videoAria", "视频 {name}", { name: cleanAttachName(usedPath) }))}"></video></div>`;
      const vid = body.querySelector("video");
      if (vid) {
        syncElVH(vid);
        const showErr = () => {
          if (seq !== __S.fileSeq) return;
          body.innerHTML = `<p class="fv-note">${esc(tx("file.videoCantPlay", "这段视频暂时无法在浏览器直接播放（可点右上角下载原件）。"))}</p>`;
        };
        vid.addEventListener("error", showErr, { once: true });
        bindVideoSource(vid, usedPath, vf.machine || "", showErr, exact);
      }
      if (__S.view === "calico") syncActiveFileMarks($("#super-thread"), vf.path || usedPath);
      return;
    }
    if (isHtml) {
      let hit = null;
      try {
        hit = await fetchHtmlFileCandidates(candidates, tries, relQS);
      } catch (e) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { allowNavBack: true }); return; }
      if (seq !== __S.fileSeq) return;
      if (!hit) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { allowNavBack: true }); return; }
      const hf = hit.file, usedPath = hf.resolvedPath || hf.path || hit.reqPath;
      const where = (__S.state.machines || []).length > 1 || hf.machine ? machineName(hf.machine) + " · " : "";
      $("#fv-path").textContent = where + hf.path + " · " + fmtSize(hf.size);
      $("#fv-path").title = hf.path;
      const canDl = hf.size <= FILE_DL_MAX;
      __S.fvCur = { reqPath: usedPath, path: hf.path, machine: hf.machine || "", kind: "html", size: hf.size, rawText: hf.htmlText, truncated: false, exact };
      __S.fvLastReqPath = hf.path || usedPath;
      __S.fvLastMachine = hf.machine || "";
      syncFileBar("fv", { langLabel: "HTML", isHtml: true, copyable: true, copyTitle: tx("file.copyHtml", "复制 HTML 源码"), downloadable: canDl, wideHref: htmlFileURL(usedPath, hf.machine || "", exact ? EXACT_QS : "") });
      body.classList.add("is-html");
      body.innerHTML = `<iframe class="fv-html-sandbox" sandbox="${HTML_SANDBOX_ATTR}" referrerpolicy="no-referrer" title="${esc(baseFileName(hf.path))}"></iframe>`;
      const frame = body.querySelector("iframe");
      if (frame) {
        syncElVH(frame);
        const t = currentVisualTheme();
        if (frame.style) frame.style.colorScheme = t;
        frame.srcdoc = buildSandboxedCardSrcdoc(hf.htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
      }
      if (__S.view === "calico") syncActiveFileMarks($("#super-thread"), hf.path || usedPath);
      return;
    }
    let hit = null;
    try {
      hit = await findFileCandidates(candidates, tries, relQS);
    } catch (e) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { allowNavBack: true }); return; }
    if (seq !== __S.fileSeq) return;
    if (!hit) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { allowNavBack: true }); return; }
    const f = hit.file, usedPath = f.resolvedPath || f.path || hit.reqPath;
    const where = (__S.state.machines || []).length > 1 || f.machine ? machineName(f.machine) + " · " : "";
    $("#fv-path").textContent = where + f.path + " · " + fmtSize(f.size);
    $("#fv-path").title = f.path;
    if (__S.fileUrl) URL.revokeObjectURL(__S.fileUrl), __S.fileUrl = "";
    const canDl = f.size <= FILE_DL_MAX;
    const wHref = wideFileHash(usedPath, f.machine || "", exact);
    __S.fvCur = { reqPath: usedPath, path: f.path, machine: f.machine || "", kind: f.kind, size: f.size, blob: f.blob, rawText: "", truncated: false, exact };
    __S.fvLastReqPath = f.path || usedPath;
    __S.fvLastMachine = f.machine || "";
    if (f.kind === "image") {
      syncFileBar("fv", { downloadable: canDl, wideHref: wHref });
      const ext = usedPath.split(".").pop().toLowerCase();
      __S.fileUrl = URL.createObjectURL(new Blob([f.blob], { type: IMG_TYPE[ext] || "image/" + ext }));
      body.innerHTML = `<div class="fv-img"><img src="${__S.fileUrl}" alt=""></div>`;
      applyFileScroll(body, seq, opts);
      return;
    }
    if (f.kind !== "text") {
      syncFileBar("fv", { downloadable: canDl });
      body.innerHTML = `<p class="fv-note">${esc(tx("file.notText", "这个文件不是文本{tooBig}，没法在这里预览{canDl}。", { tooBig: f.size > 20 << 20 ? tx("file.tooBigClause", "，也太大了") : "", canDl: canDl ? tx("file.canDlClause", "（可点右上角下载原件）") : "" }))}</p>`;
      return;
    }
    const text = await f.blob.text();
    if (seq !== __S.fileSeq) return;
    const truncated = f.size > f.blob.size;
    __S.fvCur.rawText = text;
    __S.fvCur.truncated = truncated;
    const cut = truncated ? `<p class="fv-note muted">${esc(tx("file.truncatedPreview", "文件有 {size}，这里只预览前 1 MB（点右上角下载可获取完整原件）。", { size: fmtSize(f.size) }))}</p>` : "";
    __S.fvCur.cutHtml = cut;
    if (CSV_EXT.test(usedPath)) {
      const isTsv = TSV_EXT.test(usedPath);
      __S.fvCur.isCsv = true;
      __S.fvCur.csvDelimiter = isTsv ? "\t" : ",";
      __S.fvCur.viewMode = opts.restoreCsvMode === "raw" ? "raw" : "table";
      __S.fvCur.csvPage = opts.restoringFileNav ? Math.max(0, Number(opts.restoreCsvPage) || 0) : 0;
      __S.fvCur.csvParsed = null;
      syncFileBar("fv", { langLabel: isTsv ? "TSV" : "CSV", modeSeg: true, activeMode: __S.fvCur.viewMode, copyable: true, copyTitle: tx("file.copyFullRaw", "复制完整原文"), downloadable: canDl, wideHref: wHref });
      renderDelimitedStage("fv", __S.fvCur, body, cut);
      applyFileScroll(body, seq, opts);
      if (__S.view === "calico") syncActiveFileMarks($("#super-thread"), f.path || usedPath);
      return;
    }
    if (MD_EXT.test(usedPath)) {
      syncFileBar("fv", { langLabel: "Markdown", copyable: true, copyTitle: tx("file.copyMd", "复制 Markdown 源码"), downloadable: canDl, wideHref: wHref });
      if (!opts.restoringFileNav && !opts.anchor) { body.scrollTop = 0; body.scrollLeft = 0; }
      body.innerHTML = `<div class="msg assistant fv-md" id="fv-code-src">${md(text, { basePath: f.path || usedPath })}</div>${cut}`;
      hydrateRichContent(body);
      applyFileScroll(body, seq, { ...opts, preResetScroll: !opts.restoringFileNav && !opts.anchor });
      if (__S.view === "calico") syncActiveFileMarks($("#super-thread"), f.path || usedPath);
      return;
    }
    if (!opts.restoringFileNav && !opts.anchor) { body.scrollTop = 0; body.scrollLeft = 0; }
    const lang = renderCodeBody(body, usedPath, text, cut, "fv-code-src", false);
    syncFileBar("fv", { langLabel: lang ? lang.label : "", copyable: true, copyTitle: tx("file.copyAll", "复制全文"), downloadable: canDl, wideHref: wHref });
    applyFileScroll(body, seq, { ...opts, preResetScroll: !opts.restoringFileNav && !opts.anchor });
    if (__S.view === "calico") syncActiveFileMarks($("#super-thread"), f.path || usedPath);
  }
  async function openWideFile(rawQuery, restore = null) {
    const q = new URLSearchParams(String(rawQuery || "").replace(/^\?/, ""));
    const path = (q.get("path") || "").trim();
    const machineHint = (q.get("machine") || "").trim();
    const exact = q.get("exact") === "1", relQS = exact ? EXACT_QS : "";
    const body = $("#rv-body"), sc = $("#rv-scroller"), seq = ++__S.wideSeq;
    __S.rvCur = null;
    body.classList.remove("is-code", "is-html", "is-csv");
    syncFileBar("rv", {});
    if (!path) {
      $("#rv-name").textContent = tx("file.readerTitle", "文件阅读");
      $("#rv-path").textContent = "";
      document.title = tx("file.readerDocTitle", "文件阅读 · Calico");
      body.innerHTML = `<p class="fv-note muted">${esc(tx("file.missingPath", "缺少文件路径参数。"))}</p>`;
      return;
    }
    const candidates = buildFileOpenCandidates(path);
    const primaryPath = candidates[0] || path;
    const name = primaryPath.split("/").pop() || primaryPath;
    $("#rv-name").textContent = name;
    $("#rv-path").textContent = (machineHint ? machineName(machineHint) + " · " : "") + primaryPath;
    document.title = `${name} · Calico`;
    if (!candidates.length) {
      body.innerHTML = renderFileErrorHtml(tx("file.invalidPath", "无效或越界的文件路径，无法打开。"), path, { isWide: true });
      return;
    }
    body.innerHTML = `<p class="fv-note muted">${esc(tx("common.reading", "读取中…"))}</p>`;
    // A new tab can route before the linked hubs arrive. Never fall back to the local hub.
    const fileOnly = q.get("inline") === "1";
    if (fileOnly) {
      const linked = machineHint.includes("!");
      if (linked && !hubOf(machineHint)) await loadHubs();
      if (seq !== __S.wideSeq || __S.view !== "file") return;
      if (!exact || (linked && !hubOf(machineHint))) {
        body.textContent = tx("file.cantOpen", "打不开这个文件");
        return;
      }
      document.title = name;
    }
    const tries = exact ? [machineHint] : fileTries(machineHint || null);
    if (VIDEO_EXT.test(primaryPath)) {
      let hit = null;
      try {
        hit = await probeVideoFileCandidates(candidates, tries, relQS);
      } catch (e) { body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { isWide: true }); return; }
      if (seq !== __S.wideSeq || __S.view !== "file") return;
      if (!hit) { body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { isWide: true }); return; }
      const vf = hit.file, usedPath = vf.resolvedPath || hit.reqPath;
      const where = (__S.state.machines || []).length > 1 || vf.machine ? machineName(vf.machine) + " · " : "";
      $("#rv-path").textContent = where + vf.path + (vf.size ? " · " + fmtSize(vf.size) : "");
      const vExt = (cleanAttachName(usedPath).split(".").pop() || "mp4").toUpperCase();
      __S.rvCur = { reqPath: usedPath, path: vf.path, machine: vf.machine || "", kind: "video", size: vf.size, rawText: "", truncated: false, exact };
      syncFileBar("rv", { langLabel: vExt, downloadable: vf.downloadable });
      if (vf.tooBig) {
        body.innerHTML = `<p class="fv-note">${esc(videoLimitNote(vf.downloadable))}</p>`;
        return;
      }
      body.innerHTML = `<div class="rv-video"><video class="att-video-el" controls playsinline webkit-playsinline preload="metadata" width="640" height="360" aria-label="${esc(tx("file.videoAria", "视频 {name}", { name: cleanAttachName(usedPath) }))}"></video></div>`;
      const vid = body.querySelector("video");
      if (vid) {
        syncElVH(vid);
        const showErr = () => {
          if (seq !== __S.wideSeq || __S.view !== "file") return;
          body.innerHTML = `<p class="fv-note">${esc(tx("file.videoCantPlay", "这段视频暂时无法在浏览器直接播放（可点右上角下载原件）。"))}</p>`;
        };
        vid.addEventListener("error", showErr, { once: true });
        bindVideoSource(vid, usedPath, vf.machine || "", showErr, exact);
      }
      if (restore) restoreSimpleScroll(sc, restore); else sc.scrollTop = 0;
      return;
    }
    if (HTML_EXT.test(primaryPath)) {
      let hit = null;
      try {
        hit = await fetchHtmlFileCandidates(candidates, tries, relQS);
      } catch (e) { body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { isWide: true }); return; }
      if (seq !== __S.wideSeq || __S.view !== "file") return;
      if (!hit) { body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { isWide: true }); return; }
      const hf = hit.file, usedPath = hit.reqPath;
      const where = (__S.state.machines || []).length > 1 || hf.machine ? machineName(hf.machine) + " · " : "";
      $("#rv-path").textContent = where + hf.path + " · " + fmtSize(hf.size);
      const canDl = hf.size <= FILE_DL_MAX;
      __S.rvCur = { reqPath: usedPath, path: hf.path, machine: hf.machine || "", kind: "html", size: hf.size, rawText: hf.htmlText, truncated: false, exact };
      syncFileBar("rv", { langLabel: "HTML", isHtml: true, copyable: true, copyTitle: tx("file.copyHtml", "复制 HTML 源码"), downloadable: canDl });
      body.classList.add("is-html");
      body.innerHTML = `<iframe class="fv-html-sandbox" sandbox="${HTML_SANDBOX_ATTR}" referrerpolicy="no-referrer" title="${esc(name)}"></iframe>`;
      const frame = body.querySelector("iframe");
      if (frame) {
        syncElVH(frame);
        const t = currentVisualTheme();
        if (frame.style) frame.style.colorScheme = t;
        frame.srcdoc = buildSandboxedCardSrcdoc(hf.htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
      }
      return;
    }
    let hit = null;
    try {
      hit = await findFileCandidates(candidates, tries, relQS);
    } catch (e) { body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { isWide: true }); return; }
    if (seq !== __S.wideSeq || __S.view !== "file") return;
    if (!hit) { body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { isWide: true }); return; }
    const f = hit.file, usedPath = hit.reqPath;
    const where = (__S.state.machines || []).length > 1 || f.machine ? machineName(f.machine) + " · " : "";
    $("#rv-path").textContent = where + f.path + " · " + fmtSize(f.size);
    if (__S.wideFileUrl) URL.revokeObjectURL(__S.wideFileUrl), __S.wideFileUrl = "";
    const canDl = f.size <= FILE_DL_MAX && !(fileOnly && IMG_EXT.test(primaryPath));
    __S.rvCur = { reqPath: usedPath, path: f.path, machine: f.machine || "", kind: f.kind, size: f.size, blob: f.blob, rawText: "", truncated: false, exact };
    if (f.kind === "image") {
      syncFileBar("rv", { downloadable: canDl });
      const ext = usedPath.split(".").pop().toLowerCase();
      __S.wideFileUrl = URL.createObjectURL(new Blob([f.blob], { type: IMG_TYPE[ext] || "image/" + ext }));
      body.innerHTML = fileOnly
        ? `<img src="${__S.wideFileUrl}" alt="${esc(name)}">`
        : `<div class="rv-img"><img src="${__S.wideFileUrl}" alt="${esc(name)}" data-wide-img="${esc(usedPath)}"></div>`;
      if (restore) restoreSimpleScroll(sc, restore); else sc.scrollTop = 0;
      return;
    }
    if (f.kind !== "text") {
      syncFileBar("rv", { downloadable: canDl });
      body.innerHTML = `<p class="fv-note">${esc(tx("file.notText", "这个文件不是文本{tooBig}，没法在这里预览{canDl}。", { tooBig: f.size > 20 << 20 ? tx("file.tooBigClause", "，也太大了") : "", canDl: canDl ? tx("file.canDlClause", "（可点右上角下载原件）") : "" }))}</p>`;
      return;
    }
    const text = await f.blob.text();
    if (seq !== __S.wideSeq || __S.view !== "file") return;
    const truncated = f.size > f.blob.size;
    __S.rvCur.rawText = text;
    __S.rvCur.truncated = truncated;
    const cut = truncated ? `<p class="fv-note muted">${esc(canDl
      ? tx("file.truncatedView", "文件有 {size}，这里只显示前 1 MB（点右上角下载可获取完整原件）。", { size: fmtSize(f.size) })
      : tx("file.truncatedLimited", "文件有 {size}，这里只显示前 1 MB。", { size: fmtSize(f.size) }))}</p>` : "";
    __S.rvCur.cutHtml = cut;
    if (CSV_EXT.test(usedPath)) {
      const isTsv = TSV_EXT.test(usedPath);
      __S.rvCur.isCsv = true;
      __S.rvCur.csvDelimiter = isTsv ? "\t" : ",";
      __S.rvCur.viewMode = "table";
      __S.rvCur.csvPage = 0;
      __S.rvCur.csvParsed = null;
      syncFileBar("rv", { langLabel: isTsv ? "TSV" : "CSV", modeSeg: true, activeMode: "table", copyable: true, copyTitle: tx("file.copyFullRaw", "复制完整原文"), downloadable: canDl });
      renderDelimitedStage("rv", __S.rvCur, body, cut);
    } else if (MD_EXT.test(usedPath)) {
      syncFileBar("rv", { langLabel: "Markdown", copyable: true, copyTitle: tx("file.copyMd", "复制 Markdown 源码"), downloadable: canDl });
      const opts = fileOnly ? { basePath: usedPath, machine: machineHint, fileOnly, noCache: true } : { basePath: f.path || usedPath };
      body.innerHTML = `<article class="msg assistant rv-md" id="rv-code-src">${md(text, opts)}</article>${cut}`;
      hydrateRichContent(body);
    } else {
      const lang = renderCodeBody(body, usedPath, text, cut, "rv-code-src", true);
      syncFileBar("rv", { langLabel: lang ? lang.label : "", copyable: true, copyTitle: tx("file.copyAll", "复制全文"), downloadable: canDl });
    }
    if (restore) restoreSimpleScroll(sc, restore);
    else { markProgrammaticScroll(); sc.scrollTop = sc.scrollLeft = 0; }
  }
  $("#fv-dl")?.addEventListener("click", () => downloadCurFile(__S.fvCur));
  $("#rv-dl")?.addEventListener("click", () => downloadCurFile(__S.rvCur));
  $("#fv-wide")?.addEventListener("click", (ev) => {
    if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || ev.button !== 0) return;
    const btn = ev.currentTarget;
    const href = btn?.getAttribute?.("href") || "";
    if (!href) return;
    const isHtml = __S.fvCur ? __S.fvCur.kind === "html" : /(?:[?&])as=html(?:&|$)/.test(href);
    const curMachine = __S.fvCur?.machine || "";
    const isRemoteHub = !!hubOf(curMachine);
    const standalone = isStandaloneMode();
    ev.preventDefault();
    if (isHtml) {
      if ((standalone || isRemoteHub) && typeof __S.fvCur?.rawText === "string") {
        const opened = openSandboxedHtmlWindow(baseFileName(__S.fvCur.path || __S.fvCur.reqPath), __S.fvCur.rawText);
        if (!opened) {
          if (__S.fvCur.reqPath) {
            closeFilePane({ immediate: true });
            location.hash = wideFileHash(__S.fvCur.reqPath, curMachine, __S.fvCur.exact);
          } else {
            toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
          }
        }
        return;
      }
      if (isRemoteHub && __S.fvCur?.reqPath) {
        const win = window.open("", "_blank");
        if (win) { try { win.opener = null; } catch {} }
        openSandboxedHtmlRemote(__S.fvCur.reqPath, win);
        return;
      }
      const win = window.open(href, "_blank");
      if (win) {
        try { win.opener = null; } catch {}
        return;
      }
      if (typeof __S.fvCur?.rawText === "string" && __S.fvCur.reqPath) {
        closeFilePane({ immediate: true });
        location.hash = wideFileHash(__S.fvCur.reqPath, curMachine, __S.fvCur.exact);
      } else {
        toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
      }
      return;
    }
    if (standalone && href.startsWith("#/")) {
      closeFilePane({ immediate: true });
      location.hash = href;
      return;
    }
    const win = window.open(href, "_blank");
    if (win) {
      try { win.opener = null; } catch {}
      return;
    }
    if (href.startsWith("#/")) {
      closeFilePane({ immediate: true });
      location.hash = href;
    } else {
      toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
    }
  });
  function bindDelimitedControls(prefix, getCur, bodySel) {
    $("#" + prefix + "-mode-seg")?.addEventListener("click", (ev) => {
      const btn = ev.target.closest("button");
      const cur = getCur();
      if (!btn || !cur?.isCsv) return;
      const mode = btn.dataset[prefix + "Mode"] === "raw" ? "raw" : "table";
      if (cur.viewMode === mode) return;
      cur.viewMode = mode;
      const body = $(bodySel);
      const isTsv = cur.csvDelimiter === "\t";
      syncFileBar(prefix, {
        langLabel: isTsv ? "TSV" : "CSV",
        modeSeg: true,
        activeMode: mode,
        copyable: true,
        copyTitle: tx("file.copyFullRaw", "复制完整原文"),
        downloadable: cur.size <= FILE_DL_MAX,
        wideHref: prefix === "fv" ? wideFileHash(cur.reqPath, cur.machine || "", cur.exact) : "",
      });
      if (body) renderDelimitedStage(prefix, cur, body, cur.cutHtml || "");
    });
    $(bodySel)?.addEventListener("click", (ev) => {
      const pbtn = ev.target.closest("[data-csv-page]");
      const cur = getCur();
      if (!pbtn || !cur?.isCsv || cur.viewMode !== "table") return;
      const nextPage = parseInt(pbtn.dataset.csvPage, 10);
      if (Number.isNaN(nextPage) || nextPage < 0) return;
      cur.csvPage = nextPage;
      const body = $(bodySel);
      if (body) renderDelimitedStage(prefix, cur, body, cur.cutHtml || "");
    });
  }
  bindDelimitedControls("fv", () => __S.fvCur, "#fv-body");
  bindDelimitedControls("rv", () => __S.rvCur, "#rv-body");
  $("#rv-home")?.addEventListener("click", (ev) => {
    if (ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    if (__S.navCur > 0) {
      ev.preventDefault();
      goBack();
    }
  });
  $("#rv-body")?.addEventListener("click", (ev) => {
    const backBtn = ev.target.closest?.("[data-rv-nav-back]");
    if (!backBtn) return;
    ev.preventDefault();
    if (__S.navCur > 0) goBack();
  });
  const lbStage = $("#lb-stage"), lbImg = $("#lb-img"), lbSvg = $("#lb-svg");
  const lbName = $("#lb-name"), lbCount = $("#lb-count"), lbMeta = $("#lb-meta"), lbStatus = $("#lb-status");
  const lbZoomBtn = $("#lb-zoom"), lbZoomPct = $("#lb-zoom-pct"), lbOpenLink = $("#lb-open"), lbDlLink = $("#lb-dl");
  const lbPrevBtn = $("#lb-prev"), lbNextBtn = $("#lb-next"), lbCloseBtn = $("#lb-close");
  let lbItems = [], lbIdx = 0, lbShown = false, lbSeq = 0, lbTempUrl = "", lbCurMeta = null;
  let lbScale = 1, lbX = 0, lbY = 0, lbSavedScroll = null;

  function releaseLbTempUrl() {
    if (!lbTempUrl) return;
    const u = lbTempUrl;
    lbTempUrl = "";
    // Never revoke an ObjectURL currently shared with the `thumbs` cache.
    for (const v of thumbs.values()) if (v === u) return;
    if (lbTabProtected.has(u)) {
      setTimeout(() => { lbTabProtected.delete(u); URL.revokeObjectURL(u); }, 60000);
    } else {
      URL.revokeObjectURL(u);
    }
  }
  const cleanImgName = (raw, fallback = tx("lb.image", "图片")) => {
    const s = String(raw || "").split(/[?#]/)[0].replace(/\/+$/, "");
    const n = s.split("/").pop() || "";
    try { return decodeURIComponent(n) || fallback; } catch { return n || fallback; }
  };
  function updateLbMeta() {
    if (!lbMeta) return;
    const parts = [];
    if (lbCurMeta) {
      const multi = (__S.state.machines || []).length > 1;
      if (multi || lbCurMeta.machine) parts.push(machineName(lbCurMeta.machine));
      if (lbCurMeta.isSvg) parts.push("SVG");
      else if (lbCurMeta.width > 0 && lbCurMeta.height > 0) parts.push(`${lbCurMeta.width} × ${lbCurMeta.height}`);
      if (lbCurMeta.size > 0) parts.push(fmtSize(lbCurMeta.size));
    }
    lbMeta.textContent = parts.join(" · ");
  }
  // openable: whether url may open as a page of its own (a new tab), not only download.
  function setLbReady(ready, url = "", dlName = "", openable = true) {
    if (lbZoomBtn) {
      if (!ready && document.activeElement === lbZoomBtn) lbCloseBtn?.focus({ preventScroll: true });
      lbZoomBtn.disabled = !ready;
    }
    for (const a of [lbOpenLink, lbDlLink]) {
      if (!a) continue;
      if (ready && url && (openable || a !== lbOpenLink)) {
        a.href = url;
        a.removeAttribute("aria-disabled");
        a.tabIndex = 0;
      } else {
        a.href = "#";
        a.setAttribute("aria-disabled", "true");
        a.tabIndex = -1;
      }
    }
    if (lbDlLink) {
      if (ready && dlName) lbDlLink.setAttribute("download", dlName);
      else lbDlLink.removeAttribute("download");
    }
  }
  const lbActiveMedia = () => (lbSvg && !lbSvg.hidden ? lbSvg : lbImg);
  const lbHasMedia = () => !lbImg.hidden || !!(lbSvg && !lbSvg.hidden);
  function clampLbPan() {
    if (lbScale <= 1.005) { lbScale = 1; lbX = 0; lbY = 0; return; }
    const st = lbStage.getBoundingClientRect();
    const media = lbActiveMedia();
    const bw = media?.offsetWidth || 0, bh = media?.offsetHeight || 0;
    const maxX = Math.max(0, (bw * lbScale - st.width) / 2 + 24);
    const maxY = Math.max(0, (bh * lbScale - st.height) / 2 + 24);
    lbX = Math.min(maxX, Math.max(-maxX, lbX));
    lbY = Math.min(maxY, Math.max(-maxY, lbY));
  }
  function applyLbTransform(immediate = false) {
    clampLbPan();
    const zoomed = lbScale > 1.005;
    lightbox.classList.toggle("is-zoomed", zoomed);
    if (immediate) lightbox.classList.add("no-anim");
    const tf = zoomed ? `translate3d(${lbX.toFixed(1)}px, ${lbY.toFixed(1)}px, 0) scale(${lbScale.toFixed(3)})` : "";
    if (lbImg) lbImg.style.transform = lbImg.hidden ? "" : tf;
    if (lbSvg) lbSvg.style.transform = lbSvg.hidden ? "" : tf;
    if (immediate) requestAnimationFrame(() => lightbox.classList.remove("no-anim"));
    if (lbZoomBtn) {
      lbZoomBtn.classList.toggle("zoomed", zoomed);
      lbZoomBtn.setAttribute("aria-pressed", String(zoomed));
      const label = zoomed ? tx("lb.zoomOut", "缩回适屏 (1x)") : tx("lb.zoomIn", "放大查看细节");
      lbZoomBtn.title = label;
      lbZoomBtn.setAttribute("aria-label", label);
    }
    if (lbZoomPct) {
      lbZoomPct.textContent = !zoomed ? "1x" : (Math.abs(lbScale - Math.round(lbScale)) < 0.06 ? `${Math.round(lbScale)}x` : `${lbScale.toFixed(1)}x`);
    }
  }
  function targetLbZoomScale() {
    if (lbSvg && !lbSvg.hidden) return 2;
    const bw = lbImg.offsetWidth || 0, nw = lbImg.naturalWidth || 0;
    if (bw > 0 && nw > 0 && !lbImg.classList.contains("is-svg")) {
      const ratio = nw / bw;
      if (narrow()) return Math.max(2, Math.min(ratio > 1.2 ? ratio : 2.4, 3));
      return ratio >= 1.35 ? Math.min(ratio, 4) : 2;
    }
    return 2;
  }
  function zoomLbTo(nextScale, clientX, clientY, immediate = false) {
    const clamped = Math.min(6, Math.max(1, nextScale));
    if (clamped <= 1.005) {
      lbScale = 1; lbX = 0; lbY = 0;
      applyLbTransform(immediate);
      return;
    }
    if (typeof clientX === "number" && typeof clientY === "number") {
      const r = lbStage.getBoundingClientRect();
      const ox = clientX - (r.left + r.width / 2);
      const oy = clientY - (r.top + r.height / 2);
      const factor = clamped / lbScale;
      lbX = ox - (ox - lbX) * factor;
      lbY = oy - (oy - lbY) * factor;
    }
    lbScale = clamped;
    applyLbTransform(immediate);
  }
  function toggleLbZoom(clientX, clientY) {
    if (!lbHasMedia() || lbZoomBtn?.disabled) return;
    if (lbScale > 1.005) zoomLbTo(1);
    else zoomLbTo(targetLbZoomScale(), clientX, clientY);
  }
  const STREAM_GALLERY_ROOT_SEL = "#super-thread, #wd-thread, #thread, #x-thread";
  const GALLERY_MEDIA_SEL = '.thumb[data-img], .md-img-btn[data-img-url], .gal-hidden-item, a.fpath[data-path], .reply-output[data-rv-kind="image-file"], img';
  const galleryItemKey = (it) => it?.exact ? JSON.stringify([it.machine, it.path]) : (it?.path ? "p:" + it.path : (it?.url ? "u:" + it.url : ""));
  const isSameOrDescendant = (ancestor, node) => {
    if (!ancestor || !node) return false;
    if (ancestor === node) return true;
    if (typeof ancestor.contains === "function") return ancestor.contains(node);
    let cur = node.parentElement || node.parentNode;
    while (cur) {
      if (cur === ancestor) return true;
      cur = cur.parentElement || cur.parentNode;
    }
    return false;
  };
  function extractGalleryMediaEl(el) {
    if (!el || el.closest?.(".file-gallery[hidden], .md-gallery[hidden]")) return null;
    // Reply previews release their thumbnail URL after decoding. Use the original on its own machine.
    if (el.dataset?.outputMachine !== undefined) {
      const path = el.dataset.outputPath || el.dataset.path;
      if (!IMG_EXT.test(path)) return null;
      const item = { path, machine: el.dataset.outputMachine, exact: true, alt: el.dataset.imgAlt ?? el.getAttribute("aria-label") ?? "" };
      return { item, key: galleryItemKey(item), isLink: !el.dataset.outputPath };
    }
    if ((el.classList?.contains("thumb") || el.classList?.contains("gal-hidden-item")) && el.dataset?.img) {
      return { item: { path: el.dataset.img, alt: el.dataset.imgAlt || "" }, key: "p:" + el.dataset.img, isLink: false };
    }
    if ((el.classList?.contains("md-img-btn") || el.classList?.contains("gal-hidden-item")) && el.dataset?.imgUrl) {
      return { item: { url: el.dataset.imgUrl, alt: el.dataset.imgAlt || "" }, key: "u:" + el.dataset.imgUrl, isLink: false };
    }
    if (el.matches?.("a.fpath[data-path]")) {
      const p = el.dataset?.path || "";
      if (IMG_EXT.test(p)) return { item: { path: p, alt: "" }, key: "p:" + p, isLink: true };
      return null;
    }
    if (el.tagName === "IMG" && !el.closest?.(".thumb, .md-img-btn, .reply-output, .avatar, .hello, a[href], [data-draft-img]")) {
      const u = el.currentSrc || el.getAttribute?.("src") || "";
      if (u) return { item: { url: u, alt: el.getAttribute?.("alt") || "" }, key: "u:" + u, isLink: false };
    }
    return null;
  }
  function collectScopeMediaInto(scope, items, triggerEl, state) {
    if (!scope) return;
    const nodes = [];
    if (scope.matches?.(GALLERY_MEDIA_SEL)) nodes.push(scope);
    for (const n of scope.querySelectorAll?.(GALLERY_MEDIA_SEL) || []) nodes.push(n);
    if (!nodes.length) return;
    const raw = [];
    const visualKeys = new Set();
    for (const el of nodes) {
      const parsed = extractGalleryMediaEl(el);
      if (!parsed || !parsed.key) continue;
      raw.push({ el, ...parsed });
      if (!parsed.isLink) visualKeys.add(parsed.key);
    }
    if (!raw.length) return;
    const seen = new Map();
    let deferredTriggerKey = "";
    for (const entry of raw) {
      const { el, item, key, isLink } = entry;
      const hitTrigger = isSameOrDescendant(el, triggerEl);
      if (isLink && visualKeys.has(key)) {
        if (hitTrigger && state.matchedIdx < 0) {
          if (seen.has(key)) state.matchedIdx = seen.get(key);
          else deferredTriggerKey = key;
        }
        continue;
      }
      if (seen.has(key)) {
        const existingIdx = seen.get(key);
        if (!items[existingIdx].alt && item.alt) items[existingIdx].alt = item.alt;
        if (hitTrigger && state.matchedIdx < 0) state.matchedIdx = existingIdx;
        continue;
      }
      const slotIdx = items.length;
      seen.set(key, slotIdx);
      items.push(item);
      if (state.matchedIdx < 0 && (hitTrigger || (deferredTriggerKey && deferredTriggerKey === key))) {
        state.matchedIdx = slotIdx;
      }
    }
  }
  function collectGallery(triggerEl, fallbackItem) {
    const npFilesList = triggerEl?.closest?.("#np-files-list");
    if (npFilesList) {
      const fp = triggerEl.dataset?.npFile || fallbackItem?.path || "";
      return collectNotebookImageGallery(fp, npFilesList);
    }
    const streamRoot = triggerEl?.closest?.(STREAM_GALLERY_ROOT_SEL);
    if (streamRoot) {
      const items = [];
      const state = { matchedIdx: -1 };
      for (const unit of streamRoot.children || []) {
        collectScopeMediaInto(unit, items, triggerEl, state);
      }
      let index = state.matchedIdx;
      if (index < 0 && fallbackItem) {
        const wantKey = galleryItemKey(fallbackItem);
        index = wantKey ? items.findIndex((it) => galleryItemKey(it) === wantKey) : -1;
        if (index < 0) {
          items.push(fallbackItem);
          index = items.length - 1;
        }
      }
      return { items, index: Math.max(0, index) };
    }
    const gal = triggerEl?.closest?.(".file-gallery, .md-gallery");
    if (gal) {
      const items = [];
      const state = { matchedIdx: -1 };
      const seen = new Map();
      for (const el of gal.querySelectorAll?.(".gal-tile, .gal-hidden-item") || []) {
        const item = extractGalleryMediaEl(el)?.item;
        const key = galleryItemKey(item);
        if (!key) continue;
        const hitTrigger = isSameOrDescendant(el, triggerEl);
        if (seen.has(key)) {
          if (hitTrigger && state.matchedIdx < 0) state.matchedIdx = seen.get(key);
          continue;
        }
        const slotIdx = items.length;
        seen.set(key, slotIdx);
        items.push(item);
        if (hitTrigger && state.matchedIdx < 0) state.matchedIdx = slotIdx;
      }
      let index = state.matchedIdx;
      if (index < 0 && fallbackItem) {
        const wantKey = galleryItemKey(fallbackItem);
        index = wantKey ? items.findIndex((it) => galleryItemKey(it) === wantKey) : -1;
        if (index < 0) { items.push(fallbackItem); index = items.length - 1; }
      }
      return { items, index: Math.max(0, index) };
    }
    const scope = triggerEl?.closest?.(".rv-md") || triggerEl?.closest?.(".fv-md") || triggerEl?.closest?.(".mem-body") || triggerEl?.closest?.(".mine") || triggerEl?.closest?.(".mine-group") || triggerEl?.closest?.(".msg") || triggerEl?.closest?.(".thumbs");
    if (!scope) return { items: [fallbackItem], index: 0 };
    const items = [];
    const state = { matchedIdx: -1 };
    collectScopeMediaInto(scope, items, triggerEl, state);
    let index = state.matchedIdx;
    if (index < 0 && fallbackItem) {
      const wantKey = galleryItemKey(fallbackItem);
      index = wantKey ? items.findIndex((it) => galleryItemKey(it) === wantKey) : -1;
      if (index < 0) { items.push(fallbackItem); index = items.length - 1; }
    }
    return { items, index: Math.max(0, index) };
  }
  async function showLbSlide(idx) {
    if (!lbItems.length) return;
    if (!Number.isInteger(idx) || idx < 0 || idx >= lbItems.length) return;
    if (lbShown && idx === lbIdx) return;
    lbIdx = idx;
    lbShown = true;
    const item = lbItems[lbIdx], seq = ++lbSeq;
    releaseLbTempUrl();
    lbScale = 1; lbX = 0; lbY = 0;
    applyLbTransform(true);
    const multi = lbItems.length > 1;
    const atStart = lbIdx <= 0;
    const atEnd = lbIdx >= lbItems.length - 1;
    lbPrevBtn.hidden = !multi;
    lbNextBtn.hidden = !multi;
    lbPrevBtn.disabled = !multi || atStart;
    lbNextBtn.disabled = !multi || atEnd;
    lbCount.hidden = !multi;
    if (multi) lbCount.textContent = `${lbIdx + 1} / ${lbItems.length}`;

    const name = item.title || cleanImgName(item.path || item.url, item.alt || tx("lb.image", "图片"));
    lbName.textContent = item.title || (item.alt && !item.path ? item.alt : name);
    lbCurMeta = null;
    updateLbMeta();
    setLbReady(false);
    if (lbSvg) {
      lbSvg.hidden = true;
      lbSvg.innerHTML = "";
      lbSvg.style.transform = "";
    }

    // 0. Inline SVG diagram (e.g. Mermaid / safe SVG fullscreen inspection)
    const clearLbPreview = () => {
      lbImg.classList.remove("is-preview");
      lbImg.style.removeProperty("--lb-nat-w");
      lbImg.style.removeProperty("--lb-ar");
    };
    if ((item.svgNode || item.svgHtml) && lbSvg) {
      clearLbPreview();
      lbImg.hidden = true;
      lbImg.removeAttribute("src");
      lbStatus.hidden = true;
      lbSvg.classList.toggle("is-light-canvas", !!item.lightCanvas);
      if (item.svgNode && typeof document.importNode === "function") {
        lbSvg.replaceChildren(document.importNode(item.svgNode, true));
      } else {
        lbSvg.innerHTML = item.svgHtml;
      }
      const mountedSvg = lbSvg.querySelector?.("svg");
      if (mountedSvg) {
        const natW = parseFloat(mountedSvg.dataset?.rvNatW || "0");
        const minW = parseFloat(mountedSvg.dataset?.rvMinW || "0");
        const maxW = parseFloat(mountedSvg.dataset?.rvMaxW || "0");
        mountedSvg.removeAttribute("height");
        mountedSvg.removeAttribute("width");
        if (mountedSvg.style) {
          if (natW > 0) {
            const capW = Math.max(Math.ceil(maxW > 0 ? maxW : natW), Math.ceil(minW));
            mountedSvg.style.setProperty?.("--rv-vb-w", capW + "px");
            mountedSvg.style.setProperty?.("--rv-min-w", (minW > 0 ? Math.ceil(minW) : 0) + "px");
            mountedSvg.style.width = minW > 0 ? `clamp(${Math.ceil(minW)}px, 100%, ${capW}px)` : `min(100%, ${capW}px)`;
            mountedSvg.style.maxWidth = "none";
          } else {
            mountedSvg.style.width = "100%";
            mountedSvg.style.maxWidth = "100%";
          }
          mountedSvg.style.height = "auto";
        }
      }
      lbSvg.hidden = false;
      lbSvg.classList.toggle("is-scrollable", (lbSvg.scrollWidth || 0) - (lbSvg.clientWidth || 0) > 2);
      const svgRaw = item.svgHtml || (item.svgNode ? item.svgNode.outerHTML : "");
      lbCurMeta = { isSvg: true, width: 0, height: 0, size: svgRaw.length };
      updateLbMeta();
      const svgFile = serializeSvgForExport(svgRaw);
      let blobUrl = "";
      try {
        blobUrl = URL.createObjectURL(new Blob([svgFile], { type: "image/svg+xml;charset=utf-8" }));
        lbTempUrl = blobUrl;
      } catch {}
      setLbReady(true, blobUrl, item.dlName || "diagram.svg");
      return;
    }

    const isSvg = /\.svg(?:$|[?#])/i.test(item.path || item.url || "") || item.blob?.type === "image/svg+xml";
    lbImg.classList.toggle("is-svg", isSvg);
    lbImg.alt = item.alt || name;

    const showErr = (msg) => {
      if (seq !== lbSeq) return;
      clearLbPreview();
      lbImg.hidden = true;
      lbImg.removeAttribute("src");
      lbStatus.className = "lb-status";
      lbStatus.textContent = msg;
      lbStatus.hidden = false;
      setLbReady(false);
    };
    const showUrl = (u, meta) => {
      if (seq !== lbSeq) return;
      lbCurMeta = { ...meta, isSvg, width: 0, height: 0 };
      updateLbMeta();
      lbImg.onload = () => {
        if (seq !== lbSeq) return;
        clearLbPreview();
        lbStatus.hidden = true;
        lbImg.hidden = false;
        if (lbCurMeta) {
          lbCurMeta.width = lbImg.naturalWidth || 0;
          lbCurMeta.height = lbImg.naturalHeight || 0;
          updateLbMeta();
        }
        setLbReady(true, u, name, !item.blob);
      };
      lbImg.onerror = () => showErr(tx("lb.loadErr", "这张图片加载失败了。"));
      lbImg.src = u;
    };

    // 0b. A draft's local bytes (openDraftImages): no fetch, a URL of the lightbox's own (lbTempUrl), which goes
    //     with the slide. Shown only as an image: a page of the page's origin would run what an SVG carries.
    if (item.blob) {
      clearLbPreview();
      lbImg.hidden = true;
      lbStatus.hidden = true;
      lbTempUrl = URL.createObjectURL(item.blob);
      showUrl(lbTempUrl, { size: item.blob.size || 0 });
      return;
    }

    // 1. Direct remote/static URL (e.g. Markdown ![alt](https://...))
    if (!item.path && item.url) {
      clearLbPreview();
      lbImg.hidden = true;
      lbStatus.className = "lb-status loading";
      lbStatus.textContent = tx("lb.loading", "加载图片中…");
      lbStatus.hidden = false;
      showUrl(item.url, {});
      return;
    }

    // 2. Cached in `thumbs`: instant display. If it is already full resolution,
    //    zero refetch; if it was served as a downscaled thumbnail, preview it
    //    immediately while upgrading to the crisp full-resolution original.
    //    The cache is keyed by path only, so exact (onlyMachine) items bypass it.
    const cached = !item.exact && thumbs.get(item.path);
    const cachedMeta = cached ? (thumbMeta.get(item.path) || {}) : null;
    if (cached && !cachedMeta?.isThumb) {
      clearLbPreview();
      lbStatus.hidden = true;
      showUrl(cached, { size: cachedMeta.size || 0, machine: cachedMeta.machine ?? fileContextMachine() ?? "" });
      return;
    }

    // 3. Cross-machine fetch via `findFile` (hub / node / remote hub Bearer).
    const tries = item.exact ? [item.machine || ""] : cachedMeta?.machine ? fileTries(cachedMeta.machine) : fileTries();
    if (cached && cachedMeta?.isThumb) {
      const dim = (cachedMeta.origW > 0 && cachedMeta.origH > 0)
        ? { w: cachedMeta.origW, h: cachedMeta.origH }
        : thumbDims.get(item.path);
      if (dim?.w > 0 && dim?.h > 0) {
        lbImg.style.setProperty("--lb-nat-w", `${dim.w}px`);
        lbImg.style.setProperty("--lb-ar", (dim.w / dim.h).toFixed(6));
        lbImg.classList.add("is-preview");
      } else {
        clearLbPreview();
      }
      lbStatus.hidden = true;
      lbImg.hidden = false;
      lbCurMeta = {
        size: cachedMeta.size || 0,
        machine: cachedMeta.machine ?? fileContextMachine() ?? "",
        isSvg,
        width: cachedMeta.origW || 0,
        height: cachedMeta.origH || 0,
      };
      updateLbMeta();
      lbImg.onload = null;
      lbImg.onerror = null;
      lbImg.src = cached;
    } else {
      clearLbPreview();
      lbImg.hidden = true;
      lbImg.removeAttribute("src");
      lbStatus.className = "lb-status loading";
      lbStatus.textContent = tx("lb.readingOrig", "读取原图中…");
      lbStatus.hidden = false;
    }
    let f = null;
    try {
      f = await findFile(item.path, tries, item.exact ? EXACT_QS : "");
    } catch (err) {
      if (cached && cachedMeta?.isThumb) {
        if (seq === lbSeq) setLbReady(true, cached, name);
        return;
      }
      showErr(err.message || tx("lb.cantOpen", "打不开这张图片。"));
      return;
    }
    if (seq !== lbSeq) return;
    if (!f) {
      if (cached && cachedMeta?.isThumb) {
        setLbReady(true, cached, name);
        return;
      }
      showErr(tries.length > 1 ? tx("lb.notFoundMany", "在各台电脑上都没找到这张图片。") : tx("lb.notFoundOne", "在这台电脑上都没找到这张图片。"));
      return;
    }
    if (f.kind !== "image") {
      showErr(f.size > 20 << 20 ? tx("lb.tooBig", "这张图片有 {size}（超过 20 MB），没法直接预览。", { size: fmtSize(f.size) }) : tx("lb.unsupportedFmt", "这个文件不是受支持的图片格式。"));
      return;
    }
    const blobUrl = URL.createObjectURL(new Blob([f.blob], { type: imgMime(item.path) }));
    clearFileGalleryImgFailed(item.path);
    // Keep downscaled chat thumbnails compact in `thumbs`; hold the full-res
    // lightbox blob in `lbTempUrl` so closing the lightbox releases memory.
    if (!item.exact && !cachedMeta?.isThumb && document.querySelector(`.thumb[data-img="${CSS.escape(item.path)}"]`)) {
      thumbs.delete(item.path);
      thumbs.set(item.path, blobUrl);
      thumbMeta.set(item.path, { size: f.size, machine: f.machine, path: f.path, isThumb: false });
      for (const el of document.querySelectorAll(".thumb[data-img] img")) {
        if (el.parentElement.dataset.img === item.path) {
          applyThumbSrc(el, blobUrl, item.path);
          el.parentElement.classList.remove("broken");
        }
      }
      evictThumbsLRU();
    } else {
      lbTempUrl = blobUrl;
    }
    showUrl(blobUrl, { size: f.size, machine: f.machine });
  }
  const ptrs = new Map();
  let gesture = null;
  function openLightbox(items, index = 0) {
    if (!lightbox || !items?.length) return;
    ptrs.clear();
    gesture = null;
    lightbox.classList.remove("is-dragging");
    const sc = viewScroller(__S.view);
    lbSavedScroll = sc ? { sc, top: sc.scrollTop } : null;
    lbItems = items;
    lbShown = false;
    const clamped = Math.max(0, Math.min(items.length - 1, Number.isFinite(index) ? Math.trunc(index) : 0));
    lightbox.removeAttribute("data-closing");
    if (!lightbox.open) {
      markProgrammaticScroll(150);
      lightbox.showModal();
      if (lbSavedScroll?.sc && lbSavedScroll.sc.scrollTop !== lbSavedScroll.top) {
        lbSavedScroll.sc.scrollTop = lbSavedScroll.top;
      }
    }
    showLbSlide(clamped);
  }
  function openLightboxFromTrigger(triggerEl, fallbackItem) {
    const { items, index } = collectGallery(triggerEl, fallbackItem || extractGalleryMediaEl(triggerEl)?.item);
    openLightbox(items, index);
  }
  async function closeLightbox() {
    if (!lightbox?.open || lightbox.hasAttribute("data-closing")) return;
    markProgrammaticScroll(180);
    if (!supportsTopLayerExit()) {
      lightbox.setAttribute("data-closing", "");
      const anims = lightbox.getAnimations({ subtree: true });
      if (anims.length) {
        await Promise.race([
          Promise.allSettled(anims.map((a) => a.finished)),
          new Promise((r) => setTimeout(r, 240)),
        ]);
      }
      if (!lightbox.hasAttribute("data-closing")) return;
      lightbox.removeAttribute("data-closing");
    }
    if (lightbox.open) lightbox.close();
  }
  if (lightbox) {
    // Fallback for browsers without native <dialog closedby="any"> support.
    if (!("closedBy" in HTMLDialogElement.prototype)) {
      lightbox.addEventListener("click", (ev) => {
        if (ev.target !== lightbox) return;
        const r = lightbox.getBoundingClientRect();
        const inside = r.top <= ev.clientY && ev.clientY <= r.top + r.height && r.left <= ev.clientX && ev.clientX <= r.left + r.width;
        if (!inside) closeLightbox();
      });
    }
    lightbox.addEventListener("cancel", (ev) => {
      markProgrammaticScroll(180);
      if (!supportsTopLayerExit()) {
        ev.preventDefault();
        closeLightbox();
      }
    });
    lightbox.addEventListener("close", () => {
      ptrs.clear();
      gesture = null;
      lightbox.returnValue = "";
      lightbox.removeAttribute("data-closing");
      lightbox.classList.remove("is-zoomed", "is-dragging", "no-anim");
      if (lbSvg) { lbSvg.hidden = true; lbSvg.classList.remove("is-light-canvas"); lbSvg.innerHTML = ""; lbSvg.style.transform = ""; }
      lbShown = false;
      lbSeq++;
      lbItems = []; // nor a draft's bytes past it
      releaseLbTempUrl();
      lbImg.onload = lbImg.onerror = null;
      lbImg.classList.remove("is-preview");
      lbImg.style.removeProperty("--lb-nat-w");
      lbImg.style.removeProperty("--lb-ar");
      lbImg.removeAttribute("src");
      lbImg.style.transform = "";
      lbImg.hidden = true;
      lbStatus.hidden = true;
      if (lbPrevBtn) lbPrevBtn.disabled = true;
      if (lbNextBtn) lbNextBtn.disabled = true;
      lbScale = 1; lbX = 0; lbY = 0;
      if (lbSavedScroll?.sc && lbSavedScroll.sc.scrollTop !== lbSavedScroll.top) {
        markProgrammaticScroll(120);
        lbSavedScroll.sc.scrollTop = lbSavedScroll.top;
      }
      lbSavedScroll = null;
    });
    lbCloseBtn?.addEventListener("click", () => closeLightbox());
    lbZoomBtn?.addEventListener("click", () => toggleLbZoom());
    lbOpenLink?.addEventListener("click", (ev) => {
      if (lbOpenLink.getAttribute("aria-disabled") === "true") { ev.preventDefault(); return; }
      if (lbTempUrl && lbOpenLink.href === lbTempUrl) lbTabProtected.add(lbTempUrl);
    });
    lbDlLink?.addEventListener("click", (ev) => {
      if (lbDlLink.getAttribute("aria-disabled") === "true") ev.preventDefault();
    });
    lbPrevBtn?.addEventListener("click", () => { if (!lbPrevBtn.disabled && lbIdx > 0) showLbSlide(lbIdx - 1); });
    lbNextBtn?.addEventListener("click", () => { if (!lbNextBtn.disabled && lbIdx < lbItems.length - 1) showLbSlide(lbIdx + 1); });
    document.addEventListener("keydown", (ev) => {
      if (!lightbox.open || lightbox.hasAttribute("data-closing") || ev.metaKey || ev.ctrlKey || ev.altKey) return;
      if (ev.key === "ArrowLeft" && lbItems.length > 1) { ev.preventDefault(); if (lbIdx > 0) showLbSlide(lbIdx - 1); }
      else if (ev.key === "ArrowRight" && lbItems.length > 1) { ev.preventDefault(); if (lbIdx < lbItems.length - 1) showLbSlide(lbIdx + 1); }
      else if (ev.key === "+" || ev.key === "=") { ev.preventDefault(); if (lbHasMedia()) zoomLbTo(lbScale * 1.35); }
      else if (ev.key === "-") { ev.preventDefault(); if (lbHasMedia()) zoomLbTo(lbScale / 1.35); }
      else if (ev.key === "0") { ev.preventDefault(); zoomLbTo(1); }
    });
    lightbox.addEventListener("wheel", (ev) => {
      if (!lbHasMedia() || lbZoomBtn?.disabled) return;
      ev.preventDefault();
      const factor = Math.exp(-ev.deltaY * 0.0022);
      zoomLbTo(lbScale * factor, ev.clientX, ev.clientY, true);
    }, { passive: false });

    // Pointer gestures on stage: backdrop light-dismiss, click-to-zoom, 1-finger pan, 2-finger pinch & 1x swipe.
    const hitLbMedia = (target) => !!(target && (target === lbImg || (lbSvg && !lbSvg.hidden && (target === lbSvg || lbSvg.contains(target)))));
    lbStage.addEventListener("pointerdown", (ev) => {
      if (!lightbox.open || lightbox.hasAttribute("data-closing")) return;
      if (ev.button !== 0 && ev.pointerType === "mouse") return;
      ptrs.set(ev.pointerId, { x: ev.clientX, y: ev.clientY });
      if (ptrs.size === 2) {
        if (gesture?.swiping && lbScale <= 1.005 && lbHasMedia()) {
          const media = lbActiveMedia();
          if (media) media.style.transform = "";
        }
        const [a, b] = [...ptrs.values()];
        gesture = {
          kind: "pinch", moved: true,
          dist: Math.hypot(b.x - a.x, b.y - a.y) || 1,
          scale0: lbScale,
        };
        lightbox.classList.add("is-dragging");
        return;
      }
      if (ptrs.size > 2) return;
      gesture = {
        kind: "single", pointerId: ev.pointerId,
        startX: ev.clientX, startY: ev.clientY,
        panX0: lbX, panY0: lbY,
        target: ev.target, moved: false,
      };
      if (lbScale > 1.005 && hitLbMedia(ev.target)) {
        try { lbStage.setPointerCapture(ev.pointerId); } catch {}
      }
    });
    lbStage.addEventListener("pointermove", (ev) => {
      if (!ptrs.has(ev.pointerId)) return;
      ptrs.set(ev.pointerId, { x: ev.clientX, y: ev.clientY });
      if (ptrs.size === 2 && gesture?.kind === "pinch" && lbHasMedia()) {
        const [a, b] = [...ptrs.values()];
        const dist = Math.hypot(b.x - a.x, b.y - a.y) || 1;
        const midX = (a.x + b.x) / 2, midY = (a.y + b.y) / 2;
        zoomLbTo(gesture.scale0 * (dist / gesture.dist), midX, midY, true);
        return;
      }
      if (!gesture || gesture.kind !== "single" || gesture.pointerId !== ev.pointerId) return;
      const dx = ev.clientX - gesture.startX, dy = ev.clientY - gesture.startY;
      if (!gesture.moved && Math.hypot(dx, dy) > 5) {
        gesture.moved = true;
        if (lbScale > 1.005) {
          lightbox.classList.add("is-dragging");
        } else if (lbItems.length > 1 && Math.abs(dx) > Math.abs(dy)) {
          gesture.swiping = true;
          lightbox.classList.add("is-dragging");
          try { lbStage.setPointerCapture(ev.pointerId); } catch {}
        }
      }
      if (gesture.moved && lbScale > 1.005) {
        lbX = gesture.panX0 + dx;
        lbY = gesture.panY0 + dy;
        applyLbTransform(true);
      } else if (gesture.swiping && lbScale <= 1.005 && lbHasMedia()) {
        const media = lbActiveMedia();
        const atEdge = (dx > 0 && lbIdx <= 0) || (dx < 0 && lbIdx >= lbItems.length - 1);
        const damp = atEdge
          ? Math.max(-48, Math.min(48, dx * 0.25))
          : Math.max(-120, Math.min(120, dx * 0.45));
        if (media) media.style.transform = `translate3d(${damp.toFixed(1)}px, 0, 0)`;
      }
    });
    const endPtr = (ev, cancelled = false) => {
      const tracked = ptrs.has(ev.pointerId) || (gesture?.kind === "single" && gesture.pointerId === ev.pointerId);
      if (!tracked) return;
      const wasPinch = gesture?.kind === "pinch";
      ptrs.delete(ev.pointerId);
      if (ptrs.size === 0) lightbox.classList.remove("is-dragging");
      if (!gesture || cancelled) {
        if (gesture?.swiping && lbScale <= 1.005 && lbHasMedia()) {
          const media = lbActiveMedia();
          if (media) media.style.transform = "";
        }
        if (!ptrs.size || wasPinch) gesture = null;
        return;
      }
      if (wasPinch) {
        if (ptrs.size < 2) {
          gesture = null;
          lightbox.classList.remove("is-dragging");
        }
        return;
      }
      if (gesture.kind === "single" && gesture.pointerId === ev.pointerId) {
        const g = gesture;
        gesture = null;
        const dx = ev.clientX - g.startX, dy = ev.clientY - g.startY;
        if (g.swiping && lbScale <= 1.005 && lbHasMedia()) {
          const media = lbActiveMedia();
          if (media) media.style.transform = "";
        }
        if (!g.moved) {
          if (hitLbMedia(g.target) && lbHasMedia()) {
            toggleLbZoom(ev.clientX, ev.clientY);
          } else if (g.target === lbStage && ev.target === lbStage) {
            closeLightbox();
          }
        } else if (lbScale <= 1.005 && lbItems.length > 1 && Math.abs(dx) > 48 && Math.abs(dx) > Math.abs(dy) * 1.4) {
          const targetIdx = lbIdx + (dx < 0 ? 1 : -1);
          if (targetIdx >= 0 && targetIdx < lbItems.length) showLbSlide(targetIdx);
        }
      }
    };
    lbStage.addEventListener("pointerup", (ev) => endPtr(ev, false));
    lbStage.addEventListener("pointercancel", (ev) => endPtr(ev, true));
    window.addEventListener("pointerup", (ev) => endPtr(ev, false));
    window.addEventListener("pointercancel", (ev) => endPtr(ev, true));
  }

  async function openSandboxedHtmlRemote(path, win) {
    try {
      const tries = fileTries();
      let htmlText = null;
      for (const m of tries) {
        const q = `/api/file?path=${encodeURIComponent(path)}${m ? "&machine=" + encodeURIComponent(m) : ""}&as=html`;
        const r = routeReq(q);
        const res = await authFetch(r.url, { headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {}, credentials: r.hub ? "omit" : "same-origin" }, !!r.hub);
        if (res.status === 401 && !r.hub) { showLogin(); throw new Error("unauthorized"); }
        if (res.status === 404) continue;
        if (!res.ok) { let d = {}; try { d = await res.json(); } catch {} throw new Error(d.error || tx("file.cantOpen", "打不开这个文件")); }
        htmlText = await res.text();
        break;
      }
      if (htmlText === null) throw new Error(tx("file.notFoundHtml", "没找到这个 HTML 文件"));
      const sb = "allow-scripts allow-forms allow-popups allow-modals allow-downloads";
      if (win && !win.closed) {
        const doc = win.document;
        doc.open();
        doc.write(`<!doctype html><meta charset="utf-8"><title>${esc(path.split("/").pop())}</title><style>html,body,iframe{margin:0;width:100%;height:100%;border:0;display:block}</style><iframe sandbox="${sb}"></iframe>`);
        doc.close();
        const frame = doc.querySelector("iframe");
        if (frame) {
          const t = currentVisualTheme();
          frame.srcdoc = buildSandboxedCardSrcdoc(htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
        }
        return;
      }
      syncFileBar("fv", { langLabel: "HTML" });
      $("#fv-name").textContent = path.split("/").pop();
      $("#fv-path").textContent = path;
      $("#fv-path").title = path;
      const body = $("#fv-body");
      body.classList.remove("is-code");
      body.innerHTML = `<iframe class="fv-html-sandbox" sandbox="${sb}"></iframe>`;
      const fvFrame = body.querySelector("iframe");
      if (fvFrame) {
        syncElVH(fvFrame);
        const t = currentVisualTheme();
        if (fvFrame.style) fvFrame.style.colorScheme = t;
        fvFrame.srcdoc = buildSandboxedCardSrcdoc(htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
      }
      showFilePane();
    } catch (err) {
      if (win && !win.closed) try { win.close(); } catch {}
      toast(err.message, "attn");
    }
  }
