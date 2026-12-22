  // ───────────────────────────── browser notification triage (pure module)
  function hasNotifyOptions(e) {
    return Array.isArray(e?.options) && e.options.some((o) =>
      typeof o === "string" ? !!o.trim() : !!(o && typeof o === "object" && String(o.label || o.text || "").trim())
    );
  }

  function isSettledNotifyEntry(e) {
    return !!(e && (e.pick || e.picked || e.resolved || e.dismissed));
  }

  function classifyBrowserNotifyEntry(e, isHidden) {
    if (!e || !e.id || isHidden?.(e)) return null;
    const mk = (level, priority) => ({ level, priority, eventKey: "entry:" + e.id, tag: "calico-entry-" + e.id });
    if (e.role === "calico") {
      if (e.tone === "error") return mk("error", 3);
      if (isSettledNotifyEntry(e)) return null;
      if (hasNotifyOptions(e)) return mk("decision", 2);
      return e.check ? mk("check", 1) : null;
    }
    if (e.role === "event" && e.kind === "reminder") return mk("reminder", 1);
    return e.role === "event" && e.tone === "error" ? mk("error", 3) : null;
  }

  function trimBoundedSet(set, max, keepN) {
    if (set.size <= max) return;
    const keep = [...set].slice(-keepN);
    set.clear();
    for (const v of keep) set.add(v);
  }

  function createEntryNotifyTracker() {
    let primed = false, lastNum = 0;
    const seenIds = new Set(), notifiedKeys = new Set();
    return {
      collect(entries, opts = {}) {
        const list = Array.isArray(entries) ? entries : [];
        const idNum = opts.idNum || (() => 0);
        const rel = list.filter((e) => e && e.id && (e.role === "calico" || e.role === "event"));
        if (!primed || !opts.allowNotify) {
          for (const e of rel) {
            seenIds.add(e.id);
            const n = idNum(e.id);
            if (n > lastNum) lastNum = n;
          }
          trimBoundedSet(seenIds, 600, 300);
          primed = true;
          return null;
        }
        let winner = null;
        for (const e of rel) {
          if (seenIds.has(e.id)) continue;
          seenIds.add(e.id);
          const n = idNum(e.id);
          if (n !== 0 && n <= lastNum) continue;
          if (n > lastNum) lastNum = n;
          const meta = classifyBrowserNotifyEntry(e, opts.isHidden);
          if (!meta || notifiedKeys.has(meta.eventKey)) continue;
          if (!winner || meta.priority >= winner.meta.priority) winner = { entry: e, meta };
        }
        trimBoundedSet(seenIds, 600, 300);
        if (!winner || opts.canDeliver === false) return null;
        notifiedKeys.add(winner.meta.eventKey);
        trimBoundedSet(notifiedKeys, 600, 300);
        return winner;
      },
      reset() { primed = false; lastNum = 0; seenIds.clear(); notifiedKeys.clear(); },
    };
  }

  // The Hub's transition (pane_transitions.go) is the only word on a session newly
  // needing you: one episode (transition_id) alerts this client once, as soon as it
  // can show it. None, as an older Hub sends, alerts nothing: never guessed here from
  // the frame before. deliveredId: the episode this client last let go for the pane;
  // primed: it saw the pane the frame before. Only a fresh row with an id speaks for
  // the Hub ("-": none open now): one without (a GET of /api/state) or a stale one
  // (its machine's last full read) keeps the episode let go and alerts nothing, though
  // a first look still takes a stale row's episode as already shown.
  function hubAgentTransition(agent, deliveredId, opts = {}) {
    const kind = agent?.transition || "", id = agent?.transition_id || "", pk = String(agent?.pane_id || "");
    const quiet = { toastKind: "", toastSeverity: "", browserNotify: null, deliveredId: kind && id === deliveredId ? id : "" };
    if (opts.primed && (!id || agent.stale)) return { ...quiet, deliveredId };
    if (!kind || id === deliveredId || (kind === "blocked" && !opts.askVisible)) return quiet;
    if (!opts.primed || (kind !== "blocked" && opts.managed)) return { ...quiet, deliveredId: id };
    return {
      toastKind: kind,
      toastSeverity: kind === "done" ? "" : "attn",
      browserNotify: kind === "done" ? null : { level: kind, eventKey: `agent-${kind}:${pk}`, tag: `calico-${kind}-${pk}` },
      deliveredId: id,
    };
  }
