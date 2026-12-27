  // ── Today: the day itself, as GET /api/super/today tells it. 17b-today-stub.js opens and closes it.
  const tdBody = $("#today-body"), TD_SHOWN = { needs: 5, recent: 6, done: 4, timers: 4 }; // rows before "more"
  const tdDays = new Map(); // date, "" for the current one -> the Hub's last word on it
  const tdWhole = new Set(); // sections shown whole
  let tdDrawn = "", tdMineOnly = false, tdFailed = false, tdPlace = -1, tdSig = "", tdSeq = 0, tdSoon = 0, tdNext = 0;

  const tdIcon = (path, cls = "") => `<svg class="td-ico${cls}" viewBox="0 0 16 16" aria-hidden="true"><path d="${path}"/></svg>`;
  function buildToday() {
    const btn = (act, html, cls = "", attrs = "") => `<button type="button" class="${cls}" data-td="${act}"${attrs}>${html}</button>`;
    const sec = (name, label, acts = "") => `<section class="td-sec" data-sec="${name}" aria-labelledby="td-h-${name}" hidden><div class="td-sec-head"><h3 id="td-h-${name}">${esc(label)}<span class="td-n"></span></h3>${acts}</div>`
      + `<ul class="td-list" id="td-${name}"></ul>${btn("more", "", "td-more", ` aria-controls="td-${name}"`)}</section>`;
    tdBody.innerHTML = `<header class="td-head"><p class="td-eyebrow"></p><h2 class="td-date"></h2><p class="td-sub"></p><div class="td-acts">`
      + btn("ask", `${esc(tx("today.ask", "总结这一天"))} <span aria-hidden="true">→</span>`, "td-act")
      + btn("today", esc(tx("today.back", "回到今天")), "td-act")
      + btn("prev", tdIcon("M9.75 3.75 5.5 8l4.25 4.25"), "td-step") + btn("next", tdIcon("M6.25 3.75 10.5 8l-4.25 4.25"), "td-step")
      + `</div></header><div class="thread-skel td-skel" role="status" aria-label="${esc(tx("common.loading", "加载中…"))}">${"<div class=\"sk\"></div>".repeat(6)}</div>`
      + sec("needs", tx("today.needs", "等你处理")) + sec("recent", tx("today.recent", "进展"), btn("mine", "", "td-mine")) + sec("done", tx("today.done", "已收尾")) + sec("timers", tx("today.timers", "今天还剩"))
      + `<div class="td-note"></div><details class="td-quiet"><summary></summary><ul></ul></details>`;
    tdDrawn = "";
  }

  // ── Rows
  const tdRow = (cls, { title, tag, tone = "", time, text, acts = "", foot = "" }) => `<li class="td-row ${cls}"><div class="td-line"><button type="button" class="td-open" data-td="open">${esc(title)}</button>`
    + `${tag ? `<span class="td-tag ${tone}">${esc(tag)}</span>` : ""}<span class="td-end">${acts}${time ? `<time>${esc(time)}</time>` : ""}</span></div>${text ? `<p class="td-sum">${esc(text)}</p>` : ""}${foot}</li>`;
  // What waits on the human, as the pending bar has it now: what was just settled on this page is gone ahead of the Hub.
  // A session outside herdr that waits is known to the page alone.
  function todayNeeds(d) {
    const live = new Map(unifiedPendingQueue().map((p) => [p.id, p]));
    const needs = d.needs.filter((p) => (p.kind === "ask" ? live.has(p.id) : !optimisticallyResolved(p))).map((p) => ({ ...p, ...live.get(p.id) }));
    const outside = d.is_today ? buildCalicoSessionFilter().visibleExt.filter((e) => e.live && e.status === "blocked").map((ext) => ({ id: "x:" + ext.id, ext })) : [];
    const at = needs.findIndex((p) => p.kind !== "ask" || p.blocked_kind === "router");
    needs.splice(at < 0 ? needs.length : at, 0, ...outside);
    const entries = chatEntries(), info = computeReplyThreads(entries), byId = new Map(entries.map((e) => [e.id, e]));
    for (const p of needs) if (!p.ext) p.meta = pendingItemMeta(p, entries, info, byId);
    return needs;
  }
  function needRow({ ext: e, meta: m, ...p }) {
    if (e) return tdRow("is-attn", { title: extName(e), tag: EXT_STATE.blocked, tone: "is-attn", time: sepTime(e.updated || e.started), text: [e.app || KIND_LABEL[e.kind] || e.kind, e.cwd && tilde(e.cwd)].filter(Boolean).join(" · ") });
    const said = plainLine(p.summary), tone = m.tone === "quota" ? "is-bad" : m.tone === "router" || m.kind === "check" ? "" : "is-attn";
    return tdRow(tone, {
      title: m.topic || said || p.id, tag: m.actionLabel, tone, time: p.remind_at ? formatNotebookTimerClock(p.remind_at) : sepTime(p.at),
      text: !m.topic || said === m.topic ? "" : m.kind === "ask" && p.topic ? `${p.topic} · ${said}` : said,
    });
  }
  const tdErrText = (kind) => tx("today.err." + kind, "") || tx("today.err.unknown", "执行时出错了，打开看看");
  function recentRow(r) {
    const tag = { attn: tx("calico.todoCue", "待处理"), unread: tx("today.unread", "未读"), running: STATUS_LABEL.working }[r.status], quote = tx("calico.quoteReply", "引用回复");
    return tdRow(`is-${r.status}${r.event ? " is-event" : ""}`, {
      title: r.event ? locEv(r.title) : r.title, tag, tone: "is-" + r.status, time: r.time, text: r.error_kind ? tdErrText(r.error_kind) : plainLine(r.summary),
      acts: r.event ? "" : `<button type="button" class="td-quote" data-td="quote" title="${esc(quote)}" aria-label="${esc(quote)}">${tdIcon("M3.5 3.5v4.8a2.2 2.2 0 0 0 2.2 2.2h6.8M9.6 7.8l2.9 2.7-2.9 2.7")}</button>`,
    });
  }
  const doneRow = (r) => tdRow("is-done", {
    title: r.title, time: r.time, text: plainLine(r.summary), acts: tdIcon("M3.2 8.4l3.1 3.1 6.5-6.8", " is-ok"),
    foot: r.artifacts?.length ? `<div class="td-files">${r.artifacts.map((f) => `<a ${fileLinkAttrs(f.path, esc(f.path), esc(f.path), "td-file")}>${esc(f.title || f.name)}</a>`).join("")}</div>` : "",
  });
  const timerRow = (t) => tdRow("is-timer", { title: t.title, tag: formatNotebookTimerFreq(t.spec), time: t.time });
  function quietRow(q) {
    const key = { morning_brief: "set.morningTitle", weekly_review: "set.weeklyTitle", stale_follow: "set.staleTitle", proactive_checkin: "set.proactiveTitle", dream: "set.dreamLabel" }[q.kind];
    return `<li><time>${esc(q.time)}</time><span>${esc(key ? tx(key, q.title) : q.title)}</span><span class="td-why">${esc(q.reason_kind ? tx("today.quiet." + q.reason_kind, "") : q.reason || "")}</span></li>`;
  }

  // Brings a list in line with rows ([id, html, item]): a row that reads the same stays as it is.
  function patchTodayList(ul, rows) {
    const keep = new Set(rows.map(([id]) => id));
    for (const li of [...ul.children]) if (!keep.has(li.id)) li.remove();
    const had = new Map([...ul.children].map((li) => [li.id, li]));
    let at = ul.firstElementChild;
    for (const [id, html, item] of rows) {
      let li = had.get(id);
      if (li?._html !== html) {
        const tpl = document.createElement("template");
        tpl.innerHTML = html;
        const next = tpl.content.firstElementChild;
        Object.assign(next, { id, _html: html });
        if (li) li.replaceWith(next);
        if (li === at) at = next;
        li = next;
      }
      li._item = item;
      if (li === at) at = at.nextElementSibling;
      else ul.insertBefore(li, at);
    }
  }
  // Focus stays in the page when what had it is drawn anew, moved or gone.
  function keepTodayFocus(draw) {
    const had = document.activeElement, inside = had !== todayPane && todayPane.contains(had), id = inside && had.closest(".td-row")?.id, head = inside && had.closest(".td-head");
    draw();
    if (!inside || (had === document.activeElement && had.offsetParent && !had.disabled)) return;
    focusNS((id ? document.getElementById(id)?.querySelector(".td-open") : head && tdBody.querySelector('[data-td="prev"]')) || todayPane);
  }
  function drawTodayList(name, all, rows, html, id) {
    const sec = tdBody.querySelector(`[data-sec="${name}"]`), more = sec.querySelector(".td-more"), cap = TD_SHOWN[name];
    const folds = rows.length > cap + 1, whole = tdWhole.has(name);
    sec.hidden = !all;
    sec.querySelector(".td-n").textContent = all || "";
    patchTodayList(sec.querySelector(".td-list"), (folds && !whole ? rows.slice(0, cap) : rows).map((r) => [`td-${id(r)}`, html(r), r]));
    more.hidden = !folds;
    more.setAttribute("aria-expanded", String(whole));
    more.textContent = whole ? tx("common.collapse", "收起") : tx("today.more", "展开其余 {n} 项", { n: rows.length - cap });
  }

  const tdFormat = (ymd, opts) => new Intl.DateTimeFormat(curLang() === "zh" ? "zh-CN" : "en-US", { ...opts, timeZone: "UTC" }).format(new Date(ymd));
  const tdDayName = (ymd) => tdFormat(ymd, { month: curLang() === "zh" ? "long" : "short", day: "numeric" });
  const tdShift = (ymd, days) => new Date(Date.parse(ymd) + days * 864e5).toISOString().slice(0, 10);
  const tdHubDay = () => tdDays.get("")?.date || localDayKey(Date.now());
  function drawTodayHead(d) {
    const date = __S.todayDate, ymd = date || tdHubDay(), el = (sel) => tdBody.querySelector(sel);
    el(".td-eyebrow").textContent = `${tdFormat(ymd, { year: "numeric", month: "long" })} · ${tdFormat(ymd, { weekday: "short" })}`;
    el(".td-date").textContent = tdDayName(ymd);
    const step = (act, to, label) => { const b = el(`[data-td="${act}"]`); b.disabled = !to; b.dataset.date = to; b.title = to ? `${label} · ${tdDayName(to)}` : label; b.setAttribute("aria-label", b.title); };
    step("prev", tdShift(ymd, -1), tx("today.prev", "前一天"));
    step("next", date && date < tdHubDay() ? tdShift(ymd, 1) : "", tx("today.next", "后一天"));
    el('[data-td="today"]').hidden = !date;
    el('[data-td="ask"]').hidden = !(d && d.recent.length + d.done.length + d.remaining_timers.length);
  }
  function drawToday() {
    if (__S.todayOpen) keepTodayFocus(drawTodayDay);
  }
  function drawTodayDay() {
    const date = __S.todayDate, d = tdDays.get(date), key = `${date}|${d?.date || ""}`, same = key === tdDrawn, el = (sel) => tdBody.querySelector(sel);
    if (!same) { tdWhole.clear(); tdMineOnly = false; el(".td-quiet").open = false; }
    tdDrawn = key;
    drawTodayHead(d);
    tdBody.classList.toggle("is-loading", !d && !tdFailed);
    const needs = d ? todayNeeds(d) : [], { done = [], remaining_timers: timers = [], quiet = [], stats } = d || {};
    const recent = (d?.recent || []).filter((r) => !d.needs.some((p) => p.id === r.latest_id)); // moved only to ask what is asked above, or was just answered
    const mine = recent.filter((r) => r.status === "attn"), mineBtn = el(".td-mine");
    if (!mine.length) tdMineOnly = false;
    mineBtn.hidden = !mine.length;
    mineBtn.textContent = tx("today.mine", "只看等我 · {n}", { n: mine.length });
    mineBtn.setAttribute("aria-pressed", String(tdMineOnly));
    const rowId = (r) => r.root_id || r.latest_id;
    gmKeyed(todayPane, ".td-row", () => {
      drawTodayList("needs", needs.length, needs, needRow, (p) => "n-" + p.id);
      drawTodayList("recent", recent.length, tdMineOnly ? mine : recent, recentRow, rowId);
      drawTodayList("done", done.length, done, doneRow, rowId);
      drawTodayList("timers", timers.length, timers, timerRow, (t) => "t-" + t.id);
    }, same && !!d, ".td-sum");
    const counts = [[needs, "today.nNeeds", "{n} 件事等你"], [done, "today.nDone", "收尾 {n} 项"], [recent, "today.nRecent", "{n} 处进展"], [timers, "today.nTimers", "还有 {n} 条定时"]]
      .filter(([rows]) => rows.length).map(([rows, k, zh]) => esc(tx(k, zh, { n: rows.length })).replace(String(rows.length), "<b>$&</b>"));
    el(".td-sub").innerHTML = counts.join(tx("today.comma", "，"));
    const line = (text, sub, act, label) => `<img src="${esc(assetUrl("calico-nap.svg"))}" alt=""><p>${esc(text)}</p>${sub ? `<p class="td-why">${esc(sub)}</p>` : ""}${act ? `<button type="button" class="td-act" data-td="${act}">${esc(label)}</button>` : ""}`;
    const note = !d ? (tdFailed ? line(tx("common.loadFailed", "加载失败"), "", "retry", tx("common.retry", "重试")) : "")
      : !counts.length ? (date ? line(tx("today.emptyPast", "这一天没有记录"), "", "today", tx("today.back", "回到今天")) : line(tx("today.empty", "今天还没有动静"), tx("today.emptySub", "话题进展、交付的文件和今天的定时都会记在这里"), "prev", tx("today.seeYesterday", "看看昨天")))
      : stats.wrapped_up && !needs.length ? line(tx("today.wrapped", "今天的事都收尾了，{assistant} 去打个盹")) : "";
    if (el(".td-note")._html !== note) el(".td-note").innerHTML = el(".td-note")._html = note;
    if (note && !counts.length && !date && d) el('.td-note [data-td="prev"]').dataset.date = tdShift(d.date, -1);
    const q = el(".td-quiet"), rows = quiet.map(quietRow).join("");
    q.hidden = !quiet.length;
    q.firstElementChild.textContent = tx("today.quiet", "另有 {n} 次巡检，没有要说的", { n: quiet.length });
    if (q._html !== rows) q.lastElementChild.innerHTML = q._html = rows;
    if (d && tdPlace >= 0) { todayPane.scrollTop = tdPlace; tdPlace = -1; }
  }

  // ── What the Hub has of it
  async function loadToday() {
    if (!__S.todayOpen || __S.cachePreAuth) return; // signed in: resumeTopicAfterAuth
    const date = __S.todayDate, etagKey = "today:" + date, seq = ++tdSeq;
    if (!tdDays.has(date)) apiEtags.delete(etagKey);
    let d;
    try { d = await api("/api/super/today" + (date ? "?date=" + date : ""), { etagKey }); } catch {}
    if (d?.date) {
      if (d.is_today) tdDays.set("", d);
      if (!d.is_today || !date) tdDays.set(date, d);
    }
    if (seq !== tdSeq || !__S.todayOpen || date !== __S.todayDate) return;
    tdFailed = !d && !tdDays.has(date);
    if (date && d?.is_today) { __S.todayDate = ""; replaceHash(todayHash()); } // a link of that very day
    drawToday();
    if (!d) tdSig = "";
    clearTimeout(tdNext);
    // Again as the Hub's day ends: a timer stands still while the computer sleeps, and its clock may be ahead of the Hub's.
    const left = Date.parse(tdDays.get("")?.ends_at) - Date.now() + 1000;
    if (!d || !__S.todayDate) tdNext = setTimeout(loadToday, !d ? 30_000 : Math.min(Math.max(left || 0, 30_000), 600_000));
  }
  function showToday(place) {
    tdPlace = place;
    tdFailed = false;
    drawToday();
    loadToday();
  }
  // sig: all that the current day is made of. A day past stays as it was.
  function refreshToday(sig) {
    if (sig === tdSig && !tdFailed) return;
    tdSig = sig;
    drawToday(); // what the page knows itself
    if (!__S.todayDate || tdFailed) tdSoon ||= setTimeout(() => { tdSoon = 0; if (__S.todayOpen) loadToday(); }, 900);
  }
  function forgetDays() { tdDays.clear(); tdSig = ""; }

  // ── Clicks
  function openTodayRow(sec, it, li) {
    if (sec === "timers") openTimerDetail(it.id);
    else if (it.ext) location.hash = "#/x/" + encodeURIComponent(it.ext.id);
    else if (it.kind === "ask") openPendingAskContext(it.pane_id);
    else if (sec === "needs" || !it.root_id) jumpToEntry(it.latest_id || it.id);
    else {
      enterTopicFilter(it.root_id, it.latest_id, it.latest_id, { fallbackTopic: it.topic });
      if (__S.pendingTopicSwitch) li.setAttribute("aria-busy", "true"); // until it is here (syncTodayPane)
    }
  }
  // As upstream: the request goes into the main chat's composer, for the human to send.
  function askTodaySummary() {
    const inp = superInputEl(), past = !!__S.todayDate, date = tdDayName(__S.todayDate || tdHubDay());
    if (!inp || inp.disabled || inp.dataset?.onbGated === "1") return;
    const text = past ? tx("today.askPast", "帮我总结 {date} 这一天：有哪些进展、收尾了什么、还剩什么没做完。", { date }) : tx("today.askNow", "帮我总结今天（{date}）：有哪些进展、收尾了什么、还剩什么没做完。", { date });
    closeToday();
    const own = !!String(inp.value || "").trim();
    if (!own && __S.replyTo) setReply(null);
    if (!inp.value.includes(text)) putInComposer(inp, text, own);
    else focusNS(inp);
  }
  todayPane.addEventListener("click", (e) => {
    const b = e.target.closest("[data-td]"), sec = b?.closest("[data-sec]"), name = sec?.dataset.sec, li = b?.closest(".td-row");
    switch (b?.dataset.td) {
      case "open": openTodayRow(name, li._item, li); break;
      case "prev": case "next": openToday(b.dataset.date === tdHubDay() ? "" : b.dataset.date); break;
      case "today": openToday(); break;
      case "ask": askTodaySummary(); break;
      case "retry": tdFailed = false; drawToday(); loadToday(); break;
      case "mine": tdMineOnly = !tdMineOnly; drawToday(); break;
      case "more":
        if (!tdWhole.delete(name)) tdWhole.add(name);
        drawToday();
        if (sec.getBoundingClientRect().top < todayPane.getBoundingClientRect().top) sec.scrollIntoView({ block: "start" });
        break;
      case "quote": {
        const { latest_id: id, summary, title, topic } = li._item; // the message itself: the summary may be another's words
        setReply(findChatEntryById(id) || { id, role: "calico", text: plainLine(summary) || title }, { mode: "quote", topic });
      }
    }
  });
  document.addEventListener("visibilitychange", () => { if (!document.hidden) loadToday(); });
  addEventListener("calico:lang", () => { buildToday(); drawToday(); });
  buildToday();
