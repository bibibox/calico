  // Reply comments stay in the draft as plain data, including across pane/history and split-window changes.
  // The agent gets one ordinary message: the excerpts in reading order, each annotated page (07n) with its places
  // under the numbers they had, and the composer's text last.
  function replyNotesMessage(notes, text) {
    const parts = [], pages = new Map();
    notes.forEach(({ quote, body, file, machine, where }, i) => {
      if (file) {
        const key = machine + "\n" + file;
        if (!pages.has(key)) pages.set(key, []);
        pages.get(key).push((i + 1) + ". " + where + "\n   " + body.replace(/\n/g, "\n   "));
        return;
      }
      const lines = quote.split("\n").map((s) => s ? "> " + s.replace(/^( {0,3})>/, "$1\\>") : ">");
      parts.push(lines.join("\n") + "\n\n" + body);
    });
    for (const [key, places] of pages) {
      const [machine, file] = key.split("\n"), host = machine === (fileContextMachine() || "") ? "" : machineName(machine);
      parts.push(tx("hn.message", "网页标注 `{file}`。元素和行号取自标注时的文件，百分比按整个页面计算，都只用于定位，请以文件当前内容为准。", { file: host ? host + ":" + file : file })
        + "\n\n" + places.join("\n"));
    }
    if (text.trim()) parts.push(text.trim());
    return parts.join("\n\n");
  }

  function replyNoteAt(msg, range, raw) {
    // Selection.toString() keeps the rendered line breaks for sending. Range.toString() counts DOM
    // text, so offsets still point to the same occurrence after a redraw, across inline markup.
    const before = document.createRange();
    before.selectNodeContents(msg);
    before.setEnd(range.startContainer, range.startOffset);
    const text = raw.replace(/\r\n?/g, "\n").replace(/\n{3,}/g, "\n\n").trim();
    return {
      entry: msg.dataset.id, turn: msg.closest(".turn")?.dataset.turnId, seg: msg.dataset.segKey,
      start: before.toString().length, match: range.toString(),
      quote: text.length > 2000 ? text.slice(0, 2000).trimEnd() + "…" : text,
    };
  }

  // Both editors leave the IME's confirmation Enter alone. Only a new selection can send directly.
  function bindNoteKeys(input, confirm, { modSend, cancel } = {}) {
    const ime = trackIME(input);
    input.onkeydown = (e) => {
      e.stopPropagation();
      if (isIMEComposing(e, ime)) return;
      if (e.key === "Escape" && cancel) {
        e.preventDefault();
        cancel();
        return;
      }
      if (e.key !== "Enter") return;
      if (isPostCompositionSafariEnter(e, ime)) { e.preventDefault(); return; }
      const mod = e.metaKey || e.ctrlKey;
      if (modSend ? !mod : e.shiftKey) return;
      e.preventDefault();
      if (!e.repeat) confirm(mod && (!modSend || e.shiftKey));
    };
  }

  // A backdrop click parks unfinished text only for this passage in the rendered message.
  const pendingNoteText = new WeakMap();
  function editReplyNote(note, { rect, block, range, message, scrollEl, closed }, save) {
    const pop = document.createElement("dialog");
    pop.className = "note-pop";
    const title = tx("notes.write", "写下批注…");
    const modSend = prefs.sendKey() === "mod";
    const hint = modSend ? tx("notes.modKeys", "⌘/Ctrl + Enter 添加，⌘/Ctrl + Shift + Enter 直接发送")
      : tx("notes.keys", "Enter 添加，⌘/Ctrl + Enter 直接发送");
    pop.setAttribute("aria-label", tx("notes.label", "批注"));
    pop.innerHTML = '<blockquote></blockquote><textarea autofocus rows="1"></textarea>'
      + '<button type="button" class="note-save">' + esc(note.body ? tx("common.save", "保存") : tx("common.add", "添加")) + '</button>'
      + (note.body ? '<button type="button" class="note-drop">' + esc(tx("notes.remove", "移除批注")) + '</button>' : "");
    const input = pop.querySelector("textarea"), add = pop.querySelector(".note-save");
    pop.querySelector("blockquote").textContent = note.quote;
    input.placeholder = title;
    input.setAttribute("aria-label", title);
    const drafts = pendingNoteText.get(message) || new Map(), passage = [note.start, note.match, note.body].join(":");
    input.value = drafts.get(passage) || note.body || "";
    drafts.delete(passage);
    const label = note.body ? tx("common.save", "保存") : tx("notes.add", "添加批注");
    add.setAttribute("aria-label", label);
    add.title = label + " · " + hint;
    const place = () => {
      const vv = window.visualViewport, x = vv?.offsetLeft || 0, y = vv?.offsetTop || 0;
      const w = vv?.width || innerWidth, h = vv?.height || innerHeight;
      input.style.maxHeight = Math.min(152, Math.round(h * .24)) + "px";
      if (!CSS.supports("field-sizing", "content")) grow(input);
      const bounds = scrollEl.getBoundingClientRect(), height = pop.offsetHeight;
      const anchor = range.collapsed ? rect : range.getBoundingClientRect();
      const left = narrow() ? x + (w - pop.offsetWidth) / 2 : anchor.left - 10;
      // Prefer the chat area, but keep the action above the keyboard even in a short viewport.
      let min = Math.max(y + 10, bounds.top + 4);
      let max = Math.min(y + h - 10, bounds.bottom - 4) - height;
      if (min > max) { min = y + 10; max = y + h - height - 10; }
      const paragraph = block?.isConnected && block.getBoundingClientRect();
      const avoidBlock = paragraph && paragraph.height <= anchor.height + 64
        && (paragraph.bottom + 8 <= max || paragraph.top - height - 8 >= min);
      const ref = avoidBlock ? paragraph : anchor;
      const below = ref.bottom + 8, above = ref.top - height - 8;
      const top = below <= max || above < min ? below : above;
      pop.style.left = Math.max(x + 10, Math.min(x + w - pop.offsetWidth - 10, left)) + "px";
      pop.style.top = Math.max(min, Math.min(max, top)) + "px";
      add.disabled = !input.value.trim();
    };
    const finish = (now) => {
      const body = input.value.trim();
      if (!body || !pop.open) return;
      pop.close();
      save({ ...note, body }, now);
    };
    // A tap that opened the editor still sends its click, which lands here: only a press on the backdrop dismisses.
    let pressed = false;
    pop.onpointerdown = (e) => { pressed = e.target === pop; };
    pop.onclick = (e) => {
      if (e.target !== pop) return;
      if (!pressed) return input.focus();
      const r = pop.getBoundingClientRect();
      if (e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom) return;
      if (input.value.trim()) {
        drafts.set(passage, input.value);
        pendingNoteText.set(message, drafts);
      }
      pop.close();
    };
    add.onclick = () => finish(false);
    if (note.body) pop.querySelector(".note-drop").onclick = () => {
      pop.close();
      save(null);
    };
    input.oninput = place;
    bindNoteKeys(input, finish, { modSend });
    const mark = CSS.highlights && new Highlight(range);
    CSS.highlights?.set("note-selection", mark);
    // The app can resize the conversation after the keyboard's viewport event.
    const size = new ResizeObserver(place);
    size.observe(scrollEl);
    pop.onclose = () => {
      size.disconnect();
      if (mark && CSS.highlights.get("note-selection") === mark) CSS.highlights.delete("note-selection");
      window.visualViewport?.removeEventListener("resize", place);
      window.visualViewport?.removeEventListener("scroll", place);
      pop.remove();
      closed?.();
    };
    document.body.append(pop);
    pop.showModal();
    window.visualViewport?.addEventListener("resize", place);
    window.visualViewport?.addEventListener("scroll", place);
    place();
    input.setSelectionRange(input.value.length, input.value.length);
  }

  // The composer of the chat on screen, for an annotation made over it. None where nothing can be sent.
  function noteComposer() {
    const [composer, form] = view === "calico" ? [superComposerCtrl, "#super-composer"]
      : view === "pane" ? [paneComposer, "#composer"] : view === "ext" ? [xComposer, "#x-composer"] : [];
    return composer && $(form)?.getClientRects().length ? composer : null;
  }
  // Opens an HTML file to annotate at once (07n). opts: as openFile's, and focus, a note to bring into view.
  function annotateHtml(path, opts = {}) {
    if (!noteComposer()) return toast(tx("hn.noComposer", "这个会话现在不能发消息，没法标注"), "attn");
    const at = location.hash;
    return runLazyViewerAction("openHtmlPage", [path, { ...opts, note: true, current: () => location.hash === at }], "file");
  }

  function replyNoteMessage(thread, note) {
    if (note.file) return null;
    const key = note.entry ? `.msg.assistant[data-id="${CSS.escape(note.entry)}"]`
      : `.turn[data-turn-id="${CSS.escape(note.turn)}"] .msg.assistant[data-seg-key="${CSS.escape(note.seg)}"]`;
    return thread.querySelector(key);
  }

  function replyNoteRange(msg, { start, match }) {
    if (!msg || !match) return null;
    const nodes = document.createTreeWalker(msg, NodeFilter.SHOW_TEXT);
    const range = document.createRange();
    let offset = 0;
    for (let node; (node = nodes.nextNode());) {
      const next = offset + node.length;
      if (offset <= start && start < next) range.setStart(node, start - offset);
      if (start + match.length <= next) {
        range.setEnd(node, start + match.length - offset);
        return range.toString() === match ? range : null;
      }
      offset = next;
    }
    return null;
  }

  // Paint outside the message DOM. The streaming renderer can replace a paragraph or a whole turn.
  function markReplyNotes(thread, notes, rows) {
    const viewer = thread.parentElement;
    const layer = document.createElement("div");
    layer.className = "note-marks";
    viewer.append(layer);
    thread.classList.add("has-note-marks");
    const marks = CSS.highlights && new Highlight(), hot = marks && new Highlight();
    const name = "notes-" + thread.id;
    CSS.highlights?.set(name, marks);
    CSS.highlights?.set(name + "-hot", hot);
    const badges = rows.map((row, i) => {
      const badge = document.createElement("button");
      badge.type = "button";
      badge.textContent = i + 1;
      badge.title = notes[i].body;
      badge.onclick = () => {
        row.closest("details").open = true;
        (row.querySelector("textarea") || row.querySelector(".note-jump")).focus();
      };
      layer.append(badge);
      return badge;
    });
    let ranges = [], raf = 0, active = -1;
    const highlight = (i) => {
      active = i;
      hot?.clear();
      if (ranges[i]) hot?.add(ranges[i]);
    };
    const paint = () => {
      raf = 0;
      marks?.clear();
      const origin = layer.getBoundingClientRect();
      const gutter = thread.getBoundingClientRect().left - origin.left + parseFloat(getComputedStyle(thread).paddingLeft);
      ranges = notes.map(n => replyNoteRange(replyNoteMessage(thread, n), n));
      const positions = ranges.map(r => r?.getClientRects()[0]);
      let bottom = 0;
      positions.forEach((pos, i) => {
        const b = badges[i];
        b.hidden = !pos;
        if (!pos) return;
        marks?.add(ranges[i]);
        const top = Math.max(bottom, pos.top - origin.top);
        b.style.top = top + "px";
        b.style.left = Math.max(1, Math.min(gutter, pos.left - origin.left) - 20) + "px";
        bottom = top + 18;
      });
      highlight(active);
    };
    const queue = () => { if (!raf) raf = requestAnimationFrame(paint); };
    rows.forEach((row, i) => {
      row.onpointerenter = () => highlight(i);
      row.onpointerleave = () => highlight(-1);
      row.addEventListener("focusin", () => highlight(i));
      row.addEventListener("focusout", () => highlight(-1));
      row.querySelector(".note-jump").onclick = async () => {
        const n = notes[i], card = sessCards.find(c => c.thread === thread);
        if (n.file) return annotateHtml(n.file, { onlyMachine: n.machine, focus: n });
        if (n.turn && card && !replyNoteMessage(thread, n)) await jumpToSessTurn(card, n.turn);
        if (!layer.isConnected) return;
        const r = replyNoteRange(replyNoteMessage(thread, n), n);
        if (!r) return toast(tx("notes.missing", "当前页面找不到这段原文，批注里的引用已保留"));
        viewer.scrollTop += r.getBoundingClientRect().top - viewer.getBoundingClientRect().top - viewer.clientHeight / 3;
        highlight(i);
      };
    });
    const changes = new MutationObserver(queue), size = new ResizeObserver(queue);
    changes.observe(thread, { childList: true, characterData: true, subtree: true });
    size.observe(thread);
    queue();
    return () => {
      cancelAnimationFrame(raf);
      changes.disconnect();
      size.disconnect();
      layer.remove();
      thread.classList.remove("has-note-marks");
      CSS.highlights?.delete(name);
      CSS.highlights?.delete(name + "-hot");
    };
  }

  function editNoteInRow(row, note, done) {
    row.insertAdjacentHTML("beforeend", '<textarea rows="1"></textarea>'
      + '<button type="button" class="note-cancel">' + esc(tx("common.cancel", "取消")) + '</button>'
      + '<button type="button" class="note-save">' + esc(tx("common.save", "保存")) + '</button>');
    const input = row.querySelector("textarea"), save = row.querySelector(".note-save");
    input.setAttribute("aria-label", tx("notes.edit", "编辑批注"));
    input.value = note.edit;
    input.oninput = () => {
      note.edit = input.value;
      save.disabled = !note.edit.trim();
      grow(input);
    };
    const finish = () => {
      if (!input.value.trim()) return;
      note.body = input.value.trim();
      done();
    };
    row.querySelector(".note-cancel").onclick = done;
    save.onclick = finish;
    bindNoteKeys(input, finish, { cancel: done });
    input.oninput();
  }

  function renderReplyNotes(form, notes, change, focusIndex) {
    form._unmarkNotes?.();
    form._unmarkNotes = null;
    const old = form.querySelector(".reply-notes");
    const scroll = focusIndex != null ? old.querySelector("ol").scrollTop : 0;
    old?.remove();
    if (!notes.length) return;
    const thread = $(form.id === "composer" ? "#thread" : form.id === "x-composer" ? "#x-thread" : "#super-thread");
    const focusNote = notes[focusIndex];
    const order = new Map(notes.map(n => [n, replyNoteMessage(thread, n)]));
    notes.sort((a, b) => {
      const x = order.get(a), y = order.get(b);
      if (a.file || b.file) return Number(!!a.file) - Number(!!b.file);
      if (!x || !y) return Number(!!x) - Number(!!y);
      if (x === y) return a.start - b.start;
      return x.compareDocumentPosition(y) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1;
    });
    const panel = document.createElement("details");
    panel.className = "reply-notes";
    panel.open = true;
    panel.innerHTML = '<summary>' + ICON_RE_CHEV + esc(tx("notes.count", "{n} 条批注", { n: notes.length })) + '</summary>'
      + '<button type="button" class="note-clear">' + esc(tx("notes.clear", "全部移除")) + '</button><ol></ol>';
    const clear = panel.querySelector(".note-clear"), list = panel.querySelector("ol");
    clear.disabled = notes.some(n => n.edit != null);
    clear.onclick = () => change([]);
    const box = form.querySelector(".cbox"), plan = box.querySelector(".plan");
    if (plan) plan.after(panel);
    else box.prepend(panel);
    const rows = notes.map((n, i) => {
      const row = document.createElement("li");
      list.append(row);
      row.innerHTML = '<button type="button" class="note-jump"><span class="note-num">' + (i + 1) + '</span>'
        + '<span class="note-quote"></span><span class="note-body"></span></button>';
      const quote = row.querySelector(".note-quote"), jump = row.querySelector(".note-jump");
      quote.title = quote.textContent = n.quote;
      jump.setAttribute("aria-label", tx("calico.citeAria", "{label}，跳转到历史消息", { label: [i + 1, n.quote, n.body].join(" ") }));
      if (n.edit != null) {
        editNoteInRow(row, n, () => {
          delete n.edit;
          change(notes, i);
        });
      } else {
        row.querySelector(".note-body").textContent = n.body;
        row.insertAdjacentHTML("beforeend", '<button type="button" class="note-edit">' + PROJ_EDIT_SVG + '</button>'
          + '<button type="button" class="note-remove">' + ICON_X + '</button>');
        const edit = row.querySelector(".note-edit"), remove = row.querySelector(".note-remove");
        edit.setAttribute("aria-label", edit.title = tx("notes.edit", "编辑批注"));
        edit.disabled = clear.disabled;
        edit.onclick = () => {
          n.edit = n.body;
          change(notes, i);
        };
        remove.setAttribute("aria-label", remove.title = tx("notes.remove", "移除批注"));
        remove.onclick = () => change(notes.filter(item => item !== n));
      }
      return row;
    });
    form._unmarkNotes = markReplyNotes(thread, notes, rows);
    if (focusNote) {
      list.scrollTop = scroll;
      const row = rows[notes.indexOf(focusNote)], input = row.querySelector("textarea");
      (input || row.querySelector(".note-edit")).focus({ preventScroll: true });
      input?.setSelectionRange(input.value.length, input.value.length);
      row.scrollIntoView({ block: "nearest" });
    }
  }

  // Unsent notes live in this page alone: closing it asks first. The second column and a side chat go with the window.
  (() => {
    const win = SPLIT_PAGE || SIDE_PAGE ? window.top : window;
    // A link to an app (lark:, mailto:) leaves the page where it is, though the browser asks all the same.
    document.addEventListener("click", (e) => {
      const a = e.target?.closest?.("a[href]");
      if (a && !/^(?:https?|blob|data):/i.test(a.href)) win.calicoAppLinkAt = Date.now();
    }, true);
    const ask = (e) => {
      if (Date.now() - win.calicoAppLinkAt < 1000) return;
      if (![superComposerCtrl, paneComposer, xComposer].some((c) => c?.hasNotes())) return;
      e.preventDefault();
      e.returnValue = true; // browsers before preventDefault counted
    };
    win.addEventListener?.("beforeunload", ask);
    if (win !== window) addEventListener("pagehide", () => win.removeEventListener("beforeunload", ask));
  })();
