  // ───────────────────────────── Notebook Bookmarks Tab (紧凑单行 / 展开分组 / 跳回微闪)
  var NOTES_COMPACT_PINS = 3;
  var notesCurPinId = "";
  var _npPinsSig = "";
  var _npPinJumpTimer = 0;

  function pinTimeInfo(iso, grouped) {
    const d = iso ? new Date(iso) : null;
    if (!d || Number.isNaN(d.getTime())) return { grp: "earlier", when: "" };
    const now = new Date(), y = now.getFullYear(), m = now.getMonth(), day = now.getDate();
    const hm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
    const isZh = curLang() === "zh";
    if (d >= new Date(y, m, day)) return { grp: "today", when: hm };
    if (d >= new Date(y, m, day - 1)) return { grp: "yday", when: grouped ? hm : tx("notes.pinYesterday", "昨天") };
    if (d >= new Date(y, m, day - ((now.getDay() + 6) % 7))) {
      const wds = isZh ? ["周日", "周一", "周二", "周三", "周四", "周五", "周六"] : ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
      return { grp: "week", when: wds[d.getDay()] };
    }
    const md = `${d.getMonth() + 1}/${d.getDate()}`;
    return { grp: "earlier", when: d.getFullYear() === y ? md : `${d.getFullYear()}/${md}` };
  }
  // Rows, as [key, html], under 今天 / 昨天 / 本周 / 更早 by when each was saved (at); also the 链接 tab's (16b).
  function pinGroupRows(all, rowHTML) {
    const buckets = { today: [], yday: [], week: [], earlier: [] };
    for (const p of all) (buckets[pinTimeInfo(p.at, true).grp] || buckets.earlier).push(p);
    const out = [];
    for (const [key, label] of [["today", tx("notes.pinToday", "今天")], ["yday", tx("notes.pinYesterday", "昨天")], ["week", tx("notes.pinWeek", "本周")], ["earlier", tx("notes.pinEarlier", "更早")]]) {
      const rows = buckets[key];
      if (!rows.length) continue;
      out.push([key, `<div class="np-pin-grp"><span>${esc(label)}</span></div>`], ...rows.map((p) => [p.id || p.url, rowHTML(p, key === "today" || key === "yday")]));
    }
    return out;
  }
  function notebookPinRowHTML(p, grouped) {
    const rawSum = typeof stripNotebookInternalPrefix === "function" ? stripNotebookInternalPrefix(p.summary) : String(p.summary || "").trim();
    const sum = rawSum || p.summary || tx("calico.pinnedMsg", "书签消息");
    const ti = pinTimeInfo(p.at, grouped);
    const topic = typeof cleanNotebookTitle === "function" ? cleanNotebookTitle(p.topic) : cleanTopicText(p.topic);
    const tip = topic ? `${sum} · ${topic}` : sum;
    const unpinLbl = tx("calico.unpin", "取消书签");
    return `<div class="np-pin-row${notesCurPinId === p.id ? " is-cur" : ""}" role="listitem" tabindex="0" data-goto-pin="${esc(p.id)}" title="${esc(tip)}" aria-label="${esc(sum.slice(0, 48))}">${ICON_BOOKMARK_SM}<span class="np-pin-txt">${esc(sum)}</span>${ti.when ? `<span class="np-pin-time">${esc(ti.when)}</span>` : ""}<button type="button" class="np-pin-unpin" data-unpin="${esc(p.id)}" title="${esc(unpinLbl)}" aria-label="${esc(unpinLbl)}">${ICON_X}</button></div>`;
  }
  function syncNotebookPinCurrentMark() {
    for (const row of $("#np-pins-list")?.querySelectorAll?.(".np-pin-row") || []) {
      row.classList.toggle("is-cur", !!notesCurPinId && row.dataset.gotoPin === notesCurPinId);
    }
  }
  function renderNotebookPins(opts = {}) {
    const all = activePinned(), total = all.length;
    const cntEl = $("#np-pins-cnt");
    if (cntEl) cntEl.textContent = total > 0 ? String(total) : "";
    const isPins = typeof sidePaneActiveMode !== "undefined" && sidePaneActiveMode === "pins";
    const expanded = typeof isNotebookExpanded === "function" ? isNotebookExpanded() : (typeof notesExpanded !== "undefined" && !!notesExpanded);
    if (notesCurPinId && !all.some((p) => p.id === notesCurPinId)) notesCurPinId = "";
    const extra = Math.max(0, total - NOTES_COMPACT_PINS);
    if (typeof _npHasExtraPins !== "undefined") _npHasExtraPins = extra > 0;
    const moreEl = $("#np-pins-more");
    if (moreEl) {
      if (extra > 0) {
        moreEl.textContent = `+${extra}`;
        moreEl.title = tx("notes.morePinsTitle", "展开查看全部 {n} 条书签", { n: total });
      }
      const hideMore = !isPins || expanded || extra <= 0;
      moreEl.hidden = hideMore;
      moreEl.tabIndex = hideMore ? -1 : 0;
      moreEl.setAttribute("aria-hidden", hideMore ? "true" : "false");
    }
    const listEl = $("#np-pins-list");
    if (!listEl) return;
    const modeKey = total ? (expanded ? 1 : 0) : 0;
    const sig = `${curLang()}|${modeKey}|${dayBounds()}|${all.map((p) => `${p.id}|${p.at || ""}|${p.summary || ""}|${p.topic || ""}`).join("\x1e")}`;
    if (!opts.force && sig === _npPinsSig) {
      syncNotebookPinCurrentMark();
      return;
    }
    _npPinsSig = sig;
    if (!total) {
      listEl.innerHTML = `<div class="np-empty" role="status">${esc(tx("notes.pinEmpty", "暂无书签消息。悬停消息点书签即可收藏。"))}</div>`;
      return;
    }
    if (!expanded) {
      listEl.innerHTML = all.slice(0, NOTES_COMPACT_PINS).map((p) => notebookPinRowHTML(p, false)).join("");
      return;
    }
    listEl.innerHTML = pinGroupRows(all, notebookPinRowHTML).map(([, html]) => html).join("");
  }
  function jumpToPinnedMessage(id) {
    if (!id) return;
    notesCurPinId = id;
    syncNotebookPinCurrentMark();
    clearTimeout(_npPinJumpTimer);
    _npPinJumpTimer = 0;
    if (!isWideNotesViewport()) {
      DrawerShell.clearNotesOverlay({ force: true, sync: true });
      const delay = typeof prefersReducedMotion === "function" && prefersReducedMotion() ? 0 : 180;
      if (delay > 0) { _npPinJumpTimer = setTimeout(() => { _npPinJumpTimer = 0; jumpToEntry(id); }, delay); return; }
    }
    jumpToEntry(id);
  }
  (() => {
    const listEl = $("#np-pins-list");
    listEl?.addEventListener("click", (ev) => {
      const unpin = ev.target.closest("[data-unpin]");
      if (unpin) { ev.preventDefault(); ev.stopPropagation(); if (notesCurPinId === unpin.dataset.unpin) notesCurPinId = ""; togglePin(unpin.dataset.unpin, false); return; }
      const row = ev.target.closest("[data-goto-pin]");
      if (!row) return;
      ev.preventDefault(); ev.stopPropagation();
      jumpToPinnedMessage(row.dataset.gotoPin);
    });
    listEl?.addEventListener("keydown", (ev) => {
      if ((ev.key !== "Enter" && ev.key !== " ") || ev.target.closest("[data-unpin]")) return;
      const row = ev.target.closest("[data-goto-pin]");
      if (row) { ev.preventDefault(); jumpToPinnedMessage(row.dataset.gotoPin); }
    });
  })();
