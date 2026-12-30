  // ───────────────────────────── the send button: a fish is the message, the cat the agent
  // Its look follows the button, and the stop laid over it in #composer (09-calico.css). form.dataset.feed is what plays
  // on top: send (the fish leaps and the cat catches it), wait (it looks out until the run shows), done (it slips off and
  // leaves the bones) or stop (the same, cut short: no bones).
  const FEED_MS = { send: 1000, wait: 8000, done: 1450, stop: 620 };
  const FEED_ART = '<i class="feed" aria-hidden="true"><i class="fs-cat"><i class="fs-head">'
    + '<svg viewBox="0 0 32 32"><path class="fs-ear" d="M5.4 15 6 4.6 14.6 9.4Z"/><path class="fs-ear" d="M26.6 15 26 4.6 17.4 9.4Z"/></svg>'
    + '<i class="fs-face"></i><i class="fs-mouth"></i><i class="fs-eye"></i><i class="fs-eye"></i></i></i>'
    + '<svg class="fs-fish" viewBox="0 0 32 32"><circle class="fs-drop" cx="12" cy="22" r="1.6"/><circle class="fs-drop" cx="16" cy="22" r="1.9"/><circle class="fs-drop" cx="20" cy="22" r="1.5"/>'
    + '<g class="fs-tilt"><g class="fs-swim"><path class="fs-body fs-tail" d="M10.5 16 3.6 10.2C5.3 14 5.3 18 3.6 21.8Z"/><path class="fs-body" d="M28 16C23.5 8.6 14.5 8.4 9.6 16c4.9 7.6 13.9 7.4 18.4 0Z"/><circle class="fs-dot" cx="22.4" cy="14.4" r="1.5"/></g></g>'
    + '<path class="fs-bones" d="M4 11.5 7.5 16 4 20.5M7.5 16H22M11.5 12v8M15.5 11v10M19.2 12v8M22 11.8c3.6.6 5.4 2.6 6 4.2-.6 1.6-2.4 3.6-6 4.2Z"/></svg></i>';

  // after: what follows a caught fish. Without it the cat is done at once.
  function mountFeed(form, btn, after = () => "done") {
    btn.innerHTML = FEED_ART;
    form._feedAfter = after;
    // The fish swims while I type, and rests between two strokes so that it never jumps.
    btn.addEventListener("animationiteration", (e) => {
      if (e.animationName === "feed-bob" && performance.now() - form._typedAt > 2500) form.classList.remove("is-typing");
    });
  }

  function feedTyped(form) {
    form._typedAt = performance.now();
    form.classList?.add?.("is-typing");
  }

  function playFeed(form, what = "") {
    clearTimeout(form._feedTimer);
    if (form.classList?.contains?.("has-text") || document.hidden || prefersReducedMotion()) what = "";
    if (!what) {
      if (form.dataset) delete form.dataset.feed;
      return;
    }
    const head = (what === "done" || what === "stop") && form.querySelector(".fs-head");
    // It leaves from where it is; 36px down it is out of sight.
    if (head) form.style.setProperty("--feed-from", (parseFloat(getComputedStyle(head).translate?.split(" ")[1]) || 0) - 36 + "px");
    form.dataset.feed = what;
    form._feedTimer = setTimeout(() => playFeed(form, what === "send" ? form._feedAfter() : what === "wait" ? "stop" : ""), FEED_MS[what]);
  }

  // The stop of pane id shows (on) or not; no id: no chat on screen to play in. ended: its run is over by itself, neither
  // waiting for me nor failed. A fish in the air lands first, and then waits for the next run.
  function feedRun(form, stop, id, ended) {
    const on = !stop.hidden, was = form._feedRun;
    form._feedRun = on ? id : "";
    if (on) {
      if (was !== id) form._feedCut = false;
      if (form.dataset.feed !== "send") playFeed(form);
    } else {
      stop.classList.remove("is-hot");
      if (was && was === id && form.dataset.feed !== "send") playFeed(form, ended && !form._feedCut ? "done" : "stop");
    }
  }
