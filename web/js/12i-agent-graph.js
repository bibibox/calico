  // ───────────────────────────── a personal chat's sub-agents, as branches
  // In a card of their own under the one beside the chat (12d), drawn as commits are: the main agent's line runs down the
  // left, each sub-agent is a branch off its maker's, and joins it again once done. Its row says what it is doing, else
  // what it answered; a message between two of them is a dot along the lines. A click opens one's process.
  const GRAPH_LANES = [12, 28, 44, 60], GRAPH_ROW = 44, GRAPH_BAR = 28; // the lines' x, a sub-agent's height, any other row's
  const GRAPH_LIVE = 4, GRAPH_OVER = 3; // how many running, and how many over, show before the rest fold

  function mountGraph(card) {
    const box = card.graph = card.rail?.querySelector?.(".sess-subs");
    forgetGraph(card);
    box?.addEventListener("click", (e) => {
      const b = e.target.closest?.("button");
      if (b?.dataset.fold) {
        card.open[b.dataset.fold] = !card.open[b.dataset.fold];
        drawGraph(card, true);
      } else if (b) openSessSub(card, b.dataset.sub);
    });
  }
  // Another log's: the lines drawn, the messages seen, how each stood and what they last said.
  function forgetGraph(card) {
    card.graphHTML = "";
    card.graphWays = card.subNotes = card.subWas = null;
    card.subSays = new Map();
  }

  // How one stands here: one never finished on a log that has ended is just over.
  function subStands(card, s) {
    return s.status === "running" && sessEnded(card) ? "over" : s.status;
  }
  // Who shows, in the order they came, each under its maker (of; d: how deep), or under the next one up that shows. Many
  // running: the first ones, till unfolded; many over: the latest, with those that failed since my last message.
  function graphRows(card) {
    const came = (s) => s.started_at || s.changed_at || Number.MAX_VALUE;
    const all = [...card.ov.subagents].sort((a, b) => came(a) - came(b) || (a.id < b.id ? -1 : 1)), byId = new Map(all.map((s) => [s.id, s]));
    const live = all.filter((s) => subStands(card, s) === "running"), over = all.filter((s) => !live.includes(s)).sort((a, b) => (b.changed_at || 0) - (a.changed_at || 0));
    const few = over.filter((s, i) => !i || sessStandsOut(card, s));
    const folds = { live: live.length > GRAPH_LIVE + 1, over: over.length > GRAPH_OVER && over.length > few.length + 1 }; // a row for one more takes as much as that one
    const shown = new Set([...(folds.live && !card.open.live ? live.slice(0, GRAPH_LIVE) : live), ...(folds.over && !card.open.over ? few : over)]);
    const under = new Map();
    for (const s of shown) {
      let of = byId.get(s.parent);
      for (let i = 0; of && !shown.has(of) && i < all.length; i++) of = byId.get(of.parent);
      const by = shown.has(of) ? of.id : "";
      under.set(by, [...(under.get(by) || []), s]);
    }
    const rows = [], last = GRAPH_LANES.length - 2;
    // ponytail: past the last lane they stand beside their maker, all under its own; more lanes leave the words too little
    const put = (id, d, of) => {
      for (const s of (under.get(id) || []).sort((a, b) => all.indexOf(a) - all.indexOf(b))) {
        rows.push({ s, d, of });
        put(s.id, Math.min(d + 1, last), d < last ? s.id : of);
      }
    };
    put("", 0, "");
    const hid = { live: live.filter((s) => !shown.has(s)).length, over: over.filter((s) => !shown.has(s)).length };
    return { rows, folds, hid };
  }
  // The lines of rows, each with its y, and the way from the main agent to each: a path's d.
  function graphLines(rows, stands, h) {
    const [L0] = GRAPH_LANES, lines = [], dots = [`<circle class="ag-dot is-main" cx="${L0}" cy="14" r="4.5"/>`], ways = new Map([["", `M${L0} 14V14`]]);
    rows.forEach((r, i) => { // the last of those it made, and theirs
      let j = i;
      while (rows[j + 1]?.d > r.d) j++;
      r.end = rows[j];
    });
    const joins = (r) => { // where it starts back and where it is there: of several that join where the same row ends, the innermost first
      const at = rows.filter((x) => x.end === r.end && stands(x.s) === "done").reverse(), one = 21 / at.length, top = r.end.y + 19 + one * at.indexOf(r);
      return [top, top + one];
    };
    rows.forEach((r) => {
      const { s, y, d, end } = r, P = GRAPH_LANES[d], X = GRAPH_LANES[d + 1], N = y + 14, st = stands(s), cls = `ag-line is-${esc(st)}`, of = `data-of="${esc(s.id)}"`;
      const kid = rows.findLast((x) => x.of === s.id), from = kid ? kid.y - 4 : N + 5, branch = `V${y - 4}C${P} ${y + 7} ${X} ${y + 1} ${X} ${N - 5}`;
      ways.set(s.id, ways.get(r.of) + branch);
      lines.push(`<path class="${cls} ag-off" ${of} pathLength="1" d="M${P} ${y - 4}${branch}"/>`);
      const on = kid && !["running", "done"].includes(st) && stands(kid.s) === "done" ? joins(kid)[1] : from; // one that failed goes on till what it made is back
      if (kid) lines.push(`<path class="${cls}" d="M${X} ${N + 5}V${on}"/>`);
      if (st === "running") lines.push(`<path class="${cls} ag-tail" d="M${X} ${from + 4}V${end.y + 40}"/>`);
      else if (st === "done") {
        const [top, back] = joins(r), mid = (top + back) / 2;
        lines.push(`<path class="${cls} ag-join" ${of} pathLength="1" d="M${X} ${from}V${top}C${X} ${mid} ${P} ${mid} ${P} ${back}"/>`);
      }
      dots.push(st === "error" ? `<path class="ag-x" d="M${X - 3.5} ${N - 3.5}l7 7m0-7-7 7"/>` : st === "stopped" ? `<rect class="ag-dot" x="${X - 3.8}" y="${N - 3.8}" width="7.6" height="7.6" rx="1.5"/>`
        : `<circle class="ag-dot is-${esc(st)}" cx="${X}" cy="${N}" r="4"/>`);
    });
    lines.unshift(`<path class="ag-line is-main" d="M${L0} 14V${h}"/>`);
    return { svg: `<svg aria-hidden="true">${lines.join("")}${dots.join("")}</svg>`, ways };
  }
  function graphHTML(card) {
    const { rows, folds, hid } = graphRows(card), stands = (s) => subStands(card, s), pad = (d) => `style="padding-left:${GRAPH_LANES[d + 1] + 12}px"`;
    let y = GRAPH_BAR + (folds.over ? GRAPH_BAR : 0);
    for (const r of rows) { r.y = y; y += GRAPH_ROW; }
    const { svg, ways } = graphLines(rows, stands, folds.live ? y + 14 : y - 4);
    const fold = (what, more, less) => (!folds[what] ? "" : `<li class="ag-fold is-${what}"><button type="button" class="ag-row" data-fold="${what}" aria-expanded="${!hid[what]}" ${pad(0)}><i aria-hidden="true"></i>`
      + `<span class="ag-name">${esc(hid[what] ? more(hid[what]) : less)}${hid[what] ? '<span aria-hidden="true"> ›</span>' : ""}</span></button></li>`);
    const row = ({ s, d }) => {
      const says = [sessSubStatus(s.status, sessEnded(card)), s.type !== s.name && s.type, s.background && tx("sess.subBackground", "后台")].filter(Boolean).join(" · ");
      const tip = [subName(s), says, s.status === "done" && s.answer].filter(Boolean).join("\n");
      return `<li><button type="button" class="ag-row is-sub is-${esc(stands(s))}" data-sub="${esc(s.id)}" title="${esc(tip)}" ${pad(d)}>`
        + `<span class="ag-top"><span class="ag-name">${esc(subName(s))}</span><time></time></span><span class="ag-says"></span></button></li>`;
    };
    return { ways, html: `<h3 class="sc-title"><span>${esc(tx("sess.subs", "子 agent"))}</span><span>${card.ov.subagents.length}</span></h3><div class="sc-list">${svg}<ol>`
      + `<li class="ag-row" data-sub=""><span class="ag-name">${esc(tx("subs.main", "主 agent"))}</span><span class="ag-says"></span></li>`
      + fold("over", (n) => tx("subs.older", "更早的 {n} 个已结束", { n }), tx("subs.lessOver", "收起已结束的")) + rows.map(row).join("") + fold("live", (n) => tx("subs.more", "还有 {n} 个在忙", { n }), tx("common.collapse", "收起")) + "</ol></div>" };
  }

  // Draws them as the hub last told of them: with the same ones standing the same, only what each says is written anew.
  // folded: I folded or unfolded some, where the list was; else it keeps to its end, the latest there.
  function drawGraph(card, folded = false) {
    const box = card.graph;
    if (!box) return;
    const none = card.root.hidden || !card.ov?.subagents?.length;
    box.hidden = none;
    if (none) {
      card.graphHTML = box.innerHTML = "";
      if (card.ov?.v && !card.ov.subagents?.length) { card.subWas ||= new Map(); card.subNotes ||= new Set(); } // a log with none: the first to come is new
      return;
    }
    const was = card.subWas, notes = subMail(card), seen = !document.hidden && box.getClientRects().length > 0;
    const { html, ways } = graphHTML(card);
    if (html !== card.graphHTML) {
      const old = box.querySelector(".sc-list"), at = old?.scrollTop || 0, toEnd = !folded && (!old || old.scrollHeight - old.clientHeight - at < 4);
      const f = box.contains(document.activeElement) ? { ...document.activeElement.dataset } : null, sent = box.querySelectorAll(".ag-mail"); // on their way: they go on
      card.graphWays = ways;
      box.innerHTML = card.graphHTML = html;
      const list = box.querySelector(".sc-list");
      box.querySelector("svg").append(...sent);
      list.scrollTop = toEnd ? list.scrollHeight : at;
      if (f) [...box.querySelectorAll("button")].find((b) => (f.fold ? b.dataset.fold === f.fold : b.dataset.sub === f.sub))?.focus({ preventScroll: true });
      if (was && seen) { // one just made branches off, one just done joins
        const now = new Map(card.ov.subagents.map((s) => [s.id, s.status]));
        for (const p of box.querySelectorAll("[data-of]")) {
          const id = p.dataset.of;
          p.classList.toggle("is-new", p.matches(".ag-off") ? !was.has(id) : was.get(id) === "running" && now.get(id) === "done");
        }
      }
    }
    writeGraph(card);
    if (seen) notes.forEach((n, i) => setTimeout(sendSubNote, i * 700 + (n.done ? 500 : 0), card, n, card.subSays)); // one done joins first
  }

  const subName = (s) => s?.name || s?.type || s?.id || "";
  // What a text says first, past a heading it opens with. A line all in bold is one when it is a few words: a sentence
  // may well be the verdict.
  function subGist(text) {
    const heading = /^\s*(#{1,6}\s|\*\*[^*。.!！?？，,、：:；;—]{1,24}[:：]?\*\*[:：]?\s*$)/;
    const lines = String(text || "").split("\n").filter((l) => l.trim()), i = lines.findIndex((l) => !heading.test(l));
    return firstCleanThreadLine(lines.slice(Math.max(i, 0)).join("\n"));
  }
  // What one is doing, by its latest call; none yet: thinking.
  function subDoing(d) {
    const file = (p) => p.split("/").filter(Boolean).pop() || p, t = d?.what || "";
    if (!d || !t) return tlPhasePhrase(d && { category: d.category });
    switch (d.category) {
      case "read": return tx("subs.read", "正在读 {t}", { t: file(t) });
      case "edit": return tx("subs.edit", "正在改 {t}", { t: file(t) });
      case "search": return tx("subs.search", "正在搜索 {t}", { t });
      case "web": return tx("subs.web", "正在查 {t}", { t });
      case "subagent": return tx("subs.hand", "交给 {t}", { t });
      case "command": return t; // what it says the command does, or the command
    }
    return tlPhasePhrase(d);
  }
  // Under each name: what it is doing and for how long, or what it answered (how it ended, when not with an answer) and
  // when; for a moment, a message it just got.
  function writeGraph(card) {
    const all = card.ov.subagents, subs = new Map(all.map((s) => [s.id, s])), busy = all.filter((s) => subStands(card, s) === "running").length;
    const rest = all.some((s) => s.status !== "done") ? tx("subs.rest", "都停下了") : all.length === 1 ? sessSubStatus("done") : tx("subs.allDone", "都做完了");
    for (const row of card.graph.querySelectorAll("[data-sub]")) {
      const line = row.querySelector(".ag-says"), s = subs.get(row.dataset.sub), say = card.subSays.get(row.dataset.sub), time = row.querySelector("time");
      const on = !!s && subStands(card, s) === "running";
      line.classList.toggle("is-said", !!say);
      setText(line, say || (!s ? (busy ? tx("subs.busy", "{n} 个在忙", { n: busy }) : rest) : on ? subDoing(s.doing) : s.status === "done" && subGist(s.answer) || sessSubStatus(s.status, sessEnded(card))));
      if (!s) continue;
      const since = on ? s.changed_at || s.started_at || 0 : 0;
      if (since) time.dataset.since = since;
      else delete time.dataset.since;
      setText(time, since ? tlFormatDurMs(Math.max(Date.now() - since, 1000)) : s.status === "running" ? "" : formatCalendarTimeCompact(s.changed_at || s.started_at));
    }
  }

  // ── a message between two of them: a dot along the lines, then what it says under the one that got it
  const SUB_NEWS_MS = 120000;
  // Those new since the last read, the answers of those done since among them, and new indeed: one resumed has its log
  // read anew, and I may have been away; an answer sent as a message is told once. At a log's first read all it has are old.
  function subMail(card) {
    const notes = card.ov.notes || [], seen = card.subNotes, was = card.subWas, isNew = (at) => Date.now() - at < SUB_NEWS_MS;
    card.subNotes = new Set(notes.map((n) => n.id));
    card.subWas = new Map(card.ov.subagents.map((s) => [s.id, s.status]));
    if (!seen) return [];
    const answers = card.ov.subagents.filter((s) => s.status === "done" && s.answer && was.get(s.id) === "running" && isNew(s.changed_at) && !notes.some((n) => n.from === s.id && n.text === s.answer));
    return [...notes.filter((n) => !seen.has(n.id) && isNew(n.at)), ...answers.map((s) => ({ from: s.id, to: card.subWas.has(s.parent) ? s.parent : "", text: s.answer, at: s.changed_at, done: true }))]
      .sort((a, b) => a.at - b.at).slice(-3);
  }
  // The points of the way between two of them, each by its own from the main agent: back to where they part, then on.
  function graphWay(a, b) {
    const points = (d) => {
      const p = document.createElementNS("http://www.w3.org/2000/svg", "path"), out = [];
      p.setAttribute("d", d);
      for (let i = 0, n = p.getTotalLength(); i <= n; i += 3) out.push(p.getPointAtLength(i));
      return out;
    };
    const from = points(a), to = points(b);
    let k = 0;
    while (k < from.length - 1 && k < to.length - 1 && Math.hypot(from[k + 1].x - to[k + 1].x, from[k + 1].y - to[k + 1].y) < 1) k++;
    return [...from.slice(k).reverse(), ...to.slice(k)];
  }
  // said: the log's own subSays, another's once the chat reads another log.
  function sendSubNote(card, note, said) {
    const from = note.from || "", to = note.to || "", ov = card.ov;
    if (said !== card.subSays || !ov?.subagents || !card.graphWays) return;
    const name = subName(ov.subagents.find((s) => s.id === from)), text = subGist(note.text); // none for one Codex logs encrypted: only whether it is new work
    const says = from ? (text ? tx("subs.from", "{name}：{text}", { name, text }) : note.task ? tx("subs.fromTask", "{name} 派来新任务", { name }) : tx("subs.fromOne", "{name} 发来消息", { name }))
      : text ? tx("subs.got", "收到：{text}", { text }) : note.task ? tx("subs.gotTask", "接到新任务") : tx("subs.gotOne", "收到补充说明");
    const land = () => {
      if (said !== card.subSays || !card.ov?.subagents) return;
      said.set(to, says);
      writeGraph(card);
      setTimeout(() => {
        if (said.get(to) !== says) return;
        said.delete(to);
        if (said === card.subSays && card.ov?.subagents) writeGraph(card);
      }, 3200);
    };
    const a = card.graphWays.get(from), b = card.graphWays.get(to), svg = card.graph.querySelector("svg");
    if (!a || !b || !svg || prefersReducedMotion()) return land(); // one of them folded: no line to it
    const dot = document.createElementNS("http://www.w3.org/2000/svg", "circle");
    dot.setAttribute("r", "4");
    dot.setAttribute("class", "ag-mail");
    svg.append(dot);
    dot.animate(graphWay(a, b).map((p) => ({ transform: `translate(${p.x}px, ${p.y}px)` })), { duration: 760, easing: "ease-in-out", fill: "both" }).finished.then(() => { dot.remove(); land(); }, () => dot.remove());
  }
