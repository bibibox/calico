  // ───────────────────────────── a personal chat's sub-agents, as cats on the edge of their card
  // In a card of their own under the one beside the chat (12d). On its top edge sits the main agent's cat, then one for
  // each sub-agent out at work, those it made beside it as kittens; once done it walks over to the right and curls up. The
  // card has a row for each: what it is doing, else what it answered. A message between two of them is a fish over their
  // heads, or a tin along the edge, and so is an answer I have not read yet, before it. A click on a row or a cat opens
  // its process.
  const GRAPH_LIVE = 4, GRAPH_OVER = 3; // how many running, and how many over, show before the rest fold
  // In the cats' picture: the edge's y, the main cat's x and that of the last one asleep, how close two may sit, and how
  // many out at work do.
  const SILL_Y = 40, SILL_L = 28, SILL_R = 228, SILL_GAP = 12, SILL_MOST = 12;

  function mountGraph(card) {
    const box = card.graph = card.rail?.querySelector?.(".sess-subs");
    if (box) {
      box.innerHTML = '<svg class="ag-sill" aria-hidden="true"></svg><div class="sc-sec"></div>'; // the cats stay as the rows are drawn anew: they walk
      card.sill = box.querySelector(".ag-sill");
      card.subRows = box.querySelector(".sc-sec");
    }
    forgetGraph(card);
    box?.addEventListener("click", (e) => {
      const b = e.target.closest?.("button, .ag-cat");
      if (b?.dataset.fold) {
        card.open[b.dataset.fold] = !card.open[b.dataset.fold];
        drawGraph(card, true);
      } else if (b) openSessSub(card, b.dataset.sub);
    });
    // Pointing at a row lights up its cat, and at a cat its row.
    const point = (id) => {
      box.classList.toggle("is-pointed", card.cats.has(id));
      for (const el of box.querySelectorAll(".ag-cat, .ag-row")) el.classList.toggle("is-lit", !!id && el.dataset.sub === id);
    };
    box?.addEventListener("mouseover", (e) => point(e.target.closest?.("button, .ag-cat")?.dataset.sub));
    box?.addEventListener("mouseleave", () => point());
    const over = (e) => { // else again each time the rail comes back
      const k = { "ag-rise": "is-new", "ag-step": "is-walk", "ag-shiver": "is-hurt", "ag-twitch": "is-fed" }[e.animationName];
      if (k) e.target.closest?.("." + k)?.classList.remove(k);
    };
    box?.addEventListener("animationend", over);
    box?.addEventListener("animationcancel", (e) => { if (!box.getClientRects().length) over(e); }); // cut short as the rail goes, not by steps counted anew
  }
  // Another log's: the cats, the messages seen, how each stood and what they last said.
  function forgetGraph(card) {
    card.graphHTML = "";
    card.subNotes = card.subWas = null;
    card.subSays = new Map();
    clearCats(card);
  }
  function clearCats(card) {
    card.cats = new Map(); // by whose, "" the main agent's: its element, its seat (x), its size (k), how it stands (st), and its last way there: from where, there by when (by), for how long (ms), on its feet or not (steps)
    if (card.sill) card.sill.innerHTML = "";
  }

  // How one stands here: one never finished on a log that has ended is just over.
  function subStands(card, s) {
    return s.status === "running" && sessEnded(card) ? "over" : s.status;
  }
  // All of them, in the order they came.
  function subsCame(card) {
    const came = (s) => s.started_at || s.changed_at || Number.MAX_VALUE;
    return [...card.ov.subagents].sort((a, b) => came(a) - came(b) || (a.id < b.id ? -1 : 1));
  }
  // Those of all that show, each after its maker, or after the next one up that shows (of; "" none).
  function underMakers(all, shown) {
    const byId = new Map(all.map((s) => [s.id, s])), under = new Map(), rows = [];
    for (const s of all) {
      if (!shown.has(s)) continue;
      let of = byId.get(s.parent);
      for (let i = 0; of && !shown.has(of) && i < all.length; i++) of = byId.get(of.parent);
      const by = shown.has(of) ? of.id : "";
      under.set(by, [...(under.get(by) || []), s]);
    }
    const put = (of) => { for (const s of under.get(of) || []) { rows.push({ s, of }); put(s.id); } };
    put("");
    return rows;
  }
  // Who has a row. Many running: the first ones, till unfolded; many over: the latest, with those that failed since my
  // last message.
  function graphRows(card) {
    const all = subsCame(card), live = all.filter((s) => subStands(card, s) === "running"), over = all.filter((s) => !live.includes(s)).sort((a, b) => (b.changed_at || 0) - (a.changed_at || 0));
    const few = over.filter((s, i) => !i || sessStandsOut(card, s));
    const folds = { live: live.length > GRAPH_LIVE + 1, over: over.length > GRAPH_OVER && over.length > few.length + 1 }; // a row for one more takes as much as that one
    const shown = new Set([...(folds.live && !card.open.live ? live.slice(0, GRAPH_LIVE) : live), ...(folds.over && !card.open.over ? few : over)]);
    const hid = { live: live.filter((s) => !shown.has(s)).length, over: over.filter((s) => !shown.has(s)).length };
    return { rows: underMakers(all, shown).map((r) => r.s), folds, hid };
  }
  // Who sits where on the edge, by id. From the left the main agent's, then those that stand out, closer together when
  // many, and those at work before any that failed when too many; from the right the rest, the first to come outermost, as
  // many of the last to end as there is room for.
  function graphSeats(card) {
    const all = subsCame(card), ids = new Set(all.map((s) => s.id)), up = all.filter((s) => sessStandsOut(card, s));
    const out = underMakers(all, new Set([...up].sort((a, b) => (b.status === "running") - (a.status === "running")).slice(0, SILL_MOST)));
    const over = all.filter((s) => !up.includes(s)), room = SILL_R - SILL_L;
    const seats = new Map([["", { x: SILL_L, k: 1.3 }]]), sit = (s, x) => seats.set(s.id, { x: Math.round(x * 10) / 10, k: ids.has(s.parent) ? 0.78 : 1.1 });
    let far = 0;
    const at = out.map((r) => far += r.of ? 21 : 32), fit = Math.min(1, (room - (over.length && 26 + SILL_GAP * Math.min(over.length - 1, 3))) / (far || 1));
    out.forEach((r, i) => sit(r.s, SILL_L + at[i] * fit));
    const left = room - far * fit - 26, last = new Set([...over].sort((a, b) => (b.changed_at || 0) - (a.changed_at || 0)).slice(0, 1 + Math.max(0, Math.floor(left / SILL_GAP))));
    const gap = Math.min(30, left / Math.max(1, last.size - 1));
    over.filter((s) => last.has(s)).forEach((s, i) => sit(s, SILL_R - i * gap));
    return seats;
  }

  // A cat on its seat at 0, 0, with all it may show by how it stands: eyes open at work, its ears aside when it failed, an
  // outline when stopped, curled up once done.
  const CAT = '<title></title><g class="ag-hop"><path class="ag-tail" d="M5-1.5q6 1 4.5 7.5-.8 3.6-3.6 2.6"/><path class="ag-tail ag-bristle" d="M6-2Q12-5 10.5-15"/>'
    + '<path class="ag-sit" d="M-6.6 0C-7.4-8-4.5-12 0-12S7.4-8 6.6 0Z"/><path class="ag-curl" d="M11 0C12-7 5-9.5-1-9.5-9-9.5-12.5-5-11.5 0Z"/><path class="ag-zz" d="M10-16h3.2L10-12.4h3.2"/>'
    + '<g class="ag-head"><g class="ag-ears"><path d="M-6.5 1-6.2-6.4-1.3-3.7Z"/><path d="M6.5 1 6.2-6.4 1.3-3.7Z"/></g><g class="ag-ears ag-aside"><path d="M-6.7 1-8.5-5-2.1-4.2Z"/><path d="M6.7 1 8.5-5 2.1-4.2Z"/></g>'
    + '<ellipse class="ag-face" cy="1" rx="6.7" ry="5.6"/><g class="ag-look"><path class="ag-eyes" d="M-3.1 0v1.7M3.1 0v1.7"/></g><path class="ag-lids ag-shut" d="M-4.7.7q1.5 1.6 3 0M1.7.7q1.5 1.6 3 0"/>'
    + '<path class="ag-lids ag-wince" d="M-4.6-.8l2.4 1.8-2.4 1.8M4.6-.8 2.2 1l2.4 1.8"/><path class="ag-lids ag-flat" d="M-4.6 1.1h2.6M2 1.1h2.6"/></g></g>';
  const CAT_FISH = '<path d="M10.5 16 3.6 10.2C5.3 14 5.3 18 3.6 21.8ZM28 16C23.5 8.6 14.5 8.4 9.6 16c4.9 7.6 13.9 7.4 18.4 0Z"/><circle cx="22.4" cy="14.4" r="1.7"/>'; // the send button's (05e)
  // One whose text is sealed: a tin.
  const CAT_TIN = '<path class="ag-tin" d="M-7-3.8v7.2C-7 5-3.9 6 0 6s7-1 7-2.6v-7.2Z"/><path d="M-7-1.6v4C-7 4-3.9 5 0 5s7-1 7-2.6v-4C7 0 3.9 1 0 1S-7 0-7-1.6Z"/><ellipse class="ag-lid" cy="-3.8" rx="7" ry="2.3"/>';
  const svgG = () => document.createElementNS("http://www.w3.org/2000/svg", "g");

  // Where a cat is by now, and whether it is on its way.
  function catAt(c) {
    const left = Math.max(0, Math.min(1, (c.by - Date.now()) / c.ms));
    return { x: c.x + (c.from - c.x) * left, going: left > 0 && left < 1 };
  }
  // Seats the cats as they stand now. Seen (was: how each stood, null when I do not see them): one just made rises from
  // behind the edge, one that failed shivers, and one with another seat walks there, or slides over in its sleep. One
  // just done goes once its answer is off (waits: after how many seconds, by id), and the others make room only then.
  function seatCats(card, was, waits) {
    const all = subsCame(card), seats = graphSeats(card), cats = card.cats, done = all.filter((s) => s.status === "done");
    const last = done.reduce((a, b) => ((b.changed_at || 0) > (a?.changed_at || 0) ? b : a), done[0]), rests = !card.mainAwake && done.length === all.length;
    for (const [id, c] of cats) if (!seats.has(id)) { c.el.remove(); cats.delete(id); }
    const off = (s) => was && s.status === "done" && cats.has(s.id) && cats.get(s.id).st !== "done" && waits.get(s.id) || 0, hold = Math.max(0, ...all.map(off));
    let next = null; // those that came later lie over those before: no head under another's back
    for (const s of [null, ...all].reverse()) {
      const id = s ? s.id : "", seat = seats.get(id);
      if (!seat) continue;
      const stands = s ? subStands(card, s) : "main", st = stands === "over" ? "stopped" : stands; // never finished on a log that has ended: how it ended is not told
      let c = cats.get(id);
      const made = !c;
      if (made) {
        cats.set(id, c = { el: svgG(), ...seat, st, from: seat.x, by: 0, ms: 1 });
        c.el.innerHTML = CAT;
        c.el.dataset.sub = id;
        c.el.classList.add("ag-cat", "is-" + st);
        c.el.classList.toggle("is-new", !!was && !!s && !was.has(id));
        c.el.style.setProperty("--d", `${-(cats.size * 0.7) % 3}s`);
        card.sill.insertBefore(c.el, next);
      }
      const { el } = c, moves = seat.x !== c.x, turned = st !== c.st;
      if (made || moves || turned || seat.k !== c.k) {
        const { x: from, going } = catAt(c), to = (x, k) => `translate(${x}px, ${SILL_Y}px) scale(${k})`;
        const walk = was && moves ? Math.min(1.8, Math.max(0.3, Math.abs(seat.x - from) / 80)) : 0, wait = going ? 0 : s && off(s) || hold;
        if (going && moves) { // sent elsewhere on its way, it goes on from there at once, its steps counted anew
          el.classList.remove("is-walk");
          el.style.transition = "none";
          el.style.transform = to(from, c.k);
          void el.getBoundingClientRect();
          el.style.transition = "";
        }
        if (moves) Object.assign(c, { from, by: walk && Date.now() + (wait + walk) * 1000, ms: walk * 1000 || 1, steps: turned || st !== "done" || going && c.steps });
        el.style.setProperty("--w", wait + "s");
        el.style.setProperty("--t", walk + "s");
        el.style.setProperty("--n", Math.max(1, Math.round(walk / 0.25)));
        el.style.transform = to(seat.x, seat.k);
        if (walk && c.steps) el.classList.add("is-walk");
        if (turned) el.classList.replace("is-" + c.st, "is-" + st);
        if (was && turned && st === "error") el.classList.add("is-hurt");
        Object.assign(c, seat, { st });
      }
      el.classList.toggle("is-last", !!s && s === last);
      el.classList.toggle("is-resting", !s && rests);
      setText(el.querySelector("title"), s ? subName(s) : "");
      next = el;
    }
  }
  function graphHTML(card) {
    const { rows, folds, hid } = graphRows(card), subs = card.ov.subagents, names = new Map(subs.map((s) => [s.id, subName(s)]));
    const read = subsRead(), fresh = new Set(subs.filter((s) => subFresh(card, s, read)));
    const fish = `<svg class="ag-fish" viewBox="2.6 8 26.4 16" role="img" aria-label="${esc(tx("subs.fresh", "还没看过"))}">${CAT_FISH}</svg>`;
    const fold = (what, more, less) => (!folds[what] ? "" : `<li class="ag-fold is-${what}"><button type="button" class="ag-row" data-fold="${what}" aria-expanded="${!hid[what]}">`
      + `<span class="ag-name">${esc(hid[what] ? more(hid[what]) : less)}${hid[what] ? '<span aria-hidden="true"> ›</span>' : ""}</span>${what === "over" && [...fresh].some((s) => !rows.includes(s)) ? fish : ""}</button></li>`);
    const row = (s) => {
      const by = names.get(s.parent), says = [sessSubStatus(s.status, sessEnded(card)), s.type !== s.name && s.type, s.background && tx("sess.subBackground", "后台"), by && tx("subs.by", "{name} 派出", { name: by })].filter(Boolean).join(" · ");
      const tip = [subName(s), says, s.status === "done" && s.answer].filter(Boolean).join("\n"), line = '<span class="ag-says"></span>';
      return `<li><button type="button" class="ag-row is-sub is-${esc(subStands(card, s))}${fresh.has(s) ? " is-fresh" : ""}" data-sub="${esc(s.id)}" title="${esc(tip)}">`
        + `<span class="ag-top"><span class="ag-name">${esc(subName(s))}</span><time></time></span>${fresh.has(s) ? `<span class="ag-top">${fish}${line}</span>` : line}</button></li>`;
    };
    return `<h3 class="sc-title" data-sub=""><span>${esc(tx("sess.subs", "子 agent"))}</span><span>${subs.length}</span><span class="ag-says"></span></h3><div class="sc-list"><ol>`
      + fold("over", (n) => tx("subs.older", "更早的 {n} 个已结束", { n }), tx("subs.lessOver", "收起已结束的")) + rows.map(row).join("")
      + fold("live", (n) => tx("subs.more", "还有 {n} 个在忙", { n }), tx("common.collapse", "收起")) + "</ol></div>";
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
    const box = card.graph, body = card.subRows;
    if (!box) return;
    const none = card.root.hidden || !card.ov?.subagents?.length;
    box.hidden = none;
    if (none) {
      card.graphHTML = body.innerHTML = "";
      clearCats(card);
      if (card.ov?.v && !card.ov.subagents?.length) { card.subWas ||= new Map(); card.subNotes ||= new Set(); } // a log with none: the first to come is new
      return;
    }
    const open = sessSubOpen(card);
    if (open) card.ov.subagents.filter((s) => s.id === open.id).forEach(readSub); // done while its process is open beside the chat
    const was = card.subWas, seen = !document.hidden && box.getClientRects().length > 0;
    const notes = subMail(card).map((n) => { const c = card.cats.get(n.from || ""); return { ...n, x: c && catAt(c).x }; }); // sent from where it still is
    seatCats(card, seen ? was : null, new Map(notes.map((n, i) => [n.from, i * 0.7 + 0.4])));
    const html = graphHTML(card);
    if (html !== card.graphHTML) {
      const old = body.querySelector(".sc-list"), top = old?.scrollTop || 0, toEnd = !folded && (!old || old.scrollHeight - old.clientHeight - top < 4);
      const f = body.contains(document.activeElement) ? { ...document.activeElement.dataset } : null;
      body.innerHTML = card.graphHTML = html;
      const list = body.querySelector(".sc-list");
      list.scrollTop = toEnd ? list.scrollHeight : top;
      if (f) [...body.querySelectorAll("button")].find((b) => (f.fold ? b.dataset.fold === f.fold : b.dataset.sub === f.sub))?.focus({ preventScroll: true });
    }
    writeGraph(card);
    if (seen) notes.forEach((n, i) => setTimeout(sendSubNote, i * 700, card, n, card.subSays));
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
    for (const row of card.subRows.querySelectorAll("[data-sub]")) {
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

  // ── a message between two of them: a fish from one to the other, then what it says under the one that got it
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
  // said: the log's own subSays, another's once the chat reads another log.
  function sendSubNote(card, note, said) {
    const from = note.from || "", to = note.to || "", ov = card.ov;
    if (said !== card.subSays || !ov?.subagents || document.hidden || !card.graph.getClientRects().length) return;
    const name = subName(ov.subagents.find((s) => s.id === from)), text = subGist(note.text); // none for one Codex logs encrypted: only whether it is new work
    const says = from ? (text ? tx("subs.from", "{name}：{text}", { name, text }) : note.task ? tx("subs.fromTask", "{name} 派来新任务", { name }) : tx("subs.fromOne", "{name} 发来消息", { name }))
      : text ? tx("subs.got", "收到：{text}", { text }) : note.task ? tx("subs.gotTask", "接到新任务") : tx("subs.gotOne", "收到补充说明");
    const land = () => {
      if (said !== card.subSays || !card.ov?.subagents) return;
      said.set(to, says);
      writeGraph(card);
      card.cats.get(to)?.el.classList.add("is-fed");
      setTimeout(() => {
        if (said.get(to) !== says) return;
        said.delete(to);
        if (said === card.subSays && card.ov?.subagents) writeGraph(card);
      }, 3200);
    };
    const a = card.cats.get(from), b = card.cats.get(to);
    if (!a || !b || a === b || prefersReducedMotion()) return land(); // one of them has no seat
    // A fish leaps over their heads; a tin slides along the edge, and those in its way hop over it.
    const x0 = note.x ?? a.x, x1 = b.x, len = Math.abs(x1 - x0), y0 = SILL_Y - 25 * a.k, y1 = SILL_Y - (b.st === "done" ? 16 : 25) * b.k;
    const way = text ? `M${x0} ${y0}Q${(x0 + x1) / 2} ${Math.min(y0, y1) - Math.min(16, 4 + len / 12)} ${x1} ${y1}` : `M${x0} ${SILL_Y - 5}H${x1}`;
    const time = { duration: Math.min(1500, 650 + len * 6), easing: text ? "ease-in-out" : "linear" }, g = svgG();
    g.innerHTML = text ? `<path class="ag-trail" d="${way}"/><g class="ag-mail"><g transform="scale(.66 ${x1 < x0 ? -0.66 : 0.66}) translate(-16 -16)">${CAT_FISH}</g></g>` : `<g class="ag-mail"><g transform="scale(.8)">${CAT_TIN}</g></g>`;
    card.sill.append(g);
    const mail = g.lastChild, at = (far, size) => ({ offsetDistance: far + "%", transform: `scale(${size})`, offset: far / 100 }); // not the scale property, which would scale the way too
    mail.style.offsetPath = `path("${way}")`;
    mail.style.offsetRotate = text ? "auto" : "0deg";
    mail.animate([at(0, 0.3), at(14, 1), at(86, 1), at(100, 0.3)], { ...time, fill: "both" }).finished.then(() => { g.remove(); land(); }, () => g.remove());
    for (const c of card.cats.values()) {
      if (c.st !== "running" && c.st !== "main") continue;
      const look = (x, offset) => ({ transform: `translate(${Math.max(-1.5, Math.min(1.5, (x - c.x) / 16))}px, ${text ? -1 : 0.8}px)`, offset }), on = (c.x - x0) / (x1 - x0);
      c.el.querySelector(".ag-look").animate([{ transform: "none" }, look(x0, 0.14), look(x1, 0.86), { transform: "none" }], time);
      if (!text && c !== a && c !== b && on > 0 && on < 1) c.el.querySelector(".ag-hop").animate([{ transform: "none" }, { transform: "translateY(-11px)", easing: "ease-in" }, { transform: "none" }], { duration: 420, delay: Math.max(0, on * time.duration - 210), easing: "ease-out" });
    }
  }
