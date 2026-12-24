  // ───────────────────────────── asking the user first
  // The page's own confirm() and prompt(). askUser(q) resolves to true (with input, the trimmed text) on ok and to
  // false on any other way out. Whoever waits always hears back: leaving the page (route) or being signed out
  // (showLogin) is a no to every question (dropAsks). Unlike the browser's, the page lives on meanwhile, so what is
  // done with the answer is for what was asked about, not for what the page shows by then.
  // q: { icon, title, warn, text: [paragraph], ok, danger, input: { placeholder }, keep }. danger: a red ok, and Enter
  // says no; keep: the message this question holds back (askedKeep).
  const ASK_ICONS = {
    swap: "M4 8h14l-3.5-3.5M20 16H6l3.5 3.5",
    shield: "M12 3l7 3v5.5c0 4.2-2.9 7.6-7 9.5-4.1-1.9-7-5.3-7-9.5V6zM12 8.5v4M12 15.8h.01",
    close: "M6 6l12 12M18 6L6 18",
    restart: "M20 11a8 8 0 1 0-2.3 6.3M20 5v6h-6",
    term: "M4 6l6 6-6 6M12 18h8",
    trash: "M3 6h18M9 6V3h6v3M5 6l1 14a1 1 0 0 0 1 1h10a1 1 0 0 0 1-1l1-14M10 10v7m4-7v7",
    out: "M10 4H5v16h5M15 8l4 4-4 4M19 12H9",
    edit: "M4 20h4L19 9l-4-4L4 16z",
  };
  const asks = []; // the first is on screen, the rest wait their turn
  function askUser(q) {
    return new Promise((done) => { if (asks.push({ ...q, done }) === 1) showAsk(); });
  }
  function showAsk() {
    const q = asks[0], d = (q.dialog = document.createElement("dialog")), focus = (on) => (on ? " autofocus" : "");
    d.className = "ask-user" + (q.danger ? " is-danger" : "");
    d.setAttribute("aria-labelledby", "ask-user-title");
    d.innerHTML = `<form method="dialog"><h2 id="ask-user-title"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="${ASK_ICONS[q.icon]}"/></svg><span>${esc(q.title)}</span></h2>`
      + (q.warn ? `<p class="warn">${esc(q.warn)}</p>` : "") + (q.text || []).map((p) => `<p>${esc(p)}</p>`).join("")
      + (q.input ? `<input type="text" class="mono" aria-labelledby="ask-user-title" placeholder="${esc(q.input.placeholder || "")}" autocomplete="off" autocapitalize="off" spellcheck="false" autofocus>` : "")
      + `<footer><button type="button"${focus(q.danger)}>${esc(tx("common.cancel", "取消"))}</button>`
      + `<button type="submit" class="confirm" value="ok"${focus(!q.danger && !q.input)}>${esc(q.ok)}</button></footer></form>`;
    d.querySelector("footer button").addEventListener("click", () => d.close());
    d.addEventListener("close", () => {
      removeEventListener("keydown", askKeys, true);
      d.remove();
      asks.shift();
      q.done(d.returnValue === "ok" && (!q.input || d.querySelector("input").value.trim()));
      if (asks.length) showAsk();
    });
    document.body.append(d);
    addEventListener("keydown", askKeys, true);
    d.showModal();
  }
  // Keys do only what the browser makes of them in the dialog: no shortcut of the page's hears them, and an Enter still
  // held down from what asked is no answer.
  function askKeys(e) {
    e.stopImmediatePropagation();
    if (e.repeat && e.key === "Enter") e.preventDefault();
  }
  function dropAsks() {
    for (const q of asks.splice(1)) q.done(false);
    asks[0]?.dialog.close();
  }
  const askedKeep = () => asks.find((q) => q.keep)?.keep || "";

