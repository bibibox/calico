  // The second session is another instance of this page. Its own router, stream and editors stay
  // mounted across resize, swap and solo. Only the outer page owns navigation, notifications and sizing.
  const split = { frame: null, peer: null, target: "", active: false, solo: false, flipped: false, ratio: .5 };
  const splitHost = SPLIT_PAGE ? window.frameElement.calicoSplit : null;
  function splitPaired() { return !!(splitHost || split.frame); }
  function hasSplitDraft(kept) { return !!split.peer?.draft(kept); }
  function splitFocusedPane() { return split.peer?.pane() || ""; }
  function splitHash() {
    if (view === "pane" && current) return find(current)?.unbound ? "" : "#/p/" + encodeURIComponent(current);
    if (view !== "ext" || !extCur) return "";
    if (extCur.startsWith("s:")) return "#/s/" + extCur.slice(2);
    if (extCur.startsWith("h:")) return "#/h/" + encodeURIComponent(extCur.slice(2));
    return "#/x/" + encodeURIComponent(extCur);
  }
  function splitSource(hash) {
    if (hash.startsWith("#/s/")) return sessionRefOf("s:" + hash.slice(4));
    const id = decodeURIComponent(hash.slice(4));
    return hash.startsWith("#/p/") ? find(id) : (hash.startsWith("#/h/") ? hist : ext).find((r) => r.id === id);
  }
  // The same conversation can move between history, a pane and an outside row.
  function splitSame(a, b) {
    if (!a || !b) return false;
    if (a === b) return true;
    const x = splitSource(a), y = splitSource(b);
    return !!x && !!y && ((sidOf(x) && sidOf(x) === sidOf(y)) || (x.session && x.session === y.session &&
      x.kind === y.kind && (x.machine || "") === (y.machine || "") && (x.hub || "") === (y.hub || "")));
  }
  function splitCanOpen(hash) {
    return !SIDE_PAGE && !SPLIT_PAGE && !!splitHash() && /^#\/[phxs]\//.test(hash) && !splitSame(hash, splitHash());
  }
  function splitFocusSession(hash) {
    if (!hash || !splitPaired()) return false;
    if (splitHost) return splitHost.focus(hash);
    if (splitSame(hash, split.target)) activateSplit(true, true);
    else if (splitSame(hash, splitHash())) activateSplit(false, true);
    else return false;
    return true;
  }
  function splitRoute(hash, next) {
    if (!splitPaired()) return false;
    if (next !== "pane" && next !== "ext") {
      if (splitHost) {
        replaceHash(splitHash());
        splitHost.leave(hash);
        return true;
      }
      return !closeSplit();
    }
    // A link to the other session should focus it, never open a second editor on the same draft.
    const other = splitHost ? splitHost.primary() : split.target;
    if (splitSame(hash, other)) {
      replaceHash(splitHash());
      splitFocusSession(hash);
      return true;
    }
    return false;
  }
  function syncSplitRoute() {
    if (splitHost) splitHost.changed(splitHash());
    else if (split.frame) activateSplit(false);
  }
  function splitFocusView() {
    const el = view === "pane" ? $("#viewer") : $("#v-ext .viewer");
    if (!el?.contains(document.activeElement)) el?.focus({ preventScroll: true });
    if (view === "pane") markPaneSeen(current);
    syncSeenView();
  }
  function setSplitView(on, active, single, compact, reversed) {
    const app = $("#app");
    app.classList.toggle("has-split", on);
    app.classList.toggle("sp-single", single);
    app.classList.toggle("sp-compact", compact);
    app.classList.toggle("sp-passive", !active);
    app.classList.toggle("sp-flipped", reversed);
    const covered = single && !active;
    if (covered !== splitCovered) {
      splitCovered = covered;
      for (const el of document.querySelectorAll("#detail, #v-ext")) el.inert = covered;
      syncPaneView();
    }
    if (splitPassive !== !active) {
      splitPassive = !active;
      syncSeenView();
      if (active && view === "pane") markPaneSeen(current);
    }
  }
  function layoutSplit() {
    const on = !!split.frame, width = $(".main").clientWidth, compact = on && width < 800;
    const single = on && (compact || split.solo);
    const peer = $("#split-peer"), handle = $("#split-handle");
    peer.hidden = !on;
    peer.inert = single && !split.active;
    handle.hidden = !on || single;
    if (!handle.hidden) {
      const edge = 380 / width;
      const pct = Math.round(Math.min(1 - edge, Math.max(edge, split.ratio)) * 1000) / 10;
      $(".main").style.setProperty("--split-at", pct + "%");
      handle.setAttribute("aria-valuenow", Math.round(pct));
    }
    setSplitView(on, !split.active, single, compact, split.flipped);
    split.peer?.layout(on, split.active, single, compact, split.flipped);
  }
  function activateSplit(peer, focus = false) {
    if (!split.frame) return;
    if (split.active !== peer) {
      split.active = peer;
      layoutSplit();
    }
    if (focus) peer ? split.peer?.focus() : splitFocusView();
  }
  function syncSplitRow() {
    if (!split.frame) return;
    const src = splitSource(split.target);
    const project = src && !src.hub && typeof projSessKey === "function" ? `, .side .ps-kid[data-ps="${CSS.escape(projSessKey(src))}"]` : "";
    const rows = new Set(document.querySelectorAll(`.side a.item[href="${CSS.escape(split.target)}"]` + project));
    for (const a of document.querySelectorAll(".side .sp-current")) if (!rows.has(a)) a.classList.remove("sp-current");
    for (const a of rows) a.classList.add("sp-current");
    const left = JSON.stringify(tx("split.left", "左")), right = JSON.stringify(tx("split.right", "右"));
    $(".side").style.setProperty("--split-primary", split.flipped ? right : left);
    $(".side").style.setProperty("--split-secondary", split.flipped ? left : right);
  }

  function splitAddQuote(raw) {
    const el = view === "pane" && find(current)?.is_agent && curMode() === "chat" ? paneInputEl()
      : view === "ext" ? xInput : null;
    if (!el || el.form?.hidden || el.disabled || el.readOnly) return false;
    (splitHost?.activate || activateSplit)(SPLIT_PAGE);
    quoteIntoDraft(el, raw);
    toast(tx("split.added", "已引用到另一栏的草稿"), "ok");
    return true;
  }
  function quoteAcross(text) {
    if (!splitPaired() || !text) return;
    const target = sessionCiteTarget(splitSource(splitHash()));
    const label = sanitizeCiteLabel($(view === "pane" ? "#d-name" : "#x-name").textContent) || tx("side.newSession", "新会话");
    const name = target ? `[${label}](#${target})` : label;
    const raw = tx("split.from", "来自「{name}」", { name }) + "\n" + text;
    const ok = splitHost ? splitHost.quote(raw) : split.peer?.quote(raw);
    if (!ok) toast(tx("split.readonly", "另一栏当前没有可用的输入框"), "attn");
  }
  function openSplit(hash) {
    if (hash.startsWith("#/s/")) hash = sessionCiteRoute(hash);
    if (!splitCanOpen(hash) || splitFocusSession(hash)) return;
    split.target = hash;
    split.active = true;
    split.solo = false;
    if (split.peer) {
      layoutSplit();
      split.peer.navigate(hash);
      split.peer.focus();
      return;
    }
    const frame = document.createElement("iframe");
    split.frame?.remove();
    split.frame = frame;
    // Hand the bridge only to this same-origin frame. No message listener or URL flag can opt a page in.
    frame.calicoSplit = {
      drafts: sessionDrafts, primary: splitHash, activate: activateSplit, focus: splitFocusSession,
      quote: splitAddQuote, action: splitAction, approval: openSplitApproval,
      connect(peer) {
        if (frame !== split.frame) return;
        split.peer = peer;
        layoutSplit();
      },
      changed(hash) {
        if (frame !== split.frame) return;
        split.target = hash;
        $("#split-dismiss").hidden = true;
        syncSplitRow();
        // Let route finish showing its viewer. Never steal focus back from the first column or a dialog.
        queueMicrotask(() => {
          if (frame === split.frame && split.active && document.activeElement === document.body) split.peer?.focus();
        });
      },
      leave(hash) { if (closeSplit()) location.hash = hash; },
    };
    frame.id = "split-session";
    frame.title = tx("split.beside", "在另一栏打开");
    frame.src = "/?split=1" + hash;
    $("#split-dismiss").hidden = false;
    $("#split-peer").append(frame);
    layoutSplit();
    syncSplitRow();
    syncSidePanel();
    $(view === "ext" ? "#x-thread" : "#thread")._redraw?.();
  }
  function closeSplit(force = false) {
    if (!split.frame) return true;
    if (!force && split.peer?.busy()) {
      toast(tx("split.pending", "正在发送或上传，请稍后再关闭双栏"), "attn");
      replaceHash(splitHash());
      return false;
    }
    split.peer?.release(force);
    // A parked EditorState and its extensions keep their entire window alive. Copy drafts from
    // the departing frame into this realm and give any image preview a URL that outlives it.
    const adopt = (files) => Array.from(files, (f) => f instanceof Object || f.uploading ? f
      : { ...f, done: null, thumb: f.thumb && f.blob ? URL.createObjectURL(f.blob) : f.thumb });
    for (const [key, d] of sessionDrafts.map) {
      if (d instanceof Object && d.files.every((f) => f instanceof Object) && (!d.notes || (d.notes instanceof Array && d.notes.every(n => n instanceof Object)))) continue;
      sessionDrafts.map.set(key, { text: d.text, start: d.start, end: d.end, files: adopt(d.files), notes: Array.from(d.notes || [], n => ({ ...n })) });
    }
    for (const form of [$("#composer"), $("#x-composer")]) {
      if (form._files?.length) form._showFiles(adopt(form._files));
    }
    split.frame.remove();
    Object.assign(split, { frame: null, peer: null, target: "", active: false, solo: false, flipped: false });
    layoutSplit();
    for (const a of document.querySelectorAll(".side .sp-current")) a.classList.remove("sp-current");
    syncSidePanel();
    $(view === "ext" ? "#x-thread" : "#thread")._redraw?.();
    return true;
  }
  function openSplitApproval(key, sid, hash = splitHash()) {
    if (splitHost) return splitHost.approval(key, sid, hash);
    if (!closeSplit()) return;
    sideChat.open.set(key, sid);
    if (hash === splitHash()) syncSidePanel();
    else location.hash = hash; // route opens the waiting side chat once its own source is in view
  }
  function splitAction(action, peer) {
    if (action === "open") { pickSplit(); return; }
    if (action === "close") { closeSplit(); return; }
    if (action === "switch") { activateSplit(!peer, true); return; }
    if (action === "swap") { split.flipped = !split.flipped; syncSplitRow(); }
    if (action === "solo" || action === "restore") {
      split.active = peer;
      split.solo = action === "solo";
    }
    layoutSplit();
  }
  function splitButton(action, title, path) {
    return `<button type="button" class="icon-btn sp-${action}" data-split="${action}" data-i18n-title="split.${action}" data-i18n-aria="split.${action}" title="${esc(title)}" aria-label="${esc(title)}"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="${path}"/></svg></button>`;
  }
  const splitIcon = "M4 4h16v16H4zM12 4v16";
  function splitControls() {
    return '<div class="sp-controls">'
      + splitButton("open", tx("split.open", "并排查看会话"), splitIcon)
      + splitButton("swap", tx("split.swap", "交换左右两栏"), "M3 8h17l-4-4M21 16H4l4 4")
      + splitButton("solo", tx("split.solo", "单独查看此会话"), "M9 4H4v5m11-5h5v5M4 15v5h5m6 0h5v-5")
      + splitButton("restore", tx("split.restore", "恢复双栏"), "M4 9h5V4m6 0v5h5M4 15h5v5m6 0v-5h5")
      + splitButton("switch", tx("split.switch", "切到另一个会话"), "M3 8h17l-4-4M21 16H4l4 4")
      + splitButton("close", tx("split.close", "退出双栏"), "M6 6l12 12M18 6L6 18") + "</div>";
  }
  function splitChoice(t) {
    const a = t.action;
    return a.kind === "pane" && t.src.is_agent ? "#/p/" + encodeURIComponent(a.paneId)
      : a.kind === "hist" ? "#/h/" + encodeURIComponent(a.histId)
      : a.kind === "ext" ? "#/x/" + encodeURIComponent(a.extId) : "";
  }
  function drawSplitChoices() {
    if (!$("#split-picker").open) return;
    const q = $("#split-picker input").value.trim(), pool = collectSearchableTasks().filter((t) => splitCanOpen(splitChoice(t)));
    const rows = q ? scoreAndFilterTasks(pool, q) : pool.sort((a, b) => b.timeMs - a.timeMs);
    $("#split-choices").innerHTML = rows.map((t) => `<button type="button" data-beside="${esc(splitChoice(t))}"><span class="glyph">${t.glyphHtml}</span><span><b>${esc(t.displayTitle)}</b><small>${esc(t.subText)}</small></span><small>${esc(t.stateLabel)}</small></button>`).join("")
      || `<p class="muted">${esc(tx("split.empty", "找不到其他会话"))}</p>`;
  }
  function pickSplit() {
    $("#split-picker input").value = "";
    $("#split-picker").showModal();
    drawSplitChoices();
    Promise.allSettled([loadExternal({ minIntervalMs: 3000 }), loadHistory({ minIntervalMs: 3000 })]).then(drawSplitChoices);
  }
  function initSplit() {
    const picker = $("#split-picker");
    if (SIDE_PAGE || !picker?.showModal || !$(".side") || typeof ResizeObserver !== "function") return;
    for (const title of document.querySelectorAll("#detail .d-title, #v-ext .d-title")) {
      title.insertAdjacentHTML("afterend", splitControls());
    }
    document.addEventListener("click", (e) => {
      const action = e.target.closest?.(".sp-controls button")?.dataset.split;
      if (action) (splitHost?.action || splitAction)(action, SPLIT_PAGE);
    });
    const activate = (e) => {
      if (splitPaired() && e.target.closest?.("#detail, #v-ext")) (splitHost?.activate || activateSplit)(SPLIT_PAGE);
    };
    document.addEventListener("pointerdown", activate, true);
    document.addEventListener("focusin", activate);
    if (splitHost) {
      splitHost.connect({
        pane: () => current, quote: splitAddQuote, layout: setSplitView, focus: splitFocusView, draft: hasUpdateDraft,
        navigate(hash) { replaceHash(hash); route(); },
        busy: () => paneComposer?.hasPending() || xComposer?.hasPending(),
        release(force) {
          if (force) for (const form of [$("#composer"), $("#x-composer")]) {
            for (const stop of form._uploads?.values() || []) stop();
            form._uploads?.clear();
          }
          paneComposer?.park(true);
          xComposer?.park(true);
          syncPaneView(true);
        },
      });
      return;
    }
    $("#split-dismiss").addEventListener("click", () => closeSplit());
    picker.addEventListener("input", drawSplitChoices);
    picker.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !e.isComposing && e.target === $("#split-picker input")) $("#split-choices button")?.click();
    });
    picker.addEventListener("click", (e) => {
      const button = e.target.closest?.("button");
      if (!button) return;
      picker.close();
      if (button.dataset.beside) openSplit(button.dataset.beside);
    });
    const beside = (e) => {
      const a = e.target.closest?.("a.item");
      if (!a || !splitCanOpen(a.getAttribute("href")) || a.parentElement.querySelector(".sp-beside")) return;
      a.insertAdjacentHTML("afterend", splitButton("beside", tx("split.beside", "在另一栏打开"), splitIcon));
    };
    $(".side").addEventListener("pointerover", beside);
    $(".side").addEventListener("focusin", beside);
    $(".side").addEventListener("click", (e) => {
      const button = e.target.closest?.(".sp-beside");
      const hash = (button?.previousElementSibling || e.target.closest?.("a.item"))?.getAttribute("href");
      if (!hash || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      if (!button && !splitFocusSession(hash)) return;
      e.preventDefault();
      e.stopPropagation();
      if (button) openSplit(hash);
    }, true);
    const handle = $("#split-handle"), main = $(".main");
    new ResizeObserver(() => { if (split.frame) layoutSplit(); }).observe(main);
    handle.addEventListener("pointerdown", (e) => {
      if (e.button !== 0) return;
      handle.setPointerCapture(e.pointerId);
      handle.classList.add("dragging");
    });
    handle.addEventListener("lostpointercapture", () => handle.classList.remove("dragging"));
    handle.addEventListener("pointermove", (e) => {
      if (!handle.hasPointerCapture(e.pointerId)) return;
      const box = main.getBoundingClientRect();
      split.ratio = (e.clientX - box.left) / box.width;
      layoutSplit();
    });
    handle.addEventListener("dblclick", () => { split.ratio = .5; layoutSplit(); });
    handle.addEventListener("keydown", (e) => {
      if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
      e.preventDefault();
      split.ratio = Number(handle.getAttribute("aria-valuenow")) / 100 + (e.key === "ArrowLeft" ? -.05 : .05);
      layoutSplit();
    });
  }
