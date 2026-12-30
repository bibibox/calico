  // ── Today: one day's doings over the main chat, which goes on underneath, its place and its draft as they are.
  // Which day shows and the ways in and out are here; 17b-today-view.js draws it (/app-today.js, today.css), loaded on
  // first use.
  var todayOpen = false, todayDate = ""; // the day shown, "" for the current one
  var _todayPlace = null; // { date, top, root }: where it was left for a topic (root) or a message, to come back to
  const todayPane = $("#today-pane");
  function todayHash() { return `#/calico?view=today${todayDate ? `&date=${todayDate}` : ""}`; }

  // opts: skipHash, immediate (the page is only now opening: no animation).
  function openToday(date = "", opts = {}) {
    const was = todayOpen, sw = pendingTopicSwitch, slideDir = was || opts.immediate ? "" : _tfResolveDir(_tfShownTarget(), { type: "today" });
    clearPendingTopicSwitch({ cancel: true, rerender: false });
    todayOpen = true;
    todayDate = /^\d{4}-\d\d-\d\d$/.test(date) && Date.parse(date) ? date : "";
    if (activeThreadRoot) exitTopicFilter({ skipHash: true, immediate: true });
    else if (sw) renderSuper({ noEnterAnim: true }); // only now: drawn uncovered, what came meanwhile would count as read
    if (!opts.skipHash && location.hash !== todayHash()) pushHash(todayHash());
    syncTopicStageUI();
    if (slideDir) playTfAnim(todayPane, slideDir);
    const place = _todayPlace?.date === todayDate ? _todayPlace.top : 0;
    _todayPlace = null;
    if (mountAppTodayIfRegistered()) _todayApi.showToday(place);
    else ensureAppTodayLoaded().then((v) => { if (todayOpen) v.showToday(place); }, (err) => {
      if (!todayOpen) return;
      toast(lazyFailText(err, tx("today.loadFailed", "「今日」加载失败，请重试")), "attn");
      closeToday();
    });
  }
  // Back to the main chat. opts: skipHash, away (on to a message or another page: the chat's own place is not wanted).
  function closeToday(opts = {}) {
    if (!todayOpen) return;
    clearPendingTopicSwitch({ cancel: true });
    leaveToday();
    if (!opts.away) _todayPlace = null;
    if (!opts.skipHash) pushHash("#/calico");
    syncTopicStageUI();
    if (opts.away) { pendingUnreadAnchorOnVisible = false; return; }
    if (!flushPendingUnreadAnchor()) snapCalicoStickBottom();
    playTfAnim($("#super-thread"), "prev");
  }
  function leaveToday() {
    if (!todayOpen) return;
    _todayPlace = { date: todayDate, top: todayPane.scrollTop };
    todayOpen = false;
    todayDate = "";
  }
  // For syncTopicStageUI: a topic shown takes Today's place. Returns whether Today shows.
  function syncTodayPane() {
    if (todayOpen && activeThreadRoot) {
      if (pendingUnreadAnchorOnVisible) { // what came meanwhile is shown first once the chat is back (exitTopicFilter)
        pendingUnreadAnchorOnVisible = false;
        _topicFilterSavedMainPos = null;
      }
      leaveToday();
      _todayPlace.root = activeThreadRoot;
    } else if (_todayPlace && _todayPlace.root !== activeThreadRoot) _todayPlace.root = ""; // that visit is over
    $("#v-calico").classList.toggle("is-today", todayOpen);
    todayPane.hidden = !todayOpen;
    if (!pendingTopicSwitch) todayPane.querySelector("[aria-busy]")?.removeAttribute("aria-busy");
    return todayOpen;
  }
  // As the chat redraws: Today asks again once anything it is made of has changed.
  function refreshToday(notebookSig) {
    if (todayOpen) _todayApi?.refreshToday([notebookSig, sup.today_sig, todoSig(), readCursorId, topicReadsSig()].join("|"));
  }
