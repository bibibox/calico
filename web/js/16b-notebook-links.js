  // ───────────────────────────── Saved links: the star over a link in the main chat, and the notebook's 链接 tab
  // GET /api/super/links lists them, newest first, as {url, title, entry, at}. POST to the same path saves one, renames
  // it ({url, title, rename}) or removes it ({url, remove}), and answers the whole list. The page changes at once
  // (list); calls go out one at a time (chain) and the last one's answer (hub) settles it, a failed change included.
  // seq: the newest call; gen: bumped on sign-out, drops answers in flight; asked: a list is held or on its way;
  // edit: the url whose title is being typed.
  const NOTES_COMPACT_LINKS = 3;
  const savedLinks = { list: null, hub: null, err: "", rev: 0, seq: 0, gen: 0, asked: false, chain: Promise.resolve(), edit: "" };
  let _npLinksSig = "";
  const savedLinkOf = (url) => savedLinks.list?.find((x) => x.url === url);
  const savedLinkTitle = (s) => [...String(s || "").replace(/\s+/g, " ").trim()].slice(0, PLK_TITLE_MAX).join("");
  // Only well-formed http(s) rows ever reach an href.
  const savedLinksParse = (r) => (Array.isArray(r?.links) ? r.links : []).filter((x) => x && typeof x.title === "string" && /^https?:\/\//i.test(x.url));

  function setSavedLinks(list) {
    const sig = (l) => l && l.map((x) => [x.url, x.title, x.entry || "", x.at].join("\x1f")).join("\x1e");
    if (sig(list) !== sig(savedLinks.list)) savedLinks.rev++;
    savedLinks.list = list;
    renderNotebookLinks();
    syncLinkStar();
  }
  function savedLinksCall(body) {
    const s = savedLinks, seq = ++s.seq, gen = s.gen;
    s.asked = true;
    s.chain = s.chain.then(async () => {
      if (gen !== s.gen) return;
      let r = null, fail = null;
      try { r = await api("/api/super/links", { body, local: true }); } catch (err) { fail = err; }
      if (gen !== s.gen) return;
      if (!fail) s.hub = savedLinksParse(r);
      if (fail && body && !fail.authRevoked) toast(tx("notes.linkFailed", "收藏没有更新：{msg}", { msg: fail.message }), "attn");
      s.err = s.hub ? "" : fail.message;
      if (seq !== s.seq) return;
      s.asked = !!s.hub;
      setSavedLinks(s.hub);
    });
  }
  // With the notebook's own load (16), and when a star needs to know; a failed read is tried again then.
  function loadSavedLinks() { if (!savedLinks.asked) savedLinksCall(); }
  function resetSavedLinks() {
    savedLinks.gen++;
    Object.assign(savedLinks, { hub: null, err: "", asked: false, chain: Promise.resolve(), edit: "" });
    hideLinkStar();
    setSavedLinks(null);
  }
  function saveLink(x) {
    setSavedLinks([...(savedLinks.list || []).filter((y) => y.url !== x.url), x].sort((a, b) => b.at - a.at));
    savedLinksCall(x);
  }
  function unsaveLink(url) {
    const x = savedLinkOf(url);
    if (!x) return;
    setSavedLinks(savedLinks.list.filter((y) => y !== x));
    savedLinksCall({ url, remove: true });
    toast(tx("notes.linkRemoved", "已取消收藏「{title}」", { title: x.title }), "", { key: "saved-link", ttl: 6000, action: { label: tx("common.undo", "撤销"), run: () => saveLink(x) } });
  }

  // ── the notebook's tab: rows as the bookmarks', but a link that opens the page, with its own actions
  function savedLinkRowHTML(x, grouped) {
    const u = esc(x.url), ico = plkSvg(PLK_ART[plkKind(x.url)]);
    if (savedLinks.edit === x.url) {
      return `<div class="np-link-row" role="listitem"><span class="np-link-a">${ico}<input class="np-link-input" id="np-link-edit" maxlength="${PLK_TITLE_MAX}" autocomplete="off" spellcheck="false" aria-label="${esc(tx("notes.linkTitleAria", "链接标题"))}" value="${esc(x.title)}"></span></div>`;
    }
    const act = (name, label, icon) => `<button type="button" data-nl-act="${name}" data-nl-url="${u}" title="${esc(label)}" aria-label="${esc(`${label} · ${x.title}`)}">${icon}</button>`;
    return `<div class="np-link-row" role="listitem"><a class="np-link-a" href="${u}" target="_blank" rel="noopener noreferrer" title="${esc(`${x.title}\n${x.url}`)}">${ico}<span class="np-pin-txt">${esc(x.title)}</span><span class="np-pin-time">${esc(pinTimeInfo(x.at, grouped).when)}</span></a><span class="np-link-acts">`
      + (x.entry ? act("goto", tx("notes.linkGoto", "回到原消息"), plkSvg("M9 14L4 9l5-5M4 9h10a6 6 0 0 1 6 6v5")) : "")
      + act("edit", tx("notes.linkRename", "改标题"), PROJ_EDIT_SVG) + act("rm", tx("notes.linkUnsave", "取消收藏"), ICON_X) + `</span></div>`;
  }
  function renderNotebookLinks() {
    const all = savedLinks.list || [], total = all.length, expanded = isNotebookExpanded();
    const cntEl = $("#np-links-cnt"), listEl = $("#np-links-list");
    if (cntEl) cntEl.textContent = total ? String(total) : "";
    _npHasExtraLinks = total > NOTES_COMPACT_LINKS;
    if (npLinksMoreEl && _npHasExtraLinks) {
      npLinksMoreEl.textContent = `+${total - NOTES_COMPACT_LINKS}`;
      npLinksMoreEl.title = tx("notes.moreLinksTitle", "展开查看全部 {n} 个链接", { n: total });
    }
    syncSection1MorePills();
    // A title being typed stays put; the list catches up once it is done.
    if (!listEl || (savedLinks.edit && $("#np-link-edit"))) return;
    const sig = [curLang(), expanded, dayBounds(), savedLinks.rev, savedLinks.edit, savedLinks.err].join("|");
    if (sig === _npLinksSig) return;
    _npLinksSig = sig;
    // Only changed rows are rewritten, so a click that ends a title's typing still lands on another row.
    if (total) {
      projPatch(listEl, expanded ? pinGroupRows(all, savedLinkRowHTML) : all.slice(0, NOTES_COMPACT_LINKS).map((x) => [x.url, savedLinkRowHTML(x, false)]));
      return;
    }
    const note = savedLinks.list ? tx("notes.linkEmpty", "还没有收藏链接。鼠标停在对话里的链接上，点星标即可收藏。")
      : savedLinks.err ? tx("notes.linkLoadFailed", "收藏的链接读取失败：{msg}", { msg: savedLinks.err }) : "";
    projPatch(listEl, note ? [["note", `<div class="np-empty" role="status">${esc(note)}</div>`]] : []);
  }
  function editSavedLink(url) {
    savedLinks.edit = url;
    renderNotebookLinks();
    const inp = $("#np-link-edit");
    inp?.focus();
    inp?.select();
  }
  function endSavedLinkEdit(save, refocus) {
    const url = savedLinks.edit, x = savedLinkOf(url), title = savedLinkTitle($("#np-link-edit")?.value);
    if (!url) return;
    savedLinks.edit = "";
    if (save && x && title && title !== x.title) {
      setSavedLinks(savedLinks.list.map((y) => (y === x ? { ...x, title } : y)));
      savedLinksCall({ url, title, rename: true });
    } else renderNotebookLinks();
    if (refocus) [...($("#np-links-list")?.querySelectorAll(".np-link-a[href]") || [])].find((a) => a.getAttribute("href") === url)?.focus();
  }
  (() => {
    const listEl = $("#np-links-list");
    listEl?.addEventListener("click", (ev) => {
      const { nlAct: act, nlUrl: url } = ev.target.closest("[data-nl-act]")?.dataset || {};
      if (!act) return;
      ev.preventDefault();
      ev.stopPropagation();
      if (act === "edit") editSavedLink(url);
      else if (act === "goto") jumpToPinnedMessage(savedLinkOf(url)?.entry);
      else {
        unsaveLink(url);
        npTabLinksBtn?.focus({ preventScroll: true });
      }
    });
    listEl?.addEventListener("keydown", (ev) => {
      if (ev.target.id !== "np-link-edit" || ev.isComposing || ev.keyCode === 229 || (ev.key !== "Enter" && ev.key !== "Escape")) return;
      ev.preventDefault();
      ev.stopPropagation();
      endSavedLinkEdit(ev.key === "Enter", true);
    });
    listEl?.addEventListener("focusout", (ev) => { if (ev.target.id === "np-link-edit") endSavedLinkEdit(true); });
  })();
  // Another window may have changed them meanwhile.
  document.addEventListener("visibilitychange", () => { if (!document.hidden && savedLinks.hub) savedLinksCall(); });

  // ── the star: one button for the page, over the middle of the link the pointer rests on (or the keyboard is at)
  // in the main chat or its topic drawer. It holds what it saves, as a repaint may replace the link under it.
  const STAR_LINKS = ':is(#super-thread .msg, #td-list .td-node) a:is([href^="http://"], [href^="https://"]):not(.btn, .src-badge)';
  const linkStar = { el: null, a: null, link: null, showT: 0, hideT: 0 };
  function starLinkOf(t) {
    const a = t?.closest?.(STAR_LINKS);
    return a && !plkUrlBad(a.href) ? a : null;
  }
  function syncLinkStar() {
    const { el, link } = linkStar;
    if (!el || !link) return;
    const on = !!savedLinkOf(link.url), lbl = on ? tx("notes.linkUnsave", "取消收藏") : tx("notes.linkSave", "收藏链接");
    el.setAttribute("aria-pressed", String(on));
    el.setAttribute("aria-label", lbl);
    el.title = lbl;
  }
  function showLinkStar(a, y) {
    if (!a.isConnected) return;
    if (!linkStar.el) {
      const el = linkStar.el = document.createElement("button");
      el.type = "button";
      el.className = "link-star";
      el.innerHTML = plkSvg("M12 3.6l2.6 5.3 5.8.8-4.2 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.6 9.7l5.8-.8z");
      el.addEventListener("mousedown", (ev) => ev.preventDefault()); // a draft keeps its caret
      el.addEventListener("click", () => {
        const x = linkStar.link;
        if (x) savedLinkOf(x.url) ? unsaveLink(x.url) : saveLink({ ...x, at: Date.now() });
      });
      document.body.appendChild(el);
    }
    stopLinkStarTimers();
    loadSavedLinks();
    const entry = a.closest("[data-entry-id]")?.dataset.entryId || a.closest(".msg[data-id]")?.dataset.id || "";
    linkStar.a = a;
    // Its own words name it; a bare address, without the scheme.
    const words = savedLinkTitle(a.textContent);
    // A stray % is fine to a browser but not to the Hub.
    const url = a.href.replace(/%(?![0-9a-f]{2})/gi, "%25");
    linkStar.link = { url, title: words && !/^https?:\/\//i.test(words) ? words : urlLabel(a.href), entry: /^e\d+$/.test(entry) ? entry : "" };
    linkStar.el.hidden = false;
    placeLinkStar(y);
    syncLinkStar();
  }
  // A wrapped link has a box per line: the star goes over the one at y, or the first.
  function placeLinkStar(y) {
    const { el, a } = linkStar, rects = [...a.getClientRects()];
    const r = rects.find((q) => y >= q.top - 2 && y <= q.bottom + 2) || rects[0];
    if (!r) return hideLinkStar();
    const w = el.offsetWidth, top = r.top - el.offsetHeight + 1;
    el.style.left = `${Math.round(Math.max(4, Math.min((r.left + r.right - w) / 2, document.documentElement.clientWidth - w - 4)))}px`;
    el.style.top = `${Math.round(top < 4 ? r.bottom - 1 : top)}px`;
  }
  function stopLinkStarTimers() {
    clearTimeout(linkStar.showT);
    clearTimeout(linkStar.hideT);
    linkStar.showT = linkStar.hideT = 0;
  }
  function hideLinkStar() {
    stopLinkStarTimers();
    linkStar.a = linkStar.link = null;
    if (linkStar.el) linkStar.el.hidden = true;
  }
  // 0.2s on a link shows the star, so passing over one doesn't; 0.25s off both hides it, time enough to reach it.
  // Resting on another line of the link moves it there. With a button down (selecting text) it stays out of the way:
  // a selection dragged onto it would run to the end of the page.
  document.addEventListener("pointerover", (ev) => {
    if (ev.pointerType === "touch" || ev.buttons) return;
    if (linkStar.el?.contains(ev.target)) return stopLinkStarTimers();
    // A scroll moves the page under a pointer at rest; the keyboard's star is not its to move or hide.
    if (linkStar.a && [linkStar.a, linkStar.el].some((e) => e.matches(":focus-visible"))) return;
    const a = starLinkOf(ev.target);
    if (a && a === linkStar.a) stopLinkStarTimers();
    clearTimeout(linkStar.showT);
    if (linkStar.a && a !== linkStar.a && !linkStar.hideT) linkStar.hideT = setTimeout(hideLinkStar, 250);
    if (a) linkStar.showT = setTimeout(showLinkStar, 200, a, ev.clientY);
  });
  document.addEventListener("pointerdown", (ev) => { if (!linkStar.el?.contains(ev.target)) hideLinkStar(); }, true);
  document.addEventListener("pointerout", (ev) => { if (!ev.relatedTarget) hideLinkStar(); }); // out of the window
  // Scrolled away from the pointer it goes; the keyboard's keeps it, as focus itself may scroll.
  document.addEventListener("scroll", (ev) => {
    if (!linkStar.a || !ev.target.contains?.(linkStar.a)) return;
    if ([linkStar.a, linkStar.el].includes(document.activeElement)) placeLinkStar();
    else hideLinkStar();
  }, { capture: true, passive: true });
  // Keyboard: Tab goes from a link to its star, then on to what follows the link; Escape there only puts the star away.
  document.addEventListener("focusin", (ev) => {
    const a = starLinkOf(ev.target);
    if (a?.matches(":focus-visible")) showLinkStar(a);
    else if (linkStar.a && ev.target !== linkStar.el) hideLinkStar();
  });
  document.addEventListener("keydown", (ev) => {
    const { a, el } = linkStar, onStar = ev.target === el;
    if (!a) return;
    if (ev.key === "Escape") {
      if (onStar || ev.target === a) ev.preventDefault();
      if (onStar) a.focus();
      hideLinkStar();
    } else if (ev.key === "Tab" && onStar) {
      if (ev.shiftKey) ev.preventDefault();
      a.focus();
    } else if (ev.key === "Tab" && ev.target === a && !ev.shiftKey) {
      ev.preventDefault();
      el.focus();
    }
  }, true);
