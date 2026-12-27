  // ───────────────────────────── Turn nav: one quiet tick per message I sent, beside the main chat
  // Ticks cover one contiguous stretch of the chat: whatever the main view has loaded, widened on
  // demand through /api/super/earlier so the nav fills its ticks and can page past it. Hover previews
  // my words and the opening of the Calico reply bound to them; clicks jump; bookmarks are the ordinary pins.
  const TURN_NAV_STEP = 12;
  const TURN_NAV_MAX = 31;
  const TURN_NAV_PAGE = 120;
  const TURN_NAV_KEEP = 480; // records held while paging; the far end drops past it
  const TURN_NAV_FILLS = 4;  // pages at most to fill the ticks, however sparse my messages are
  const turnNav = {
    ready: false,
    k: null,          // { recs, firstN, lastN, hasOlder, hasNewer }; recs: my messages and Calico replies, oldest first
    users: [],        // indexes into k.recs of my messages
    localKey: "", rev: undefined,
    readN: 0, cur: -1,
    cap: 0, count: 0, start: 0, slot: -1, free: false, wheel: 0,
    seq: 0, fetching: false, retryAt: 0, fills: 0,
    leaveTimer: 0, aimTimer: 0, raf: 0,
    pinsRef: null, pins: new Set(),
    th: null, scope: "", // the topic shown in place of the chat: its ticks cover what is loaded of it, and grow as it pages
  };
  const turnNavEntries = () => (turnNav.th ? turnNav.th.list || [] : chatEntries());
  const turnNavNewer = () => (turnNav.th ? !!turnNav.th.hasNewer : canLoadNewer());

  // My messages and Calico replies over a contiguous run of entries, plus the entry numbers the run
  // covers whatever their role. The timeline folds an in-place reply under what it answers; it is still mine.
  function turnNavRecords(entries) {
    const recs = [];
    let firstN = 0, lastN = 0;
    for (const e of entries || []) {
      const n = entryIdNum(e?.id);
      if (!n) continue;
      if (!firstN || n < firstN) firstN = n;
      if (n > lastN) lastN = n;
      if (e.role !== "user" && e.role !== "calico") continue;
      if (e.in_place && e.re?.entry ? isPendingChatDelete(e.id) : isHiddenSuperEntry(e)) continue;
      recs.push({ id: e.id, n, e });
    }
    recs.sort((a, b) => a.n - b.n);
    return { recs, firstN, lastN };
  }

  // `add` is authoritative over its range; parts of `base` outside it survive when the two meet.
  function turnNavMerge(base, add) {
    if (!base || !add.firstN || add.firstN > base.lastN + 1 || add.lastN < base.firstN - 1) return add;
    return {
      recs: [...base.recs.filter((r) => r.n < add.firstN), ...add.recs, ...base.recs.filter((r) => r.n > add.lastN)],
      firstN: Math.min(base.firstN, add.firstN),
      lastN: Math.max(base.lastN, add.lastN),
      hasOlder: base.firstN < add.firstN ? base.hasOlder : add.hasOlder,
      hasNewer: base.lastN > add.lastN ? base.hasNewer : add.hasNewer,
    };
  }

  // A reply naming my message (re.entry, else turn_origin) wins wherever it sits in the stretch;
  // an unbound one counts only inside my own turn.
  function turnNavReply(recs, i) {
    const me = recs[i];
    let loose = null, mine = !me.e.silent_ack;
    for (let j = i + 1; j < recs.length; j++) {
      const e = recs[j].e;
      if (e.role === "user") mine = false;
      else if ((e.re ? e.re.entry : e.turn_origin) === me.id) return e;
      else if (mine && !loose && !e.re && !e.turn_origin) loose = e;
    }
    return loose;
  }

  // Index into users of my last message at or before entry number n, or -1.
  function turnNavIndexAt(n) {
    const { users } = turnNav, recs = turnNav.k?.recs || [];
    let lo = 0, hi = users.length - 1, at = -1;
    while (lo <= hi) {
      const mid = (lo + hi) >> 1;
      if (recs[users[mid]].n <= n) { at = mid; lo = mid + 1; } else hi = mid - 1;
    }
    return at;
  }

  function turnNavReplyText(e) {
    const raw = String(e.text || "").slice(0, 4000);
    const lines = cleanThreadLines(raw);
    return (lines.length ? lines.join(" ") : firstCleanThreadLine(raw)).slice(0, 240);
  }

  // Swap in a new stretch; an open card stays on the message it shows, refreshed in place.
  function turnNavSet(k) {
    const shown = turnNavRec();
    turnNav.k = k;
    turnNav.users = [];
    k.recs.forEach((r, i) => { if (r.e.role === "user") turnNav.users.push(i); });
    turnNav.cur = turnNavCur();
    const at = shown ? turnNavIndexAt(shown.n) : -1;
    if (shown) turnNav.start = at - turnNav.slot;
    turnNavRender();
    if (shown && turnNav.slot >= 0) turnNavShow(at - turnNav.start, true);
    turnNavMore();
  }
  // The main view's loaded range is authoritative over whatever the nav paged in.
  function turnNavLocal(entries = turnNavEntries()) {
    const local = turnNavRecords(entries), topic = !!turnNav.th;
    local.hasOlder = !topic && canLoadOlder();
    local.hasNewer = !topic && canLoadNewer();
    const k = topic ? local : turnNavMerge(turnNav.k, local);
    if (k === local) turnNav.fills = 0; // a fresh stretch may fill afresh
    turnNavSet(k);
  }
  function turnNavCur() {
    return turnNav.readN === Infinity ? turnNav.users.length - 1 : turnNav.readN ? turnNavIndexAt(turnNav.readN) : -1;
  }
  // One page at a time. Without a direction it fills a stretch short of ticks, toward older history
  // (newer once that runs out), a few pages at most and never while paging. With one, a wheel notch or
  // key asked and it pages only that way, near that edge. A landing page never asks for another.
  function turnNavMore(dir) {
    const { k, start, count, users, cap } = turnNav;
    if (!k || !cap || view !== "calico" || document.hidden) return;
    if (dir) {
      if (dir < 0 ? start < count : start + count * 2 > users.length) turnNavFetch(dir);
    } else if (!turnNav.free && users.length < cap && k.recs.length < TURN_NAV_KEEP && turnNav.fills < TURN_NAV_FILLS) {
      turnNavFetch(k.hasOlder ? -1 : 1, true);
    }
  }

  async function turnNavFetch(dir, fill) {
    const k = turnNav.k;
    if (!k || turnNav.fetching || performance.now() < turnNav.retryAt || !(dir < 0 ? k.hasOlder : k.hasNewer)) return;
    if (fill) turnNav.fills++;
    const seq = turnNav.seq, rev = sup.chat_revision, edge = dir < 0 ? k.firstN : k.lastN;
    turnNav.fetching = true;
    let r = null;
    try {
      r = await api(`/api/super/earlier?${dir < 0 ? "before" : "after"}=e${edge}&limit=${TURN_NAV_PAGE}`);
    } catch {
      turnNav.retryAt = performance.now() + 3000;
    }
    turnNav.fetching = false;
    const cur = turnNav.k;
    if (!r || seq !== turnNav.seq || rev !== sup.chat_revision || !cur || (dir < 0 ? cur.firstN : cur.lastN) !== edge) {
      turnNavMore(); // the stretch moved on meanwhile and may still be short
      return;
    }
    const page = turnNavRecords(r.entries);
    const more = !!(dir < 0 ? (r.has_older ?? r.more) : (r.has_newer ?? r.more));
    if (!page.firstN) {
      cur[dir < 0 ? "hasOlder" : "hasNewer"] = false;
      turnNavMore();
      return;
    }
    // The server returns every entry between the page and our edge, so the page meets it exactly.
    let next = turnNavMerge(cur, dir < 0
      ? { recs: page.recs, firstN: page.firstN, lastN: edge - 1, hasOlder: more, hasNewer: cur.hasNewer }
      : { recs: page.recs, firstN: edge + 1, lastN: page.lastN, hasOlder: cur.hasOlder, hasNewer: more });
    // Paging keeps the stretch bounded by dropping the far end, never into the ticks on screen (the page
    // only prepends or appends, so their indexes carry over); closing the card brings the main view's range back.
    if (turnNav.free) {
      const { users, start, count } = turnNav;
      if (dir < 0) {
        const keep = Math.max(TURN_NAV_KEEP, (users[start + count] ?? cur.recs.length) + next.recs.length - cur.recs.length);
        if (keep < next.recs.length) next = { ...next, recs: next.recs.slice(0, keep), lastN: next.recs[keep].n - 1, hasNewer: true };
      } else {
        const drop = Math.min(next.recs.length - TURN_NAV_KEEP, users[start] ?? 0);
        if (drop > 0) next = { ...next, recs: next.recs.slice(drop), firstN: next.recs[drop - 1].n + 1, hasOlder: true };
      }
    }
    turnNavSet(next);
  }

  function syncTurnNav(th = null) { // th: the topic shown
    if (!turnNav.ready || view !== "calico") return;
    const scope = activeThreadRoot || "";
    turnNav.th = scope ? th || {} : null;
    if (sup.chat_revision !== turnNav.rev || scope !== turnNav.scope) {
      turnNav.rev = sup.chat_revision;
      turnNav.scope = scope;
      turnNav.readN = 0;
      turnNav.k = null;
      turnNav.free = false;
      turnNav.localKey = "";
      turnNav.seq++;
      turnNavHide();
    }
    const entries = turnNavEntries(), last = entries.length - 1;
    const key = `${entries.length}|${entries[0]?.id}|${entries[last]?.id}|${canLoadOlder()}|${turnNavNewer()}`;
    const pinned = activePinned();
    const pinsChanged = pinned !== turnNav.pinsRef;
    if (pinsChanged) {
      turnNav.pinsRef = pinned;
      turnNav.pins = new Set(pinned.map((p) => p.id));
    }
    if (key !== turnNav.localKey) {
      turnNav.localKey = key;
      turnNavLocal(entries);
      turnNavRead();
    } else if (pinsChanged) {
      turnNavPaint();
    }
    if (pinsChanged && turnNav.slot >= 0) turnNavPinState();
  }

  // Entry number at the reading line (Infinity at the live bottom), hit-tested rather than scanned.
  function turnNavReadN(sc) {
    if (!turnNavNewer() && sc.scrollHeight - sc.scrollTop - sc.clientHeight < 4) return Infinity;
    const box = $("#super-thread"), r = sc.getBoundingClientRect();
    const x = r.left + r.width / 2, y = r.top + Math.min(sc.clientHeight * 0.28, 132);
    for (const dy of [0, 24, -24, 48]) {
      for (const hit of document.elementsFromPoint(x, y + dy)) {
        const el = extractCalicoAnchorEl(box, hit);
        if (el) return entryIdNum(el.dataset.id);
      }
    }
    return 0;
  }
  function turnNavRead() {
    const sc = $("#super-thread")?.parentElement;
    if (!sc || view !== "calico" || !turnNav.count) return;
    turnNav.readN = turnNavReadN(sc) || turnNav.readN;
    const cur = turnNavCur();
    if (cur === turnNav.cur) return;
    turnNav.cur = cur;
    turnNavRender();
  }

  function turnNavLayout() {
    const nav = $("#turn-nav"), box = $("#super-thread"), sc = box?.parentElement;
    if (!nav || !sc) return;
    // The real gutter: with the notebook open the column slides left by a transform, down to 20px. A notebook on the
    // left has the nav on its other side (offsetLeft).
    const gutter = box.getBoundingClientRect().left - sc.getBoundingClientRect().left + (parseFloat(getComputedStyle(box).paddingLeft) || 0) - (nav.offsetLeft || 0);
    nav.classList.toggle("is-snug", gutter >= 36 && gutter < 60);
    nav.classList.toggle("is-compact", gutter < 36);
    turnNav.cap = !narrow() && gutter >= 19.5 ? Math.max(0, Math.min(TURN_NAV_MAX, Math.floor((sc.clientHeight - 110) / TURN_NAV_STEP))) : 0;
    nav.style.top = `${sc.offsetTop + sc.clientHeight / 2}px`;
    turnNavRender();
    turnNavRead();
    turnNavMore();
  }

  function turnNavRender() {
    const nav = $("#turn-nav"), track = $("#tn-track");
    if (!nav || !track) return;
    const n = turnNav.users.length;
    let count = Math.min(n, turnNav.cap);
    if (count > 0 && count % 2 === 0 && count < n) count--;
    // Ticks under an open card never grow, so the one under the pointer stays put; they catch up once it closes.
    if (turnNav.slot >= 0 && turnNav.count) count = Math.min(count, turnNav.count);
    if (count !== turnNav.count) {
      if (turnNav.slot >= count) return turnNavHide(); // renders again without the card
      turnNav.count = count;
      track.innerHTML = '<i aria-hidden="true"></i>'.repeat(count);
    }
    nav.hidden = count <= 0;
    const max = Math.max(0, n - count);
    turnNav.start = turnNav.slot < 0 && !turnNav.free
      ? Math.min(max, Math.max(0, Math.max(turnNav.cur, 0) - (count >> 1)))
      : Math.min(max, Math.max(0, turnNav.start));
    turnNavPaint();
  }

  function turnNavPaint() {
    const lines = $("#tn-track")?.children || [];
    const { users, start, slot, cur, pins } = turnNav, recs = turnNav.k?.recs || [];
    for (let k = 0; k < lines.length; k++) {
      const line = lines[k], i = start + k;
      line.classList.toggle("is-cur", i === cur);
      line.classList.toggle("is-pin", pins.has(recs[users[i]]?.id));
      if (slot < 0) delete line.dataset.d;
      else line.dataset.d = String(Math.abs(k - slot));
    }
  }

  function turnNavRec() {
    return turnNav.slot < 0 ? null : turnNav.k?.recs[turnNav.users[turnNav.start + turnNav.slot]] || null;
  }
  function turnNavPinState() {
    const rec = turnNavRec(), btn = $("#turn-nav .tn-pin");
    if (!rec || !btn) return;
    const on = turnNav.pins.has(rec.id), lbl = on ? tx("calico.unpin", "取消书签") : tx("calico.pin", "加入书签");
    btn.setAttribute("aria-pressed", String(on));
    btn.setAttribute("aria-label", lbl);
    btn.title = lbl;
  }

  // A refresh or a delayed switch (quiet) leaves pending timers alone: only coming back or acting cancels a close.
  function turnNavShow(k, quiet) {
    if (!quiet) {
      clearTimeout(turnNav.leaveTimer);
      clearTimeout(turnNav.aimTimer);
    }
    if (!turnNav.count) return;
    turnNav.slot = Math.min(turnNav.count - 1, Math.max(0, k));
    const at = turnNav.users[turnNav.start + turnNav.slot], rec = turnNav.k.recs[at];
    const reply = turnNavReply(turnNav.k.recs, at);
    const q = formatUserTimelineSnippet(rec.e);
    const card = $("#tn-card"), track = $("#tn-track");
    $(".tn-q", card).textContent = q;
    $(".tn-a", card).textContent = reply ? turnNavReplyText(reply) : "";
    card.style.top = `${(turnNav.slot + 0.5) * TURN_NAV_STEP}px`;
    card.hidden = false;
    track.setAttribute("aria-expanded", "true");
    track.setAttribute("aria-label", q);
    turnNavPinState();
    turnNavPaint();
  }

  function turnNavHide() {
    clearTimeout(turnNav.leaveTimer);
    clearTimeout(turnNav.aimTimer);
    if (turnNav.slot < 0 && !turnNav.free) return;
    const paged = turnNav.free;
    turnNav.slot = -1;
    turnNav.free = false;
    turnNav.wheel = 0;
    $("#tn-card").hidden = true;
    const track = $("#tn-track");
    track.setAttribute("aria-expanded", "false");
    track.setAttribute("aria-label", tx("calico.turnNavHint", "我发的消息：上下方向键预览，回车定位"));
    if (paged && turnNav.k) turnNavLocal();
    else turnNavRender();
  }

  function turnNavVisit(i) {
    const rec = turnNav.k?.recs[turnNav.users[i]];
    if (!rec) return;
    turnNavHide();
    // Like search: an in-place reply lands on the message it answers, with itself highlighted there.
    jumpToEntry(rec.id, { sourceId: rec.id, targetId: (rec.e.in_place && rec.e.re?.entry) || "", recordReturn: true });
  }

  (() => {
    const nav = $("#turn-nav"), track = $("#tn-track"), card = $("#tn-card"), sc = $("#super-thread")?.parentElement;
    const col = $("#v-calico"), pinBtn = card && $(".tn-pin", card), excerpt = card && $(".tn-excerpt", card);
    if (!nav || !track || !pinBtn || !excerpt || !sc || !col || typeof ResizeObserver !== "function") return;
    pinBtn.innerHTML = ICON_BOOKMARK;
    const slotAt = (y) => Math.min(turnNav.count - 1, Math.max(0, Math.floor((y - track.getBoundingClientRect().top) / TURN_NAV_STEP)));
    track.addEventListener("pointermove", (e) => {
      if (e.pointerType === "touch" || !turnNav.count) return;
      clearTimeout(turnNav.leaveTimer);
      clearTimeout(turnNav.aimTimer);
      const k = slotAt(e.clientY);
      if (k === turnNav.slot) return;
      // Heading right toward the open card: let the pointer reach it before switching.
      if (turnNav.slot >= 0 && e.movementX > 0) {
        const r = card.getBoundingClientRect();
        if (e.clientY > r.top - 6 && e.clientY < r.bottom + 6) {
          turnNav.aimTimer = setTimeout(() => turnNavShow(k, true), 110);
          return;
        }
      }
      turnNavShow(k);
    });
    card.addEventListener("pointerenter", () => clearTimeout(turnNav.aimTimer));
    nav.addEventListener("pointerenter", () => clearTimeout(turnNav.leaveTimer));
    nav.addEventListener("pointerleave", (e) => {
      if (e.pointerType === "touch") return;
      clearTimeout(turnNav.aimTimer); // leaving drops a switch still waiting on the pointer
      clearTimeout(turnNav.leaveTimer);
      turnNav.leaveTimer = setTimeout(turnNavHide, 155);
    });
    addEventListener("blur", turnNavHide); // the pointer may leave with the window and never report it
    nav.addEventListener("focusout", (e) => {
      if (!nav.contains(e.relatedTarget)) turnNavHide();
    });
    track.addEventListener("click", (e) => {
      if (!turnNav.count) return;
      if (e.detail === 0) {
        if (turnNav.slot < 0) turnNavShow(Math.max(turnNav.cur, 0) - turnNav.start);
        else turnNavVisit(turnNav.start + turnNav.slot);
        return;
      }
      turnNavVisit(turnNav.start + slotAt(e.clientY));
    });
    excerpt.addEventListener("click", () => {
      if (turnNav.slot >= 0) turnNavVisit(turnNav.start + turnNav.slot);
    });
    pinBtn.addEventListener("click", () => {
      const rec = turnNavRec();
      if (rec) togglePin(rec.id, undefined, rec.e);
    });
    // The wheel pages the nav on its own; the chat stays put until the pointer leaves.
    nav.addEventListener("wheel", (e) => {
      if (e.ctrlKey || !e.deltaY || !turnNav.count) return;
      e.preventDefault();
      turnNav.free = true;
      if (turnNav.slot < 0) turnNavShow(slotAt(e.clientY));
      turnNav.wheel += e.deltaY * (e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? 400 : 1);
      const steps = Math.trunc(turnNav.wheel / 32);
      if (!steps) return;
      turnNav.wheel -= steps * 32;
      turnNav.start = Math.min(turnNav.users.length - turnNav.count, Math.max(0, turnNav.start + steps));
      turnNavShow(turnNav.slot);
      turnNavMore(Math.sign(steps));
    }, { passive: false });
    track.addEventListener("keydown", (e) => {
      const n = turnNav.users.length;
      if (!turnNav.count) return;
      const i = turnNav.slot < 0 ? Math.max(turnNav.cur, 0) : turnNav.start + turnNav.slot;
      const to = { ArrowUp: i - 1, ArrowDown: i + 1, Home: 0, End: n - 1, PageUp: i - turnNav.count, PageDown: i + turnNav.count }[e.key];
      if (to === undefined) return;
      e.preventDefault();
      const next = Math.min(n - 1, Math.max(0, to));
      turnNav.free = true;
      turnNav.start = Math.min(n - turnNav.count, Math.max(0, Math.min(next, Math.max(turnNav.start, next - turnNav.count + 1))));
      turnNavShow(next - turnNav.start);
      turnNavMore(Math.sign(to - i));
    });
    nav.addEventListener("keydown", (e) => {
      if (e.key !== "Escape" || turnNav.slot < 0) return;
      e.preventDefault();
      e.stopPropagation();
      turnNavHide();
      track.focus({ preventScroll: true });
    });
    sc.addEventListener("scroll", () => {
      if (turnNav.raf || !turnNav.count) return;
      turnNav.raf = requestAnimationFrame(() => { turnNav.raf = 0; turnNavRead(); });
    }, { passive: true });
    addEventListener("calico:lang", () => {
      turnNavHide();
      turnNavPinState();
    });
    turnNav.ready = true;
    new ResizeObserver(turnNavLayout).observe(sc);
    // The notebook slides the column without resizing the scroller: re-measure once the glide settles.
    new MutationObserver(() => {
      if (!col.classList.contains("is-calico-gliding")) turnNavLayout();
    }).observe(col, { attributes: true, attributeFilter: ["class"] });
  })();
