  // ───────────────────────────── a personal chat's sub-agents, as cats
  // At the foot of the rail beside the chat (12d), as the send button has it (05e): a cat is an agent, a fish a message.
  // The main agent sits on top of a cat tree; each sub-agent running, or ended badly since my last message, has a shelf
  // under it, one a sub-agent made a small one on its maker's. Done, they sleep on the pad. A click opens one's process.
  const CAT_COATS = ["ginger", "blue", "ragdoll", "black", "silver"]; // the main agent's is calico
  const CAT_POSES = { running: "sit", error: "puff", stopped: "back" };
  const CAT_MARKS = {
    calico: '<path class="c-d" d="M23.4 38c.4-4.6 2.6-7.6 5.6-8.6.4 3 .3 6-.5 8.6Z"/>',
    ginger: '<path class="c-m" d="M12.9 29.5h3M12.4 33.4h3.2M27.1 29.5h-3M27.6 33.4h-3.2"/>',
    silver: '<path class="c-m" d="M12.9 30h2.6M27.1 30h-2.6"/>',
  };
  const CAT_BROWS = {
    ginger: '<path class="c-m" d="M20 6.9v3.2M16.7 7.6l.5 2.6M23.3 7.6l-.5 2.6"/>', silver: '<path class="c-m" d="M17.8 7.2l.4 2.4M22.2 7.2l-.4 2.4"/>',
    ragdoll: '<ellipse class="c-d" cx="20" cy="16.4" rx="7.6" ry="5.4" opacity=".34"/>',
  };
  const CAT_BACKS = {
    calico: '<path class="c-d" d="M27 6.1c5 .8 9.6 3.4 11.4 6.9-3.6 1.6-9.6.4-11.4-6.9Z"/>',
    ginger: '<path class="c-m" d="M23 6.6v3.4M27.4 7.2l-.6 3.2M31.4 8.8l-1.2 2.8"/>', silver: '<path class="c-m" d="M23 6.6v3.4M27.4 7.2l-.6 3.2"/>',
  };
  const CAT_EYES = '<g class="c-eyes"><rect class="c-y" x="14.9" y="13" width="2.7" height="4.4" rx="1.35"/><rect class="c-y" x="22.4" y="13" width="2.7" height="4.4" rx="1.35"/></g>';
  const CAT_FISH = '<path d="M10.5 16 3.6 10.2C5.3 14 5.3 18 3.6 21.8ZM28 16C23.5 8.6 14.5 8.4 9.6 16c4.9 7.6 13.9 7.4 18.4 0Z"/><circle cx="22.4" cy="14.4" r="1.5"/>';
  // pose: sit, back (turned away: stopped), puff (its fur up: failed), curl (asleep) or peek (a head alone). n sets its
  // breath and tail off from the others'; id: whose it is, asleep on the pad.
  function catSVG(coat, pose, n = 0, style = "", id = "") {
    const svg = (box, body) => `<svg class="cat is-${coat}" viewBox="${box}" style="--w:${(-n * 0.7).toFixed(1)}s;${style}"${id && ` data-heap="${esc(id)}"`} aria-hidden="true">${body}</svg>`;
    const ears = (a, b) => `<path class="c-e" d="${a}"/><path class="c-e is-2" d="${b}"/>`, brow = CAT_BROWS[coat] || "", mark = CAT_MARKS[coat] || "";
    const head = (face) => `<g class="c-head">${ears("M10.9 13 11.2 4.8 17.6 8.4Z", "M29.1 13 28.8 4.8 22.4 8.4Z")}<ellipse class="c-b" cx="20" cy="15" rx="10.4" ry="8.9"/>${brow}${face}</g>`;
    if (pose === "peek") return svg("8 2 24 18", head(CAT_EYES));
    if (pose === "curl") {
      return svg("0 0 40 24", `<g class="c-curl"><ellipse class="c-b" cx="23" cy="14.6" rx="16" ry="9"/>${CAT_BACKS[coat] || ""}${ears("M3.8 11.6 4.4 5.2 9.4 8.2Z", "M18.2 11.6 17.6 5.2 12.6 8.2Z")}`
        + '<ellipse class="c-b" cx="11" cy="14.4" rx="8.4" ry="7.2"/><path class="c-shut" d="M6 15q1.5 1.5 3 0M13 15q1.5 1.5 3 0"/><path class="c-tail" d="M37.4 17.4C35 22.6 26 22.9 18.6 22"/></g>');
    }
    if (pose === "puff") {
      return svg("2 .6 38 38", '<path class="c-brush" d="M29 36 38 34.6 34.6 31 40 28.4 35.4 25 40 21 34.8 18.8 37 14 31.4 17.4 29.6 25Z"/>'
        + '<path class="c-b" d="M8.4 38 5 34.4 9 32.6 5.4 28.6 10.2 27.4 8.2 22.6 14 23.4 20 18.6 26 23.4 31.8 22.6 29.8 27.4 34.6 28.6 31 32.6 35 34.4 31.6 38Z"/>'
        + `<g class="c-head">${ears("M11.6 13.4 3.4 11.6 12.6 7.8Z", "M28.4 13.4 36.6 11.6 27.4 7.8Z")}<path class="c-b" d="M9.6 15 8 11.6 11.6 10.6 11.4 6.8 15.4 8 17.4 4.4 20 7 22.6 4.4 24.6 8 28.6 6.8 28.4 10.6 32 11.6 30.4 15c.4 5-4.4 9-10.4 9S9.2 20 9.6 15Z"/>${brow}`
        + '<g class="c-stare"><circle cx="15.8" cy="14.6" r="3"/><circle cx="24.2" cy="14.6" r="3"/></g><g class="c-pupils"><circle cx="15.8" cy="14.6" r="1.2"/><circle cx="24.2" cy="14.6" r="1.2"/></g><ellipse class="c-cry" cx="20" cy="20.4" rx="2" ry="1.7"/></g>');
    }
    const back = pose === "back";
    return svg("5 3.4 35 35", '<path class="c-tail" d="M28 35.6C36.6 36.4 38 28.6 34.4 24.2"/><path class="c-b" d="M11.2 38C8.8 28.6 13.4 20 20 20s11.2 8.6 8.8 18Z"/>'
      + (back ? mark : `<ellipse class="c-l" cx="20" cy="30.2" rx="3.9" ry="5.4"/>${mark}<ellipse class="c-l" cx="16.3" cy="37" rx="2.8" ry="1.7"/><ellipse class="c-l" cx="23.7" cy="37" rx="2.8" ry="1.7"/>`) + head(back ? "" : CAT_EYES));
  }

  function mountCats(card) {
    const box = card.tree = card.rail?.querySelector?.(".cat-tree");
    forgetCats(card);
    if (!box) return;
    box.addEventListener("click", (e) => {
      const b = e.target.closest?.("button");
      if (b?.dataset.fold) {
        card.open[b.dataset.fold] = !card.open[b.dataset.fold];
        drawCats(card);
      } else if (b) openSessSub(card, b.dataset.cat);
    });
    if (typeof ResizeObserver === "function") new ResizeObserver(() => { if (catRoom(card) !== card.catRoom) drawCats(card); }).observe(card.rail);
  }
  // Another log's: its cats, the messages seen and what they last said.
  function forgetCats(card) {
    card.cats = new Map(); // id → its place in the order they came, which is its coat and its place on the tree
    card.catNotes = null;
    card.catShape = "";
    card.catSays = new Map();
  }
  // The shelves the rail has room for.
  function catRoom(card) {
    const h = card.rail.clientHeight;
    return h < 620 ? 2 : h < 740 ? 3 : 4;
  }

  // Who is where: on the shelves in the order they came (s, and k: 1 on its maker's), behind them for want of room, and
  // on the pad, the latest first.
  function catPlaces(card, open, room) {
    const came = (s) => s.started_at || s.changed_at || Number.MAX_VALUE;
    const all = [...card.ov.subagents].sort((a, b) => came(a) - came(b));
    for (const s of all) if (!card.cats.has(s.id)) card.cats.set(s.id, card.cats.size);
    all.sort((a, b) => card.cats.get(a.id) - card.cats.get(b.id));
    const up = new Map(all.filter((s) => sessStandsOut(card, s, ["error", "stopped"])).map((s) => [s.id, s]));
    const maker = (s) => { // the one on a shelf of its own it comes from
      let top = "";
      for (let p = s.parent, i = 0; up.has(p) && p !== s.id && i < up.size; p = up.get(p).parent, i++) top = p;
      return top;
    };
    const rows = [];
    for (const s of up.values()) if (!maker(s)) rows.push({ s, k: 0 }, ...[...up.values()].filter((x) => maker(x) === s.id).map((x) => ({ s: x, k: 1 })));
    const fits = rows.length <= room + 1; // a row for one more takes as much as that one
    const shelves = fits || open ? rows : rows.slice(0, room);
    let left = false;
    shelves.forEach((r, i) => { // left and right by turns; one that made others at the right, where they hang
      if (!r.k) { left = !left && !shelves[i + 1]?.k; r.at = left ? "l" : "r"; } else r.at = "sub";
    });
    const pad = all.filter((s) => !up.has(s.id)).sort((a, b) => (b.changed_at || 0) - (a.changed_at || 0));
    return { shelves, hid: rows.slice(shelves.length).map((r) => r.s), pad, folds: !fits };
  }

  // Draws the cats as the hub last told of them: the same ones in the same places keep their elements, and so their
  // motion, with only what they are doing written anew.
  function drawCats(card) {
    const box = card.tree;
    if (!box) return;
    const none = card.root.hidden || !card.ov?.subagents?.length;
    box.hidden = none;
    if (none) { card.catShape = ""; box.innerHTML = ""; return; }
    const room = card.catRoom = catRoom(card), slept = !!card.open.slept;
    const at = catPlaces(card, !!card.open.more, room), key = (s) => [s.id, s.status, s.name];
    const shape = JSON.stringify([curLang(), sessEnded(card), slept, at.folds, at.shelves.map((r) => [r.at, ...key(r.s)]), at.hid.map(key), at.pad.map((s) => [...key(s), s.changed_at])]);
    const notes = catMail(card);
    if (shape !== card.catShape) {
      const was = new Map([...box.querySelectorAll(".ct-row.is-running")].map((r) => [r.dataset.cat, r.querySelector(".cat").getBoundingClientRect()]));
      const f = box.contains(document.activeElement) ? { ...document.activeElement.dataset } : null;
      const tops = [...box.querySelectorAll(".ct-list")].map((l) => l.scrollTop);
      card.catShape = shape;
      box.innerHTML = catTreeHTML(card, at, slept);
      box.querySelectorAll(".ct-list").forEach((l, i) => { l.scrollTop = tops[i] || 0; });
      if (f) [...box.querySelectorAll("button")].find((b) => (f.fold ? b.dataset.fold === f.fold : b.dataset.cat === f.cat))?.focus({ preventScroll: true });
      for (const s of at.pad) if (was.has(s.id)) catToPad(box, was.get(s.id), s.id);
    }
    writeCats(card);
    if (!document.hidden && box.getClientRects().length) notes.forEach((n, i) => setTimeout(sendCatFish, i * 700, card, n, card.catSays));
  }

  const catName = (s) => s?.name || s?.type || s?.id || "";
  function catTreeHTML(card, { shelves, hid, pad, folds }, slept) {
    const n = (s) => card.cats.get(s.id), coat = (s) => CAT_COATS[n(s) % CAT_COATS.length], ended = sessEnded(card);
    const tip = (s) => [catName(s), [sessSubStatus(s.status, ended), s.type !== s.name && s.type, s.background && tx("sess.subBackground", "后台")].filter(Boolean).join(" · ")].join("\n");
    const btn = (s, cls) => `<button type="button" class="ct-row ${cls}" data-cat="${esc(s.id)}" title="${esc(tip(s))}">`;
    const text = (name) => `<span class="ct-text"><span class="ct-name">${name}</span><span class="ct-doing"><span></span><time></time></span></span>`;
    const rows = shelves.map(({ s, at }) => `<li>${btn(s, `at-${at} is-${esc(s.status)}`)}${at === "sub" ? '<span class="ct-arm"></span>' : ""}<span class="ct-shelf"></span>`
      + `${catSVG(coat(s), CAT_POSES[s.status] || "sit", n(s))}${text(esc(catName(s)))}</button></li>`).join("");
    const fold = (what, open, inner, cls = "") => `<button type="button" class="ct-row ${cls}" data-fold="${what}" aria-expanded="${open}">${inner}</button>`;
    const chev = '<span class="ct-chev" aria-hidden="true">›</span>', less = esc(tx("common.collapse", "收起"));
    const more = !folds ? "" : !hid.length ? fold("more", true, `<span class="ct-text"><span class="ct-name">${less}</span></span>`, "ct-more is-open")
      : fold("more", false, `<span class="ct-shelf"></span>${hid.slice(0, 3).map((s, i) => catSVG(coat(s), "peek", n(s), `left:${46 + i * 11}px`)).join("")}<span class="ct-text"><span class="ct-name">${esc(tx("cats.more", "还有 {n} 个", { n: hid.length }))}${chev}</span></span>`, "ct-more");
    const list = slept && pad.length > 1 ? `<ol class="ct-list">${pad.map((s) => `<li>${btn(s, "ct-slept")}${catSVG(coat(s), "curl", n(s))}<span class="ct-name">${esc(catName(s))}</span>`
      + `<time>${esc(s.status === "done" ? formatCalendarTimeCompact(s.changed_at || s.started_at) : sessSubStatus(s.status, ended))}</time></button></li>`).join("")}</ol>` : "";
    return (shelves.length ? `<span class="ct-post"></span><div class="ct-row ct-top${shelves.concat(hid.map((s) => ({ s }))).some((r) => r.s.status === "running") ? " is-running" : ""}" data-cat=""><span class="ct-shelf"></span>${catSVG("calico", "sit", 3)}`
      + `<span class="ct-text"><h3>${esc(tx("sess.subs", "子 agent"))}<span>${card.ov.subagents.length}</span></h3><span class="ct-doing"><span></span><time></time></span></span></div>` : "")
      + `<div class="ct-mid"><ol class="ct-list">${rows}</ol>${more}${list}</div>` + catPadHTML(card, pad, shelves.length > 0, list, { coat, n, btn, text, fold, chev, less, ended });
  }
  // The pad on the floor: up to three asleep on it, and how many; one alone by its name.
  function catPadHTML(card, pad, tree, list, { coat, n, btn, text, fold, chev, less, ended }) {
    const heap = list ? [] : pad.slice(0, 3).reverse(), lefts = [[26], [8, 42], [0, 50, 25]][heap.length - 1] || [];
    const cats = heap.map((s, i) => catSVG(coat(s), "curl", n(s), `left:${lefts[i]}px;bottom:${heap.length === 3 && i === 2 ? 23 : 11}px`, s.id)).join("")
      + (heap.length ? `<span class="ct-z" style="left:${[21, 3, 20][heap.length - 1]}px;top:${heap.length > 2 ? -5 : 7}px" aria-hidden="true">z</span>` : "");
    const floor = `<span class="ct-floor"></span><span class="ct-pad"></span>${cats}`;
    if (!pad.length) return `<div class="ct-row ct-base">${floor}</div>`;
    if (pad.length === 1) return btn(pad[0], "ct-base") + floor + text(esc(catName(pad[0]))) + "</button>";
    const says = pad.some((s) => s.status !== "done") || ended ? tx("cats.over", "{n} 个已结束", { n: pad.length })
      : tree ? tx("cats.slept", "做完 {n} 个", { n: pad.length }) : tx("cats.allDone", "{n} 个都做完了", { n: pad.length });
    return fold("slept", !!list, `${floor}<span class="ct-text"><span class="ct-name">${esc(says)}<span class="ct-chev" aria-hidden="true">${list ? less : "›"}</span></span>`
      + `<span class="ct-doing"><span>${list ? "" : esc(tx("cats.latest", "最近：{name}", { name: catName(pad[0]) }))}</span></span></span>`, "ct-base");
  }

  // What one is doing, by its latest call; none yet: thinking.
  function catDoing(d) {
    const file = (p) => p.split("/").filter(Boolean).pop() || p, t = d?.what || "";
    if (!d || !t) return tlPhasePhrase(d && { category: d.category });
    switch (d.category) {
      case "read": return tx("cats.read", "正在读 {t}", { t: file(t) });
      case "edit": return tx("cats.edit", "正在改 {t}", { t: file(t) });
      case "search": return tx("cats.search", "正在搜索 {t}", { t });
      case "web": return tx("cats.web", "正在查 {t}", { t });
      case "subagent": return tx("cats.hand", "交给 {t}", { t });
      case "command": return t; // what it says the command does, or the command
    }
    return tlPhasePhrase(d);
  }
  // Under each name: what it is doing and for how long, or how it ended and when; for a moment, a message it just got.
  function writeCats(card) {
    const subs = new Map(card.ov.subagents.map((s) => [s.id, s])), busy = card.ov.subagents.filter((s) => s.status === "running").length, ended = sessEnded(card);
    for (const row of card.tree.querySelectorAll("[data-cat]")) {
      const line = row.querySelector(".ct-doing"), s = subs.get(row.dataset.cat);
      if (!line) continue;
      const say = card.catSays.get(row.dataset.cat), time = line.lastElementChild, on = s?.status === "running" && !ended;
      line.classList.toggle("is-said", !!say);
      setText(line.firstElementChild, say || (!s ? (busy ? tx("cats.busy", "{n} 个在忙", { n: busy }) : tx("cats.rest", "都停下了")) : on ? catDoing(s.doing) : sessSubStatus(s.status, ended)));
      const since = !say && on ? s.changed_at || s.started_at || 0 : 0;
      if (since) time.dataset.since = since;
      else delete time.dataset.since;
      setText(time, say || !s ? "" : since ? tlFormatDurMs(Math.max(Date.now() - since, 1000)) : on ? "" : formatCalendarTimeCompact(s.changed_at || s.started_at));
    }
  }

  // ── a message between two of them: a fish down or up the post, then what it says under the one that got it
  const CAT_NEWS_MS = 120000;
  // Those new since the last read, and new indeed: one resumed has its log read anew, and I may have been away. At a
  // log's first read all it has are old.
  function catMail(card) {
    const notes = card.ov.notes || [], seen = card.catNotes;
    card.catNotes = new Set(notes.map((n) => n.id));
    return seen ? notes.filter((n) => !seen.has(n.id) && Date.now() - n.at < CAT_NEWS_MS).slice(-3) : [];
  }
  // Where the cat of id is; one with no shelf of its own is among those it is counted with. The main agent's id is "".
  function catSpot(card, id) {
    const box = card.tree, of = (sel) => [...box.querySelectorAll(sel)].find((r) => r.dataset.cat === id);
    const s = card.ov.subagents.find((x) => x.id === id);
    if (id && !s) return null;
    const row = of("[data-cat]") || (s?.status === "running" ? box.querySelector('[data-fold="more"]') : box.querySelector(".ct-base")), cat = row?.querySelector(".cat");
    if (!cat) return null;
    const c = cat.getBoundingClientRect(), b = box.getBoundingClientRect();
    return { x: c.left - b.left + c.width / 2, y: c.top - b.top + c.height * 0.55 };
  }
  // said: the log's own catSays, another's once the chat reads another log.
  function sendCatFish(card, note, said) {
    const from = note.from || "", to = note.to || "", ov = card.ov;
    if (said !== card.catSays || !ov?.subagents || !card.tree.querySelector(".ct-top")) return; // another chat, or all asleep
    const a = catSpot(card, from), b = catSpot(card, to), name = catName(ov.subagents.find((s) => s.id === from));
    if (!a || !b) return;
    const text = firstCleanThreadLine(note.text || "");
    const says = from ? (text ? tx("cats.from", "{name}：{text}", { name, text }) : tx("cats.fromOne", "{name} 发来消息", { name }))
      : text ? tx("cats.got", "收到：{text}", { text }) : tx("cats.gotOne", "收到一条消息");
    const land = () => {
      if (said === card.catSays && card.ov?.subagents) catSaid(card, to, says);
    };
    if (prefersReducedMotion()) return land();
    const fish = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    fish.setAttribute("viewBox", "0 0 32 32");
    fish.setAttribute("class", "ct-fish");
    fish.setAttribute("aria-hidden", "true");
    fish.innerHTML = CAT_FISH;
    card.tree.append(fish);
    const post = 44, dir = b.y > a.y ? 1 : -1, at = (x, y, tilt = 0, k = 1) => `translate(${x}px, ${y}px) rotate(${90 * dir + tilt}deg) scale(${k})`;
    fish.animate([{ transform: at(a.x, a.y, 0, 0.3), opacity: 0 }, { transform: at(post, a.y + dir * 18), opacity: 1, offset: 0.16 }, { transform: at(post, (a.y + b.y) / 2, -9), offset: 0.48 },
      { transform: at(post, b.y - dir * 4, 7), opacity: 1, offset: 0.82 }, { transform: at(b.x, b.y, 0, 0.3), opacity: 0 }],
    { duration: 1100 + Math.abs(b.y - a.y) * 5, easing: "ease-in-out" }).finished.then(() => { fish.remove(); land(); }, () => fish.remove());
  }
  function catSaid(card, id, says) {
    const row = [...card.tree.querySelectorAll("[data-cat]")].find((r) => r.dataset.cat === id), on = card.catSays;
    if (!row || row.matches(".ct-base, .ct-slept")) return;
    on.set(id, says);
    row.classList.add("is-fed");
    writeCats(card);
    setTimeout(() => {
      if (on.get(id) !== says) return;
      on.delete(id);
      row.classList.remove("is-fed");
      if (on === card.catSays && card.ov?.subagents) writeCats(card);
    }, 3200);
  }
  // Done: off its shelf (from, where it sat) in a jump, onto the pad.
  function catToPad(box, from, id) {
    const cat = [...box.querySelectorAll("[data-heap]")].find((c) => c.dataset.heap === id);
    if (!cat?.animate || !from.width || prefersReducedMotion()) return;
    const to = cat.getBoundingClientRect(), x = from.left - to.left, y = from.bottom - to.bottom;
    cat.animate([{ transform: `translate(${x}px, ${y}px)` }, { transform: `translate(${x * 0.65}px, ${y - 20}px) rotate(-12deg)`, offset: 0.3, easing: "ease-in" }, { transform: "none" }], { duration: 720, easing: "ease-out" });
  }
