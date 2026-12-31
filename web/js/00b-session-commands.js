  // ───────────────────────────── session commands
  // What the page does to a session (a message, keys, Ctrl-C, closing, stopping, forking, a takeover, the desktop
  // app, reopening, a new one) is one command on the target the user acted on, taken off its row right then
  // (paneCmd, stopCmd, extCmd, histCmd, launchCmd) and never looked up again after a wait. This Hub's own go to
  // POST /api/session/{action} {target, input}, which acts only while the target is still that run (its binding,
  // machine, worker run); a linked Hub's to that Hub alone, by its public API, ids untagged and the input as written:
  // nothing in it ("!hub" included) picks another Hub or is cut.

  // Where a row's commands go: its linked Hub, null for this Hub's own; false for a Hub no longer linked, where
  // nothing goes (never to this one in its stead).
  function rowHub(o) {
    return o?.hub ? hubs.find((x) => x.key === o.hub) || false : null;
  }
  // An id of a linked Hub's row as that Hub has it: its tag (tagIds, 11a's loadHubList) off.
  function bareId(s, k) {
    return k && s?.endsWith("!" + k) ? s.slice(0, -k.length - 1) : s || "";
  }
  // A live session. A terminal-backed one may name a worker run: w as given (the Worker drawer's, null for
  // none), else the one live on it now (liveWorkerOf). A linked Hub's names none.
  function paneCmd(v, w = liveWorkerOf(v)) {
    if (!v || v.unbound) return null;
    const k = v.hub;
    if (v.backend && v.id) return { hub: rowHub(v), backend: v.backend,
      target: { sid: v.sid, binding: v.binding, machine: bareId(v.machine, k), id: v.id } };
    return { hub: rowHub(v), ...(k && v.binding && actsOf(v).queue && { queues: true }), target: { sid: v.sid, binding: v.binding, machine: bareId(v.machine, k), pane_id: bareId(v.pane_id, k),
      workspace_id: bareId(v.workspace_id, k), terminal_id: v.terminal_id, ...(!k && w && { worker_id: w.id, worker_run: w.worker_run }) } };
  }
  // A worker run to stop, on its pane or with none.
  function stopCmd(w) {
    return { hub: null, target: { worker_id: w.id, worker_run: w.worker_run, machine: w.machine || "", pane_id: w.pane_id, workspace_id: w.workspace_id } };
  }
  // A session outside herdr: where a message lands and how a takeover goes, as its actions say.
  function extCmd(e) {
    const a = actsOf(e), k = e.hub;
    return { hub: rowHub(e), target: { id: bareId(e.id, k), sid: e.sid, machine: bareId(e.machine, k), kind: e.kind, session: e.session,
      binding: e.binding, via: a.via, takeover: a.takeover } };
  }
  // An ended session to reopen: this Hub rebuilds the rest from its record, a linked Hub is asked as ever (row).
  function histCmd(h) {
    const k = h.hub;
    return { hub: rowHub(h), row: h, target: { id: bareId(h.id, k), sid: h.sid, machine: bareId(h.machine, k), kind: h.kind, session: h.session } };
  }
  // A new session on machine, o its row (a machine's, a pane's) on its Hub.
  function launchCmd(o, machine) {
    return { hub: rowHub(o), target: { machine: bareId(machine, o?.hub) } };
  }
  // The same target, for queueing and confirming: the same Hub, pane, run and worker run.
  function cmdKey(c) {
    return c ? JSON.stringify([c.hub && c.hub.key, c.target]) : "";
  }
  // c: a command from the above; input as the action takes it: prompt, text, keys, fork, external-send and launch as
  // before; resume and resume-send their label, prompt and early; any other none. Answers and errors as before.
  // op: a delivery's operation id (newOpId, taken when the user sent it): this Hub's own command carries it
  // (X-Calico-Operation), a linked Hub's goes as ever; either way it settles as delivered() says.
  function sessionCommand(c, action, input = {}, op = "") {
    if (!c || c.hub === false) return Promise.reject(new Error(tx("detail.cantSend", "这个会话现在不能从这里发送；草稿会保留")));
    if (!c.hub) {
      const sent = api("/api/session/" + action, { body: { target: c.target, input }, local: true, headers: opHeaders(op) });
      return op ? delivered(sent) : sent;
    }
    const [path, body] = peerCommand(c, action, input);
    const sent = api(path, { body, peer: c.hub });
    return op ? delivered(sent) : sent;
  }
  // A delivery (a message from a composer, its shell text or Enter) is one operation: its id is Date.now()'s 13 digits,
  // a dot and 32 lowercase hex, the same for the request signed in again after a 401, a new one for each send by the user.
  function newOpId() {
    const b = new Uint8Array(16);
    if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") crypto.getRandomValues(b);
    else for (let i = 0; i < b.length; i++) b[i] = Math.floor(Math.random() * 256);
    return Date.now() + "." + Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
  }
  const opHeaders = (op) => (op ? { "X-Calico-Operation": op } : undefined);
  // What became of a delivery, by the Hub's word on its JSON (delivery): an answer resolves when it went in or was
  // taken (accepted, written, confirmed, held); one saying it never went in (rejected) or that nobody can tell (unknown)
  // throws as an error does. One saying nothing of it resolves as ever when it says anything (a linked Hub's, an older
  // Hub's); an empty or unreadable one (a body cut off: api()'s {}) is unknown. An error says its own, else rejected
  // where it was refused outright (a 4xx; a 401 never ran, nor did one whose signing in again failed), else unknown
  // (no answer: the network, a timeout; a gateway's or server's 5xx). Nothing here sends anything again.
  const DELIVERIES = new Set(["rejected", "accepted", "written", "confirmed", "held", "unknown"]);
  function deliveryOf(err) {
    const d = err?.delivery || err?.data?.delivery;
    return DELIVERIES.has(d) ? d : (err?.status >= 400 && err.status < 500) || err?.transient ? "rejected" : "unknown";
  }
  function delivered(p) {
    return p.then((r) => {
      const d = r?.delivery ?? (r && typeof r === "object" && Object.keys(r).length ? "" : "unknown");
      if (d === "" || (DELIVERIES.has(d) && d !== "rejected" && d !== "unknown")) return r;
      throw Object.assign(new Error(r?.error || r?.warning || r?.note || tx("detail.sendUnknown", "没法确定这条消息是否已经送到；请先在会话里核对，再决定是否重发")),
        { data: r, code: r?.code, delivery: d === "rejected" ? d : "unknown" });
    }, (err) => { throw Object.assign(err instanceof Error ? err : new Error(String(err)), { delivery: deliveryOf(err) }); });
  }
  // A linked Hub's: its public API, as any client of it asks. Forks, stops and early reopening are this Hub's own.
  function peerCommand({ target: t, row, backend, queues }, action, input) {
    if (backend) {
      const path = action === "prompt" ? `/api/agents/${encodeURIComponent(t.id)}/prompt` : paneURL(t.id, action);
      return [path + "?binding=" + encodeURIComponent(t.binding), input];
    }
    const x = (rest) => `/api/external/${encodeURIComponent(t.id)}/${rest}`;
    switch (action) {
      case "prompt": return [`/api/agents/${encodeURIComponent(t.pane_id)}/prompt`, input];
      case "text": case "keys": case "send-now": case "withdraw": return [paneURL(t.pane_id, action), input];
      case "queue": return [paneURL(t.pane_id, action) + "?binding=" + encodeURIComponent(t.binding), input];
      // Where it keeps a queue, the stop holds that too.
      case "interrupt": return queues ? peerCommand({ target: t }, "queue", { op: "stop" }) : [paneURL(t.pane_id, "keys"), { keys: ["ctrl+c"] }];
      case "close": return [`/api/workspaces/${encodeURIComponent(t.workspace_id)}/close`, {}];
      case "external-send": return [x("send"), input];
      case "takeover": case "reveal": return [x(action), {}];
      case "launch": return ["/api/agents", input];
      case "resume": case "resume-send": return ["/api/agents", { kind: row.kind, cwd: row.cwd, machine: t.machine, name: "", label: input.label,
        args: actsOf(row).resume, model: row.model || "", effort: row.effort || "", prompt: input.prompt }];
    }
  }
