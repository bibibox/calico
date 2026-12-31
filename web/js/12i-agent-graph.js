  // ───────────────────────────── a personal chat's sub-agents, as cats on branches
  // In a card of their own under the one beside the chat (12d): the main agent's line runs down the left, each sub-agent
  // out at work is a cat's head on a branch off its maker's; done, it is back on that line, asleep. Its row says what it
  // is doing, else what it answered; a message between two of them is a fish along the lines, and so is an answer I have
  // not read yet, before it. A click opens one's process.
  const GRAPH_LANES = [12, 28, 44, 60], GRAPH_TURN = 8; // the lines' x, and how far before a head its branch turns off: into its cheek
  const GRAPH_ROW = 44, GRAPH_BAR = 28; // a sub-agent's height, any other row's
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
    box?.addEventListener("animationend", (e) => { // else again each time the rail comes back; a word coming in ends none of them
      if (e.animationName !== "ag-say") e.target.closest?.(".is-new, .is-moved, .is-fed")?.classList.remove("is-new", "is-moved", "is-fed");
    });
  }
  // Another log's: the lines drawn, the messages seen, how each stood and what they last said.
  function forgetGraph(card) {
    card.graphHTML = "";
    card.graphWays = card.graphAt = card.subNotes = card.subWas = null;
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
    const awaits = new Set(); // those with one they made, or theirs, still running, shown or not
    for (const s of live) for (let p = s.parent; p && !awaits.has(p); p = byId.get(p)?.parent) awaits.add(p);
    return { rows, folds, hid, awaits };
  }
  // A head by how one stands: eyes open at work, shut once done, its ears aside when it failed, an outline when stopped.
  const CAT_EARS = ["M-6.5 1-6.2-6.4-1.3-3.7Z", "M6.5 1 6.2-6.4 1.3-3.7Z"], CAT_EARS_BAD = ["M-6.7 1-8.5-5-2.1-4.2Z", "M6.7 1 8.5-5 2.1-4.2Z"];
  const CAT_LIDS = {
    done: "M-4.7.7q1.5 1.6 3 0M1.7.7q1.5 1.6 3 0", error: "M-4.6-.8l2.4 1.8-2.4 1.8M4.6-.8 2.2 1l2.4 1.8", stopped: "M-4.6 1.1h2.6M2 1.1h2.6",
  };
  const CAT_FISH = '<path d="M10.5 16 3.6 10.2C5.3 14 5.3 18 3.6 21.8ZM28 16C23.5 8.6 14.5 8.4 9.6 16c4.9 7.6 13.9 7.4 18.4 0Z"/><circle cx="22.4" cy="14.4" r="1.7"/>'; // the send button's (05e)
  // One whose text is sealed: a tin.
  const CAT_TIN = '<path class="ag-tin" d="M-7-3.8v7.2C-7 5-3.9 6 0 6s7-1 7-2.6v-7.2Z"/><path d="M-7-1.6v4C-7 4-3.9 5 0 5s7-1 7-2.6v-4C7 0 3.9 1 0 1S-7 0-7-1.6Z"/><ellipse class="ag-lid" cy="-3.8" rx="7" ry="2.3"/>';
  // id: whose, "" the main agent; none for those of a fold.
  function graphCat(st, x, y, id, k = 1, resting = false) {
    if (st === "over") st = "stopped"; // never finished on a log that has ended: how it ended is not told
    const [l, r] = st === "error" ? CAT_EARS_BAD : CAT_EARS;
    const lids = resting ? CAT_LIDS.done : CAT_LIDS[st];
    return `<g class="ag-cat is-${esc(st)}"${id === undefined ? "" : ` data-of="${esc(id)}"`} transform="translate(${x} ${y}) scale(${k})"><g>`
      + (st === "stopped" ? '<path class="ag-rim" d="M-6.7 1-6.3-6.4-2.3-4.3Q0-4.9 2.3-4.3L6.3-6.4 6.7 1A6.7 5.6 0 0 1-6.7 1Z"/>'
        : `<path class="ag-ear" d="${l}"/><path class="ag-ear" d="${r}"/><ellipse class="ag-face" cy="1" rx="6.7" ry="5.6"/>`)
      + (lids ? `<path class="ag-lids" d="${lids}"/>` : '<path class="ag-eyes" d="M-3.1 0v1.7M3.1 0v1.7"/>') + "</g></g>";
  }
  // Down a line and off it, a quarter of a circle, to the head at x, y.
  const graphTurn = (x, y) => `V${y - GRAPH_TURN}a${GRAPH_TURN} ${GRAPH_TURN} 0 0 0 ${GRAPH_TURN} ${GRAPH_TURN}H${x}`;
  // The lines of rows, each with its y, and the way from the main agent to each: a path's d. The main agent's goes down
  // to h, else to the last off it. One done stays out on its branch while one it made still runs, or when its maker is
  // back too, to show whose it is.
  function graphLines(rows, stands, awaits, h, resting) {
    const top = { lane: 0, last: 14 }, at = new Map([["", top]]), ways = new Map([["", `M${GRAPH_LANES[0]} 14V14`]]);
    const path = (st, d, more = '"') => `<path class="ag-line is-${esc(st)}${more} d="${d}"/>`;
    let branches = "", cats = "";
    for (const r of rows) {
      const up = at.get(r.of), id = r.s.id, st = stands(r.s), P = GRAPH_LANES[up.lane], N = r.y + 14, off = (kind) => ` ${kind}" data-of="${esc(id)}" pathLength="1"`;
      r.home = st === "done" && !up.home && !awaits.has(id);
      r.lane = up.lane + (r.home ? 0 : 1);
      const X = GRAPH_LANES[r.lane];
      up.last = r.home ? N : N - GRAPH_TURN; // how far its maker's line goes
      at.set(id, r);
      ways.set(id, ways.get(r.of) + (r.home ? `V${N}` : graphTurn(X, N)));
      branches += r.home ? path(st, `M${P} ${N - GRAPH_TURN}${graphTurn(P + 16, N)}`, off("ag-back")) : path(st, `M${P} ${N - GRAPH_TURN}${graphTurn(X, N)}`, off("ag-off"));
      cats += graphCat(st, X, N, id);
    }
    const stems = rows.filter((r) => r.last).reverse().map((r) => path(stands(r.s), `M${GRAPH_LANES[r.lane]} ${r.y + 14}V${r.last}`)); // a maker's over those of the ones it made
    return { ways, svg: `<svg aria-hidden="true">${path("main", `M${GRAPH_LANES[0]} 14V${h || top.last}`)}${stems.join("")}${branches}${cats}${graphCat("main", GRAPH_LANES[0], 14, "", 1.06, resting)}</svg>` };
  }
  function graphHTML(card) {
    const { rows, folds, hid, awaits } = graphRows(card), stands = (s) => subStands(card, s), pad = (x) => `style="padding-left:${x}px"`, [L0, L1] = GRAPH_LANES;
    const read = subsRead(), fresh = new Set(card.ov.subagents.filter((s) => subFresh(card, s, read)).map((s) => s.id));
    const fish = `<svg class="ag-fish" viewBox="2.6 8 26.4 16" role="img" aria-label="${esc(tx("subs.fresh", "还没看过"))}">${CAT_FISH}</svg>`;
    let y = GRAPH_BAR + (folds.over ? GRAPH_BAR : 0);
    for (const r of rows) { r.y = y; y += GRAPH_ROW; }
    const { svg, ways } = graphLines(rows, stands, awaits, folds.live && y, !card.mainAwake && card.ov.subagents.every((s) => s.status === "done"));
    // Two small heads for those folded, over a piece of the lines of its own: this row stays in reach as the rest scrolls by.
    const fold = (what, st, x, line, more, less) => (!folds[what] ? "" : `<li class="ag-fold is-${what}"><svg aria-hidden="true">${line}${graphCat(st, x - 5, 14, undefined, 0.56)}${graphCat(st, x + 5, 14, undefined, 0.56)}</svg>`
      + `<button type="button" class="ag-row" data-fold="${what}" aria-expanded="${!hid[what]}" ${pad(x + 15)}>`
      + `<span class="ag-name">${esc(hid[what] ? more(hid[what]) : less)}${hid[what] ? '<span aria-hidden="true"> ›</span>' : ""}</span>${what === "over" && [...fresh].some((id) => !rows.some((r) => r.s.id === id)) ? fish : ""}</button></li>`);
    const row = ({ s, lane }) => {
      const says = [sessSubStatus(s.status, sessEnded(card)), s.type !== s.name && s.type, s.background && tx("sess.subBackground", "后台")].filter(Boolean).join(" · ");
      const tip = [subName(s), says, s.status === "done" && s.answer].filter(Boolean).join("\n"), line = '<span class="ag-says"></span>';
      return `<li><button type="button" class="ag-row is-sub is-${esc(stands(s))}${fresh.has(s.id) ? " is-fresh" : ""}" data-sub="${esc(s.id)}" title="${esc(tip)}" ${pad(GRAPH_LANES[lane] + 14)} data-of="${esc(s.id)}">`
        + `<span class="ag-top"><span class="ag-name">${esc(subName(s))}</span><time></time></span>${fresh.has(s.id) ? `<span class="ag-top">${fish}${line}</span>` : line}</button></li>`;
    };
    return { ways, lanes: new Map(rows.map((r) => [r.s.id, GRAPH_LANES[r.lane]])), html: `<h3 class="sc-title"><span>${esc(tx("sess.subs", "子 agent"))}</span><span>${card.ov.subagents.length}</span></h3><div class="sc-list">${svg}<ol>`
      + `<li class="ag-row" data-sub=""><span class="ag-name">${esc(tx("subs.main", "主 agent"))}</span><span class="ag-says"></span></li>`
      + fold("over", "done", L0, `<path class="ag-line" d="M${L0} 0V${GRAPH_BAR}"/>`, (n) => tx("subs.older", "更早的 {n} 个已结束", { n }), tx("subs.lessOver", "收起已结束的")) + rows.map(row).join("")
      + fold("live", "running", L1, `<path class="ag-line" d="M${L0} 0V6"/><path class="ag-line is-running" d="M${L0} 6${graphTurn(L1, 14)}"/>`, (n) => tx("subs.more", "还有 {n} 个在忙", { n }), tx("common.collapse", "收起")) + "</ol></div>" };
  }

  // Its answer came since my last message, and I have not opened it. On a log that has ended none is.
  // Known by what it answered, as far as the hub tells it: when it ended may be told anew. One resumed that says the very
  // same again stays read.
  const subReadKey = (s) => s.id + ":" + hashField(s.answer);
  function subsRead() {
    const v = store.get("subsRead", []);
    return Array.isArray(v) ? v : [];
  }
  function subFresh(card, s, read) {
    return s.status === "done" && !!s.answer && !sessEnded(card) && (s.changed_at || 0) >= (card.ov.turns?.at(-1)?.started_at || 0) && !read.includes(subReadKey(s));
  }
  // ponytail: kept in this browser alone, the last 200; on the hub if another device is to know too
  function readSub(s) {
    const read = subsRead(), k = subReadKey(s);
    if (s.status !== "done" || read.includes(k)) return false;
    store.set("subsRead", [...read, k].slice(-200));
    return true;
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
    const open = sessSubOpen(card);
    if (open) card.ov.subagents.filter((s) => s.id === open.id).forEach(readSub); // done while its process is open beside the chat
    const was = card.subWas, notes = subMail(card), seen = !document.hidden && box.getClientRects().length > 0;
    const { html, ways, lanes } = graphHTML(card), from = !folded && seen && card.graphAt; // each one's lane, as last drawn
    card.graphAt = lanes;
    if (html !== card.graphHTML) {
      const old = box.querySelector(".sc-list"), top = old?.scrollTop || 0, toEnd = !folded && (!old || old.scrollHeight - old.clientHeight - top < 4);
      const f = box.contains(document.activeElement) ? { ...document.activeElement.dataset } : null, sent = box.querySelectorAll(".ag-mail"); // on their way: they go on
      card.graphWays = ways;
      box.innerHTML = card.graphHTML = html;
      const list = box.querySelector(".sc-list");
      box.querySelector("svg").append(...sent);
      list.scrollTop = toEnd ? list.scrollHeight : top;
      if (f) [...box.querySelectorAll("button")].find((b) => (f.fold ? b.dataset.fold === f.fold : b.dataset.sub === f.sub))?.focus({ preventScroll: true });
      for (const p of was && seen ? box.querySelectorAll("[data-of]") : []) { // one just made branches off, one that failed shivers, and one in another lane, as when done, walks there
        const id = p.dataset.of, dx = from && from.has(id) ? from.get(id) - lanes.get(id) : 0;
        p.classList.toggle("is-new", p.matches(".ag-back") ? dx > 0 : p.matches(".ag-cat.is-error") ? was.get(id) === "running" : !!id && !was.has(id));
        p.classList.toggle("is-moved", !!dx);
        p.style.setProperty("--dx", dx + "px");
      }
    }
    writeGraph(card);
    if (seen) notes.forEach((n, i) => setTimeout(sendSubNote, i * 700 + (n.done ? 500 : 0), card, n, card.subSays)); // one done is back first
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

  // ── a message between two of them: a fish along the lines, then what it says under the one that got it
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
    if (said !== card.subSays || !ov?.subagents || !card.graphWays || document.hidden || !card.graph.getClientRects().length) return;
    const name = subName(ov.subagents.find((s) => s.id === from)), text = subGist(note.text); // none for one Codex logs encrypted: only whether it is new work
    const says = from ? (text ? tx("subs.from", "{name}：{text}", { name, text }) : note.task ? tx("subs.fromTask", "{name} 派来新任务", { name }) : tx("subs.fromOne", "{name} 发来消息", { name }))
      : text ? tx("subs.got", "收到：{text}", { text }) : note.task ? tx("subs.gotTask", "接到新任务") : tx("subs.gotOne", "收到补充说明");
    const land = () => {
      if (said !== card.subSays || !card.ov?.subagents) return;
      said.set(to, says);
      writeGraph(card);
      [...card.graph.querySelectorAll(".ag-cat")].find((c) => c.dataset.of === to)?.classList.add("is-fed");
      setTimeout(() => {
        if (said.get(to) !== says) return;
        said.delete(to);
        if (said === card.subSays && card.ov?.subagents) writeGraph(card);
      }, 3200);
    };
    const a = card.graphWays.get(from), b = card.graphWays.get(to), svg = card.graph.querySelector("svg");
    if (!a || !b || !svg || prefersReducedMotion()) return land(); // one of them folded: no line to it
    const fish = document.createElementNS("http://www.w3.org/2000/svg", "g"), way = graphWay(a, b);
    fish.setAttribute("class", "ag-mail");
    fish.innerHTML = text ? `<g transform="scale(.62) translate(-16 -16)">${CAT_FISH}</g>` : `<g transform="scale(.86)">${CAT_TIN}</g>`;
    fish.style.offsetPath = `path("M${way.map((p) => `${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join("L")}")`;
    fish.style.offsetRotate = text ? "auto" : "0deg";
    svg.append(fish);
    const far = (at, k, offset) => ({ offsetDistance: at + "%", transform: `scale(${k})`, ...(offset && { offset }) }); // not the scale property, which would scale the way too
    fish.animate([far(0, 0.3), far(14, 1, 0.16), far(88, 1, 0.86), far(100, 0.3)],
      { duration: Math.min(1500, 480 + way.length * 10), easing: "ease-in-out", fill: "both" }).finished.then(() => { fish.remove(); land(); }, () => fish.remove());
  }
