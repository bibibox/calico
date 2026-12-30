  // Reply comments stay in the draft as plain data, including across pane/history and split-window changes.
  // The agent gets one ordinary message with the excerpts in reading order and the composer's text last.
  function replyNotesMessage(notes, text) {
    const parts = notes.map(({ quote, body }) => {
      const lines = quote.split("\n").map((s) => s ? "> " + s.replace(/^( {0,3})>/, "$1\\>") : ">");
      return lines.join("\n") + "\n\n" + body;
    });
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

  function editReplyNote(note, rect, save) {
    const pop = document.createElement("dialog");
    pop.className = "note-pop";
    const title = tx("notes.write", "写下批注…");
    const modSend = prefs.sendKey() === "mod";
    const hint = modSend ? tx("notes.modKeys", "⌘/Ctrl + Enter 添加，⌘/Ctrl + Shift + Enter 直接发送")
      : tx("notes.keys", "Enter 添加，⌘/Ctrl + Enter 直接发送");
    pop.setAttribute("aria-label", tx("notes.label", "批注"));
    pop.innerHTML = '<blockquote></blockquote><textarea autofocus rows="2"></textarea><footer>'
      + '<button type="button" class="note-cancel">' + esc(tx("common.cancel", "取消")) + '</button>'
      + '<button type="button" class="note-save">' + esc(note.body ? tx("common.save", "保存") : tx("notes.add", "添加批注")) + '</button></footer>';
    const input = pop.querySelector("textarea"), add = pop.querySelector(".note-save");
    pop.querySelector("blockquote").textContent = note.quote;
    input.placeholder = title;
    input.setAttribute("aria-label", title);
    input.value = note.body || "";
    const ime = trackIME(input);
    if (!note.body) add.title = hint;
    const place = () => {
      const vv = window.visualViewport, x = vv?.offsetLeft || 0, y = vv?.offsetTop || 0;
      const w = vv?.width || innerWidth, h = vv?.height || innerHeight;
      const top = rect.bottom + 8 + pop.offsetHeight <= h + y ? rect.bottom + 8 : rect.top - pop.offsetHeight - 8;
      pop.style.left = Math.max(x + 10, Math.min(x + w - pop.offsetWidth - 10, rect.left)) + "px";
      pop.style.top = Math.max(y + 10, Math.min(y + h - pop.offsetHeight - 10, top)) + "px";
      add.disabled = !input.value.trim();
    };
    const finish = (now) => {
      const body = input.value.trim();
      if (!body || !pop.open) return;
      pop.close();
      save({ ...note, body }, now);
    };
    pop.querySelector(".note-cancel").onclick = () => pop.close();
    add.onclick = () => finish(false);
    input.oninput = place;
    input.onkeydown = (e) => {
      e.stopPropagation();
      if (e.key !== "Enter" || isIMEComposing(e, ime)) return;
      if (isPostCompositionSafariEnter(e, ime)) { e.preventDefault(); return; }
      const mod = e.metaKey || e.ctrlKey;
      if (note.body ? e.shiftKey : modSend ? !mod : e.shiftKey) return;
      e.preventDefault();
      if (!e.repeat) finish(!note.body && mod && (!modSend || e.shiftKey));
    };
    pop.onclose = () => {
      window.visualViewport?.removeEventListener("resize", place);
      window.visualViewport?.removeEventListener("scroll", place);
      pop.remove();
    };
    document.body.append(pop);
    pop.showModal();
    window.visualViewport?.addEventListener("resize", place);
    window.visualViewport?.addEventListener("scroll", place);
    place();
    input.setSelectionRange(input.value.length, input.value.length);
  }

  function replyNoteMessage(thread, note) {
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
    const marks = CSS.highlights && new Highlight(), hot = marks && new Highlight();
    const name = "notes-" + thread.id;
    CSS.highlights?.set(name, marks);
    CSS.highlights?.set(name + "-hot", hot);
    const badges = rows.map((row, i) => {
      const badge = document.createElement("button");
      badge.type = "button";
      badge.textContent = i + 1;
      badge.title = notes[i].body;
      badge.onclick = () => row.querySelector(".note-body").click();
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
      row.querySelector(".note-quote").onclick = async () => {
        const n = notes[i], card = sessCards.find(c => c.thread === thread);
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
      CSS.highlights?.delete(name);
      CSS.highlights?.delete(name + "-hot");
    };
  }

  function renderReplyNotes(form, notes, change) {
    form._unmarkNotes?.();
    form._unmarkNotes = null;
    form.querySelector(".reply-notes")?.remove();
    if (!notes.length) return;
    const thread = $(form.id === "composer" ? "#thread" : form.id === "x-composer" ? "#x-thread" : "#super-thread");
    const order = new Map(notes.map(n => [n, replyNoteMessage(thread, n)]));
    notes.sort((a, b) => {
      const x = order.get(a), y = order.get(b);
      if (!x || !y) return Number(!!x) - Number(!!y);
      if (x === y) return a.start - b.start;
      return x.compareDocumentPosition(y) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1;
    });
    const panel = document.createElement("details");
    panel.className = "reply-notes";
    panel.open = true;
    panel.innerHTML = '<summary>' + esc(tx("notes.count", "{n} 条批注", { n: notes.length })) + '</summary>'
      + '<button type="button" class="note-clear">' + esc(tx("notes.clear", "全部移除")) + '</button><ol></ol>';
    panel.querySelector(".note-clear").onclick = () => change([]);
    const list = panel.querySelector("ol");
    const rows = notes.map((n, i) => {
      const row = document.createElement("li");
      row.innerHTML = '<span>' + (i + 1) + '</span><div><button type="button" class="note-quote"></button>'
        + '<button type="button" class="note-body"></button></div><button type="button" class="note-remove">×</button>';
      const quote = row.querySelector(".note-quote"), body = row.querySelector(".note-body"), remove = row.querySelector(".note-remove");
      quote.title = quote.textContent = n.quote;
      body.textContent = n.body;
      body.title = tx("notes.edit", "编辑批注");
      body.onclick = () => editReplyNote(n, body.getBoundingClientRect(), (updated) => {
        if (panel.isConnected) change(notes.map(item => item === n ? updated : item));
      });
      remove.setAttribute("aria-label", tx("notes.remove", "移除批注"));
      remove.onclick = () => change(notes.filter(item => item !== n));
      list.append(row);
      return row;
    });
    form.querySelector(".cbox").prepend(panel);
    form._unmarkNotes = markReplyNotes(thread, notes, rows);
  }
