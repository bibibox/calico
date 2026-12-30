  // An HTML file opens over the chat as a picture does (14p), near the window's width: to use, and to annotate where
  // the chat takes a message. A click or a drag then marks a place, and the note joins the draft of the chat it was
  // opened from (19b), to be sent and gone with that message. Nothing is kept with the file. The page knows where the
  // pins are and never sees a note (07l's bridge).
  const HN_DESKTOP = 1280; // a narrower window shows the page laid out this wide, scaled down: never its phone layout
  const hnShown = (n, { hf }) => n.file === hf.path && n.machine === (hf.machine || "");
  const hnShort = (s) => String(s || "").replace(/\s+/g, " ").trim().slice(0, 80);

  // What a pick says, checked: it comes from the page. The source, not the page, supplies the line.
  function hnNote({ hf, tags, scope }, d) {
    const share = (n) => Number.isFinite(n) && n >= 0 && n <= 1;
    if (!d || ![d.x, d.y, d.w, d.h].every(share) || !Array.isArray(d.box) || d.box.length !== 4 || !d.box.every(Number.isFinite)) return null;
    const src = tags.get(d.offset) || null, spot = !d.area && !d.tag;
    const tag = /^[a-z][\w:.-]{0,59}$/i.test(d.tag) ? d.tag : "", text = hnShort(d.text);
    if (!spot && !d.area && !tag) return null;
    const line = src && hf.htmlText.slice(0, src.offset).split("\n").length;
    const at = src ? tx("hn.line", "第 {n} 行", { n: line }) : "";
    const percent = (n) => (n * 100).toFixed(1) + "%";
    const el = !tag ? "" : "`<" + tag + ">`" + (text ? " " + JSON.stringify(text) : src && d.own ? " " + JSON.stringify(src.label) : "")
      + (d.own ? at && " · " + at : " · " + (src ? tx("hn.made", "脚本生成，在第 {n} 行的 `<{tag}>` 里", { n: line, tag: src.tag }) : tx("hn.madeAlone", "脚本生成")));
    const place = [percent(d.x), percent(d.y)].join(", ");
    const where = [d.area ? tx("hn.areaAt", "框选区域 左上 {place}，大小 {size}", { place, size: percent(d.w) + " × " + percent(d.h) })
      : spot ? tx("hn.spotAt", "空白处 {place}", { place }) : "", el,
      !d.area && !spot && tx("hn.at", "点在 {place}", { place }), tx("hn.width", "页面宽 {n} px", { n: Math.round(d.width) || 0 })];
    const name = d.area ? tx("hn.area", "框选区域") : spot ? tx("hn.spot", "空白处") : "";
    return {
      file: hf.path, machine: hf.machine || "", start: JSON.stringify([scope, hf.machine || "", hf.path, src && d.own && !d.area ? src.offset : [d.x, d.y]]),
      where: where.filter(Boolean).join(" · "),
      quote: baseFileName(hf.path) + " · " + [name, text || (tag && "<" + tag + ">")].filter(Boolean).join(" · "),
      // An area stays where it was drawn. An element is found again by its source while that is still the same.
      pin: { x: d.x, y: d.y, w: d.w, h: d.h, ...(src && d.own && !d.area && { offset: src.offset, tag: src.tag, label: src.label }) },
    };
  }

  function hnPin({ tags }, { pin }) {
    const src = pin.tag && tags.get(pin.offset);
    return { x: pin.x, y: pin.y, w: pin.w, h: pin.h, offset: pin.offset, tag: !!src && src.tag === pin.tag && src.label === pin.label };
  }

  // The second column and a side chat are pages in a frame (12g, 12e), which then covers the window too: in the top
  // layer, where nothing around it clips or moves it.
  function hnFillWindow() {
    const frames = [];
    for (let w = window; w.frameElement; w = w.parent) frames.push([w.frameElement, w.frameElement.getAttribute("style")]);
    for (const [f] of frames) {
      f.popover = "manual";
      f.style.cssText += ";position:fixed;inset:0;width:100vw;height:100dvh;max-width:none;max-height:none;margin:0;padding:0;border:0";
      f.showPopover?.();
    }
    const restore = () => {
      removeEventListener("pagehide", restore);
      for (const [f, style] of frames) {
        f.removeAttribute("popover");
        if (style == null) f.removeAttribute("style");
        else f.setAttribute("style", style);
      }
    };
    addEventListener("pagehide", restore);
    return restore;
  }

  // note: start annotating at once. focus: a note to bring into view. Otherwise opts are openFile's.
  async function openHtmlPage(path, { note = false, focus, current, ...opts } = {}) {
    if (current && !current() || $("#hn")?.open) return;
    const composer = noteComposer(), restore = hnFillWindow();
    const dlg = document.createElement("dialog"), st = { scope: composer?.scope(), hf: null, tags: null, port: null };
    dlg.id = "hn";
    dlg.composer = composer;
    dlg.setAttribute("aria-label", baseFileName(path));
    const button = (act, label, more = "") => `<button type="button" data-hn="${act}" ${more}>${esc(label)}</button>`;
    dlg.innerHTML = `<header><div class="hn-name"><b>${esc(baseFileName(path))}</b><span role="status"></span></div><div class="hn-acts">`
      + (composer ? button("note", "") : "")
      + button("phone", "390 px", `aria-pressed="false" title="${esc(tx("hn.phoneTip", "按手机宽度显示"))}"`)
      + button("dock", tx("hn.dock", "放到侧边"))
      + `<a data-hn="tab" target="_blank" rel="noopener noreferrer" hidden>${esc(tx("file.snapOpenNewWin", "在新窗口打开"))}</a>`
      + `<button type="button" data-hn="close" title="${esc(tx("common.closeEsc", "关闭 (Esc)"))}" aria-label="${esc(tx("common.close", "关闭"))}"><i>×</i><span>← ${esc(tx("hn.back", "返回对话"))}</span></button></div></header>`
      + `<div class="hn-stage" tabindex="-1" autofocus><div class="hn-page"><p>${esc(tx("common.reading", "读取中…"))}</p></div></div>`;
    const page = dlg.querySelector(".hn-page"), status = dlg.querySelector("[role=status]"), toggle = dlg.querySelector('[data-hn="note"]');
    let detach, frame, scale = 1, tool = note && composer ? "note" : "";
    const post = (m) => st.port?.postMessage(m);
    const paint = () => {
      const pins = st.hf && composer ? composer.notes().flatMap((n, i) => hnShown(n, st) ? [{ i, ...hnPin(st, n) }] : []) : [];
      dlg.classList.toggle("on", !!tool);
      if (toggle) toggle.textContent = tool ? tx("hn.stop", "退出标注模式") : tx("hn.note", "标注");
      status.textContent = [tool && (narrow() ? tx("hn.hintTouch", "正在标注，点一下写批注") : tx("hn.hint", "正在标注，点一下写批注，拖动可框选")),
        scale < 1 && Math.round(scale * 100) + "%", pins.length && tx("hn.count", "{n} 条标注", { n: pins.length })].filter(Boolean).join(" · ");
      post({ pins });
    };
    const use = (next) => { tool = next; post({ tool }); paint(); };
    const fit = () => {
      if (!frame) return;
      scale = narrow() || page.classList.contains("is-phone") ? 1 : Math.min(1, page.clientWidth / HN_DESKTOP) || 1;
      Object.assign(frame.style, scale < 1 ? { width: HN_DESKTOP + "px", height: 100 / scale + "%", transform: `scale(${scale})` } : { width: "", height: "", transform: "" });
      paint();
    };
    const size = new ResizeObserver(fit);
    // box: where the place is in the frame, in the frame's own pixels.
    const write = (old, box) => {
      const f = frame.getBoundingClientRect(), [x, y, w, h] = box.map((n) => n * scale);
      const left = f.left + Math.max(0, Math.min(f.width, x)), top = f.top + Math.max(0, Math.min(f.height, y));
      const right = f.left + Math.max(0, Math.min(f.width, x + w)), bottom = f.top + Math.max(0, Math.min(f.height, y + h));
      const rect = { left, top, right, bottom, width: right - left, height: bottom - top };
      composer.comment(old, { rect, range: document.createRange(), message: composer, scrollEl: page, closed: () => post({ tool }) }, (send) => {
        paint();
        if (send) dlg.close();
      });
    };
    dlg.onclick = (e) => {
      const act = e.target.closest("[data-hn]")?.dataset.hn;
      if (act === "note") use(tool ? "" : "note");
      else if (act === "phone") {
        e.target.setAttribute("aria-pressed", String(page.classList.toggle("is-phone")));
        fit();
      } else if (act === "dock") {
        // It may be there already, under this. Otherwise the drawer goes back to what it takes the place of.
        const cur = __S.fvCur, at = st.hf || { path, machine: opts.onlyMachine };
        const there = cur?.path === at.path && (cur.machine || "") === (at.machine || "");
        const returnTo = opts.returnTo || captureNotesReturnTo() || captureWorkerReturnTo();
        dlg.close();
        if (!there) openFile(path, { ...opts, dock: true, returnTo });
        else if (st.hf && cur.rawText !== st.hf.htmlText) openFile(cur.path, { onlyMachine: cur.machine, restoringFileNav: true, preserveReturnStack: true }); // changed since
      } else if (act === "close" || !act && !narrow() && !e.target.closest(".hn-page, .hn-acts, .hn-name b")) dlg.close(); // or the dark around it
    };
    // One step back at a time: a note being written closes by itself, then annotating ends, then the page closes.
    const back = () => tool ? use("") : dlg.close();
    dlg.onkeydown = (e) => {
      if (e.key !== "Escape" || !tool) return;
      e.preventDefault();
      back();
    };
    dlg.onclose = () => {
      $(".note-pop")?.close();
      size.disconnect();
      detach?.();
      st.port?.close();
      dlg.remove();
      restore();
    };
    paint();
    document.body.append(dlg);
    dlg.showModal();

    try {
      const exact = typeof opts.onlyMachine === "string";
      const hit = await fetchHtmlFileCandidates(opts.invalid ? [] : buildFileOpenCandidates(path, exact ? {} : opts),
        exact ? [opts.onlyMachine] : fileTries(opts.machine ?? null), exact ? EXACT_QS : fileRelQuerySuffix(fileRelContextFromOpts(opts)));
      if (!hit) throw new Error(tx("file.notFoundHtml", "没找到这个 HTML 文件"));
      if (!dlg.open) return;
      const hf = st.hf = hit.file, doc = porMarkup(hf.htmlText), dark = currentVisualTheme() === "dark", tab = dlg.querySelector("a");
      st.tags = doc.tags;
      dlg.querySelector("b").title = hf.path;
      if (!hubOf(hf.machine)) {
        tab.href = htmlFileURL(hf.resolvedPath || hf.path, hf.machine || "", exact ? EXACT_QS : "");
        tab.hidden = false;
      }
      frame = document.createElement("iframe");
      frame.title = baseFileName(hf.path);
      frame.style.colorScheme = dark ? "dark" : "light";
      page.replaceChildren(frame);
      size.observe(page);
      const html = buildSandboxedCardSrcdoc(doc.html, { frameId: "", token: "", isFragment: false, isDark: dark, measure: false });
      detach = porFrame(frame, html, (port) => {
        st.port = port;
        port.onmessage = ({ data: d }) => {
          if (!dlg.open || !d || $(".note-pop")) return;
          if (d.escape) return back();
          const old = Number.isInteger(d.pin) && composer?.notes()[d.pin];
          if (old && hnShown(old, st) && Array.isArray(d.box) && d.box.length === 4 && d.box.every(Number.isFinite)) return write(old, d.box);
          const made = d.pick && tool && hnNote(st, d.pick);
          if (made) write(made, d.pick.box);
        };
        post({ tool });
        paint();
        if (focus) post({ focus: hnPin(st, focus) });
        focus = null;
      }, true);
    } catch (err) {
      if (dlg.open) page.innerHTML = `<p role="alert">${esc(err?.message || tx("file.cantOpenHtml", "打不开这个 HTML 文件"))}</p>`;
    }
  }
