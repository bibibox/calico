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
    hideLinkAction();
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

  // One floating action for links in chat. A star saves a web link in the
  // main chat. A pencil opens the delivered file's review in a personal reply.
  const ACTION_LINKS = '#super-thread .msg a:is([href^="http://"], [href^="https://"]):not(.btn, .src-badge), a.fpath[data-output-at]';
  let linkAction, linkButton, linkShowT, linkHideT;
  const linkButtonVisible = () => linkButton && !linkButton.hidden;
  function actionLinkOf(t) {
    const a = t?.closest?.(ACTION_LINKS);
    return a && (a.dataset.outputAt != null || !plkUrlBad(a.href)) ? a : null;
  }
  function syncLinkStar() {
    const link = linkAction?.link;
    if (!link) return;
    const on = !!savedLinkOf(link.url), lbl = on ? tx("notes.linkUnsave", "取消收藏") : tx("notes.linkSave", "收藏链接");
    linkButton.setAttribute("aria-pressed", String(on));
    linkButton.setAttribute("aria-label", lbl);
    linkButton.title = lbl;
  }
  function createLinkButton() {
    const el = document.createElement("button");
    el.type = "button";
    el.addEventListener("mousedown", (ev) => ev.preventDefault()); // a draft keeps its caret
    el.addEventListener("click", () => {
      const { a, link, review } = linkAction || {};
      if (link) savedLinkOf(link.url) ? unsaveLink(link.url) : saveLink({ ...link, at: Date.now() });
      else if (review && a.isConnected) {
        if (document.activeElement === el) a.focus();
        hideLinkAction();
        porOpen(review);
      }
    });
    document.body.appendChild(el);
    return el;
  }
  async function showLinkAction(a, y) {
    if (!a.isConnected) return;
    if (a === linkAction?.a && linkButtonVisible()) {
      stopLinkTimers();
      return placeLinkButton(y);
    }
    hideLinkAction();
    const action = linkAction = { a };
    if (a.dataset.outputAt != null) {
      action.review = await replyOutputReview(a);
      if (action !== linkAction) return;
      if (!action.review || !a.isConnected) return hideLinkAction();
    }
    const el = linkButton ||= createLinkButton();
    if (action.review) {
      el.className = "link-action link-pencil";
      el.innerHTML = PROJ_EDIT_SVG;
      el.removeAttribute("aria-pressed");
      el.title = tx("review.notes", "批注");
      el.setAttribute("aria-label", el.title);
    } else {
      el.className = "link-action link-star";
      el.innerHTML = plkSvg("M12 3.6l2.6 5.3 5.8.8-4.2 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.6 9.7l5.8-.8z");
      loadSavedLinks();
      const entry = a.closest("[data-entry-id]")?.dataset.entryId || a.closest(".msg[data-id]")?.dataset.id || "";
      // Keep the words and address that were shown even if a repaint replaces the link.
      const words = savedLinkTitle(a.textContent);
      const url = a.href.replace(/%(?![0-9a-f]{2})/gi, "%25");
      action.link = { url, title: words && !/^https?:\/\//i.test(words) ? words : urlLabel(a.href), entry: /^e\d+$/.test(entry) ? entry : "" };
      syncLinkStar();
    }
    el.hidden = false;
    placeLinkButton(y);
  }
  // A wrapped link has a box per line: use the one at y, or the first.
  function placeLinkButton(y) {
    const el = linkButton, rects = [...linkAction.a.getClientRects()];
    const r = rects.find((q) => y >= q.top - 2 && y <= q.bottom + 2) || rects[0];
    if (!r) return hideLinkAction();
    const w = el.offsetWidth, top = r.top - el.offsetHeight + 1;
    el.style.left = `${Math.round(Math.max(4, Math.min((r.left + r.right - w) / 2, document.documentElement.clientWidth - w - 4)))}px`;
    el.style.top = `${Math.round(top < 4 ? r.bottom - 1 : top)}px`;
  }
  function stopLinkTimers() {
    clearTimeout(linkShowT);
    clearTimeout(linkHideT);
    linkShowT = linkHideT = 0;
  }
  function hideLinkAction() {
    stopLinkTimers();
    linkAction = null;
    if (linkButton) linkButton.hidden = true;
  }
  // A short delay on both sides avoids flashes and leaves time to reach the
  // button. With a button down (selecting text) it stays out of the way.
  document.addEventListener("pointerover", (ev) => {
    if (ev.pointerType === "touch" || ev.buttons) return;
    if (linkButton?.contains(ev.target)) return stopLinkTimers();
    const current = linkAction?.a;
    if (current && (current.matches(":focus-visible") || linkButton?.matches(":focus-visible"))) return;
    const a = actionLinkOf(ev.target);
    // Drop an unfinished lookup as soon as the pointer moves to another link.
    if (current && current !== a && !linkButtonVisible()) hideLinkAction();
    if (a) {
      stopLinkTimers();
      linkShowT = setTimeout(showLinkAction, 200, a, ev.clientY);
    } else {
      clearTimeout(linkShowT);
      if (linkAction && !linkHideT) linkHideT = setTimeout(hideLinkAction, 250);
    }
  });
  document.addEventListener("pointerdown", (ev) => { if (!linkButton?.contains(ev.target)) hideLinkAction(); }, true);
  document.addEventListener("pointerout", (ev) => { if (!ev.relatedTarget) hideLinkAction(); });
  // A keyboard user's focus may itself scroll the link.
  document.addEventListener("scroll", (ev) => {
    const a = linkAction?.a;
    if (!a || !ev.target.contains?.(a)) return;
    if (![a, linkButton].includes(document.activeElement)) hideLinkAction();
    else if (linkButtonVisible()) placeLinkButton();
  }, { capture: true, passive: true });
  // Tab goes to the button and back into the document after the link.
  document.addEventListener("focusin", (ev) => {
    const a = actionLinkOf(ev.target);
    if (a?.matches(":focus-visible")) showLinkAction(a);
    else if (ev.target !== linkButton) hideLinkAction();
  });
  document.addEventListener("keydown", (ev) => {
    const a = linkAction?.a, onButton = ev.target === linkButton;
    if (!a) return;
    if (ev.key === "Escape") {
      if (onButton || ev.target === a) ev.preventDefault();
      if (onButton) a.focus();
      hideLinkAction();
    } else if (ev.key === "Tab" && onButton) {
      if (ev.shiftKey) ev.preventDefault();
      a.focus();
    } else if (ev.key === "Tab" && ev.target === a && !ev.shiftKey && linkButtonVisible()) {
      ev.preventDefault();
      linkButton.focus();
    }
  }, true);
