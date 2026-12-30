  // Annotates an HTML file over the whole window, at the width it was made for. A click or a drag marks a place, and
  // the note joins the draft of the chat it was opened from (19b), to be sent and gone with that message. Nothing is
  // kept with the file. The page knows where the pins are and never sees a note (07l's bridge).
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

  async function openHtmlNotes(path, { current, focus, ...opts } = {}) {
    const composer = noteComposer();
    if (!composer || !current() || $("#hn")?.open) return;
    const dlg = document.createElement("dialog"), st = { scope: composer.scope(), hf: null, tags: null, port: null };
    const restore = hnFillWindow();
    dlg.id = "hn";
    dlg.composer = composer;
    dlg.setAttribute("aria-label", tx("hn.title", "标注网页"));
    dlg.innerHTML = `<div class="hn-stage" tabindex="-1" autofocus><p>${esc(tx("common.reading", "读取中…"))}</p></div>
      <footer><b>${esc(baseFileName(path))}</b><small>${esc(narrow() ? tx("hn.hintTouch", "点一下写标注") : tx("hn.hint", "点一下写标注，拖动可框选"))}</small>
      <span class="hn-count" role="status"></span>
      <button type="button" class="btn small" data-hn="use" aria-pressed="false" title="${esc(tx("hn.useTip", "暂停标注，正常点击页面"))}">${esc(tx("hn.use", "操作页面"))}</button>
      <button type="button" class="btn small" data-hn="phone" aria-pressed="false" title="${esc(tx("hn.phoneTip", "按手机宽度显示"))}">390 px</button>
      <button type="button" class="btn small primary" data-hn="done">${esc(tx("hn.done", "完成"))}</button></footer>`;
    const stage = dlg.querySelector(".hn-stage"), hint = dlg.querySelector("small"), count = dlg.querySelector(".hn-count");
    let detach, tool = "note";
    const post = (m) => st.port?.postMessage(m);
    const paint = () => {
      const pins = composer.notes().flatMap((n, i) => hnShown(n, st) ? [{ i, ...hnPin(st, n) }] : []);
      count.textContent = pins.length ? tx("hn.count", "{n} 条标注", { n: pins.length }) : "";
      post({ pins });
    };
    // box: where the place is in the frame, in the frame's own pixels.
    const write = (note, box) => {
      const f = stage.querySelector("iframe").getBoundingClientRect(), [x, y, w, h] = box;
      const left = f.left + Math.max(0, Math.min(f.width, x)), top = f.top + Math.max(0, Math.min(f.height, y));
      const right = f.left + Math.max(0, Math.min(f.width, x + w)), bottom = f.top + Math.max(0, Math.min(f.height, y + h));
      const rect = { left, top, right, bottom, width: right - left, height: bottom - top };
      composer.comment(note, { rect, range: document.createRange(), message: composer, scrollEl: stage, closed: () => post({ tool }) }, (send) => {
        paint();
        if (send) dlg.close();
      });
    };
    dlg.onclick = (e) => {
      const b = e.target.closest("[data-hn]");
      if (!b) return;
      if (b.dataset.hn === "done") return dlg.close();
      const on = b.getAttribute("aria-pressed") !== "true";
      b.setAttribute("aria-pressed", String(on));
      if (b.dataset.hn === "phone") return stage.classList.toggle("is-phone", on);
      tool = on ? "" : "note";
      hint.hidden = on;
      post({ tool });
    };
    dlg.onclose = () => {
      $(".note-pop")?.close();
      detach?.();
      st.port?.close();
      dlg.remove();
      restore();
    };
    document.body.append(dlg);
    dlg.showModal();

    try {
      const exact = typeof opts.onlyMachine === "string";
      const hit = await fetchHtmlFileCandidates(opts.invalid ? [] : buildFileOpenCandidates(path, exact ? {} : opts),
        exact ? [opts.onlyMachine] : fileTries(opts.machine ?? null), exact ? EXACT_QS : fileRelQuerySuffix(fileRelContextFromOpts(opts)));
      if (!hit) throw new Error(tx("file.notFoundHtml", "没找到这个 HTML 文件"));
      if (!dlg.open) return;
      st.hf = hit.file;
      const doc = porMarkup(st.hf.htmlText), dark = currentVisualTheme() === "dark", frame = document.createElement("iframe");
      st.tags = doc.tags;
      dlg.querySelector("b").title = st.hf.path;
      frame.title = baseFileName(st.hf.path);
      frame.style.colorScheme = dark ? "dark" : "light";
      stage.replaceChildren(frame);
      const html = buildSandboxedCardSrcdoc(doc.html, { frameId: "", token: "", isFragment: false, isDark: dark, measure: false });
      detach = porFrame(frame, html, (port) => {
        st.port = port;
        port.onmessage = ({ data: d }) => {
          if (!dlg.open || !d) return;
          if (d.escape) return dlg.close();
          if ($(".note-pop")) return;
          const old = Number.isInteger(d.pin) && composer.notes()[d.pin];
          if (old && hnShown(old, st) && Array.isArray(d.box) && d.box.length === 4 && d.box.every(Number.isFinite)) return write(old, d.box);
          const note = d.pick && tool && hnNote(st, d.pick);
          if (note) write(note, d.pick.box);
        };
        post({ tool });
        paint();
        if (focus) post({ focus: hnPin(st, focus) });
      }, true);
    } catch (err) {
      if (dlg.open) stage.innerHTML = `<p role="alert">${esc(err?.message || tx("file.cantOpenHtml", "打不开这个 HTML 文件"))}</p>`;
    }
  }
