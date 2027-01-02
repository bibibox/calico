  // ───────────────────────────── worker timeline & CoT renderers
  function ensureTlState(el) {
    if (!el._tlState) {
      el._tlState = {
        picks: new Map(),
        pickN: 0,
        openEarlierIds: new Set(),
        openStepIds: new Set(),
        openGroupIds: new Set(),
        copyPayloads: new Map(),
        lazyTurns: new Map(),
        lazyEarlier: new Map(),
        prevStepCounts: new Map(),
      };
    }
    return el._tlState;
  }
  function tlRawStepSig(item) {
    const m = item?.msg;
    if (!m) return "";
    if (m.step_id) return "sid:" + m.step_id;
    return `${m.kind || ""}|${m.started_at || 0}|${m.name || ""}|${m.started_at ? "" : String(m.text || m.input || "").slice(0, 48)}`; // its text may still grow
  }
  // The rows I opened or closed by hand, kept by their steps (st.picks, by step: open, and n, which pick it was) and in
  // this page alone: whatever rows the steps are drawn in next (paged in, out of view and back), a row stands as I last
  // left any of its steps, those that came later too (shareTlPicks); undefined, one I never touched, is the chat's to
  // say. A row whose steps are not read yet goes by its block.
  function tlRowSteps(seg) {
    return seg.steps?.length ? seg.steps.map(tlRawStepSig) : ["sid:" + (seg.block || seg.segKey)];
  }
  function tlRowPick(st, seg) {
    let last = null;
    if (st?.picks.size) for (const k of tlRowSteps(seg)) { const p = st.picks.get(k); if (p && !(last?.n > p.n)) last = p; }
    return last?.open;
  }
  function pickTlRow(el, segKey, open) {
    const st = ensureTlState(el), seg = el._tlTurns?.flatMap((t) => t.segments).find((s) => s.kind === "steps" && s.segKey === segKey);
    const pick = { open, n: ++st.pickN };
    if (seg) for (const k of tlRowSteps(seg)) st.picks.set(k, pick);
  }
  function shareTlPicks(st, turns, keep = 0) {
    if (!st.picks.size) return;
    for (let i = keep; i < turns.length; i++) for (const seg of turns[i].segments) {
      if (seg.kind !== "steps" || !seg.steps.length) continue;
      const keys = seg.steps.map(tlRawStepSig);
      const pick = keys.map((k) => st.picks.get(k)).reduce((x, p) => (p && !(x?.n > p.n) ? p : x), null);
      if (pick) for (const k of keys) if (!st.picks.has(k)) st.picks.set(k, pick);
    }
  }
  // The tail turn still going (streaming, waiting, held on an approval, retrying): its reply is not final yet.
  // canFork and the turn's render signature both read it, so a change redraws exactly what it gates.
  function liveTurnOpen(liveCtx) {
    return !!(liveCtx?.isLiveWorking || liveCtx?.isWaiting || liveCtx?.isBlocked || liveCtx?.isRetrying);
  }
  // How a chat's tail runs: the context its owner gave it (el._live, set where the chat opens: a worker's, a
  // pane's, an outside session's or a finished read), never told from the element itself.
  function resolveThreadLiveContext(el) {
    return el?._live?.() || idleLiveCtx(false);
  }
  // Nothing running: an idle tail, or an ended one.
  function idleLiveCtx(isEnded) {
    return { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: false, isEnded, liveTail: "" };
  }
  // A finished read (a history page, a reference): every turn is done.
  function endedLiveCtx() {
    return idleLiveCtx(true);
  }
  // The worker drawer's: its worker's status as the hub lists it, merged with the worker's live stream.
  function workerLiveCtx() {
    const ctx = resolveWorkerContext();
    const sub = ctx.past?.sub; // a session card's sub-agent: its tail runs while its card says it does, on a log still going
    if (sub) return sub.status === "running" && !sessEnded(ctx.past.card) ? { ...idleLiveCtx(false), isWorking: true, isLiveWorking: true } : endedLiveCtx();
    const { activePane } = ctx;
    if (!activePane) return idleLiveCtx(!isBootingAgentWorker(ctx));
    if (ctx.supW?.ended) return endedLiveCtx();
    const st = resolveEffectiveWorkerStatus(ctx.supW, activePane);
    if (st === "gone" || st === "stopped" || st === "failed" || (!ctx.liveAgent && st === "shell")) return endedLiveCtx();
    const isRetrying = st === "retrying" || wdLastLive?.status === "retrying";
    const liveStreamWorking = !isRetrying && wdLastLive?.status === "working";
    const isWorking = !isRetrying && (st === "working" || st === "starting" || liveStreamWorking);
    const isWaiting = !isWorking && !isRetrying && (st === "waiting" || wdLastLive?.status === "waiting");
    const liveTail = isWorking && liveStreamWorking ? String(wdLastLive.tail || "") : "";
    return { isWorking, isLiveWorking: isWorking, isWaiting, isRetrying, isEnded: false, liveTail };
  }
  function paneThreadCwd(pane) {
    return pane?.cwd || (current && findWorkerForPane(current, pane)?.cwd) || "";
  }
  // The open pane's: its status as the hub lists it, merged with its live stream.
  function paneLiveCtx() {
    const curAgent = current ? find(current) : null;
    const curW = current ? findWorkerForPane(current, curAgent) : null;
    if (!curAgent || curW?.ended) return endedLiveCtx();
    const st = resolveEffectiveWorkerStatus(curW, curAgent);
    if (st === "gone" || st === "stopped" || st === "failed" || (!curAgent.is_agent && st === "shell")) return endedLiveCtx();
    const isRetrying = st === "retrying" || lastLive?.status === "retrying";
    const liveStreamWorking = !isRetrying && lastLive?.status === "working";
    const isWorking = !isRetrying && (st === "working" || st === "starting" || liveStreamWorking);
    const isWaiting = !isWorking && !isRetrying && lastLive?.status !== "blocked" && (st === "waiting" || lastLive?.status === "waiting");
    // Blocked on an approval card (live-only, not a transcript ask): the turn is not over.
    const isBlocked = !isWorking && !isRetrying && (st === "blocked" || lastLive?.status === "blocked");
    const liveTail = isWorking && liveStreamWorking ? String(lastLive.tail || "") : "";
    return { isWorking, isLiveWorking: isWorking, isWaiting, isBlocked, isRetrying, isFailed: st === "error", isEnded: false, liveTail, live: liveStreamWorking ? lastLive : null };
  }
  function tlTurnContentKey(turn) {
    if (!turn) return "";
    const u = turn.user?.msg;
    const uKey = u ? `u:${u.turn_id || ""}:${(u.text || "").length}:${String(u.text || "").slice(0, 64)}` : "";
    const raw = turn.rawItems || [];
    let rKey = "";
    for (let i = 0; i < raw.length; i++) {
      const m = raw[i]?.msg;
      if (!m) continue;
      rKey += `|${m.kind}:${m.turn_id || ""}:${m.step_id || ""}:${m.name || ""}:${(m.text || "").length}:${String(m.text || "").slice(0, 32)}:${(m.output || "").length}`;
    }
    return `${uKey}#${raw.length}#${tlHash32(rKey)}`;
  }
  function tlTurnDataSig(turn) {
    try {
      const base = turn.copyBase || 0;
      const segSig = (turn.segments || []).map((s) => `${s.kind}:${s.segKey || ""}:${s.status || ""}:${s.waiting ? "w" : ""}:${s.interrupted ? "i" : ""}:${s.steps ? s.steps.length : 1}`).join(",");
      const parts = [turn.id, turn.status, turn.isRetrying ? "r" : "", segSig, turn.user ? `${base + turn.user.index}:${turn.user.settled ? 1 : 0}:${turn.user.msg.text || ""}` : "",
        turn.asks.map((a) => (a.replied ? JSON.stringify(a.replied) : "") + (a.over ? "x" : "")).join()];
      for (const it of turn.rawItems) {
        const m = it.msg;
        parts.push(`${base + it.index}:${m.kind}:${m.phase || ""}:${m.status || ""}:${m.step_id || ""}:${m.name || ""}:${m.error ? 1 : 0}:${m.truncated ? 1 : 0}:${m.duration_ms || 0}:${(m.text || "").length}:${(m.input || "").length}:${(m.detail || "").length}:${(m.summary || "").length}:${(m.output || "").length}:${(m.diff || "").length}`);
      }
      return parts.join("|");
    } catch {
      return `${turn.id}:${turn.status}:${turn.rawItems.length}`;
    }
  }
  function tlInferCategory(name, isSubagent) {
    if (isSubagent) return "subagent";
    const low = String(name || "").trim().toLowerCase();
    if (!low) return "other";
    if (/(?:^|\.)(?:read|read_file|view_file|view_file_outline|view_code_item|cat|open_file|fs\.read)$/.test(low) || low === "read") return "read";
    if (/(?:^|\.)(?:grep|grep_search|glob|find_by_name|list_dir|search|ripgrep|workspace\.search|codebase_search)$/.test(low)) return "search";
    if (/(?:^|\.)(?:edit|edit_file|multi_replace_file_content|replace_file_content|write|write_file|write_to_file|apply_patch|notebookedit|fs\.patch|fs\.write)$/.test(low)) return "edit";
    if (/(?:^|\.)(?:bash|run_command|shell|local_shell_call|exec_command|command_status|send_command_input|terminal\.exec)$/.test(low) || low.includes("shell") || low.includes("exec") || low.includes("bash")) return "command";
    if (/(?:^|\.)(?:search_web|web_search|websearch|webfetch|web_fetch|read_url_content|fetch)$/.test(low) || low.includes("web")) return "web";
    if (SUBAGENT_TOOL_RE.test(low) || low === "swarm" || low === "send_message") return "subagent";
    return "other";
  }
  function tlVerbLabel(category, rawName) {
    if (category === "read") return tx("tl.verbRead", "读取");
    if (category === "search") return tx("tl.verbSearch", "搜索");
    if (category === "edit") return tx("tl.verbEdit", "修改");
    if (category === "command") return tx("tl.verbExec", "执行");
    if (category === "subagent") return tx("tl.verbSubagent", "子代理");
    if (category === "web") return tx("tl.verbWeb", "检索");
    return String(rawName || "").replace(/^mcp__ccd_(?:turn|session)__/, "") || tx("tl.verbTool", "调用"); // Calico's own tools, by their names
  }
  function tlFormatDurMs(ms) {
    const n = Number(ms);
    if (!Number.isFinite(n) || n < 50) return "";
    const sec = n / 1000;
    if (sec < 10) return sec.toFixed(1) + "s";
    const rounded = Math.round(sec);
    if (rounded < 60) return rounded + "s";
    const m = Math.floor(rounded / 60);
    const s = rounded % 60;
    return `${m}m ${s < 10 ? "0" : ""}${s}s`;
  }
  function tlFormatCompactDurMs(ms) { return tlFormatDurMs(ms); }
  function tlFormatRunningMs(ms) {
    const sec = Math.max(0.1, Number(ms) / 1000);
    if (sec < 60) return sec.toFixed(1) + "s";
    const m = Math.floor(sec / 60);
    const s = Math.floor(sec % 60);
    return `${m}m ${s < 10 ? "0" : ""}${s}s`;
  }
  function tlSummaryFromText(text) {
    const clean = String(text || "").replace(/\r\n/g, "\n").trim();
    if (!clean) return "";
    for (const raw of clean.split("\n")) {
      const l = raw.trim().replace(/^[#>*•\-]+\s*/, "").replace(/\*\*|__|`/g, "").replace(/\s+/g, " ").trim();
      if (!l) continue;
      return l.length > 72 ? l.slice(0, 71) + "…" : l;
    }
    return "";
  }
  function tlParseDiffStat(m, category) {
    if (m.diff_stat && (m.diff_stat.added > 0 || m.diff_stat.removed > 0)) {
      return { added: m.diff_stat.added | 0, removed: m.diff_stat.removed | 0 };
    }
    if (m.diff) {
      let added = 0, removed = 0;
      for (const line of String(m.diff).replace(/\r\n/g, "\n").split("\n")) {
        if (line.startsWith("+") && !line.startsWith("+++")) added++;
        else if (line.startsWith("-") && !line.startsWith("---")) removed++;
      }
      if (added || removed) return { added, removed };
    }
    if (category === "edit" && m.output) {
      const out = String(m.output).trim();
      const both = /^\+(\d+)\s+[−-](\d+)$/.exec(out);
      if (both) return { added: +both[1], removed: +both[2] };
      const addOnly = /^\+(\d+)$/.exec(out);
      if (addOnly) return { added: +addOnly[1], removed: 0 };
      const delOnly = /^[−-](\d+)$/.exec(out);
      if (delOnly) return { added: 0, removed: +delOnly[1] };
    }
    return null;
  }
  function tlParseUnifiedDiff(diffStr) {
    const lines = String(diffStr || "").replace(/\r\n/g, "\n").split("\n");
    const rows = [];
    let oldLn = 0, newLn = 0, hasHunk = false;
    for (const line of lines) {
      if (line.startsWith("--- ") || line.startsWith("+++ ")) continue;
      if (line.startsWith("@@")) {
        const m = /@@\s*-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s*@@/.exec(line);
        if (m) {
          oldLn = parseInt(m[1], 10) || 1;
          newLn = parseInt(m[2], 10) || 1;
          hasHunk = true;
        }
        rows.push({ t: "hunk", ln: "", code: line });
        continue;
      }
      if (line.startsWith("+")) {
        rows.push({ t: "add", ln: hasHunk ? String(newLn++) : "", code: line.slice(1) });
      } else if (line.startsWith("-")) {
        rows.push({ t: "del", ln: hasHunk ? String(oldLn++) : "", code: line.slice(1) });
      } else if (line.length > 0 || rows.length > 0) {
        const text = line.startsWith(" ") ? line.slice(1) : line;
        rows.push({ t: "ctx", ln: hasHunk ? String(newLn) : "", code: text });
        if (hasHunk) { oldLn++; newLn++; }
      }
    }
    while (rows.length && rows[rows.length - 1].t === "ctx" && !rows[rows.length - 1].code) rows.pop();
    return rows;
  }
  function tlRenderDiffHtml(diffStr) {
    const rows = tlParseUnifiedDiff(diffStr);
    return `<div class="diff-lines">${rows.map((r) => {
      const cls = r.t === "add" ? "is-add" : r.t === "del" ? "is-del" : r.t === "hunk" ? "is-hunk" : "";
      const sign = r.t === "add" ? "+" : r.t === "del" ? "-" : " ";
      return `<div class="diff-row ${cls}"><span class="diff-ln">${esc(r.ln)}</span><span class="diff-sign">${sign}</span><span class="diff-code">${esc(r.code)}</span></div>`;
    }).join("")}</div>`;
  }
  function tlRenderCotProse(text) {
    const clean = String(text || "").replace(/\r\n/g, "\n").trim();
    if (!clean) return "";
    const fmtInline = (para) => {
      const codeTokens = [];
      let s = esc(para).replace(/`([^`\n]+)`/g, (_, c) => {
        const idx = codeTokens.push(`<code>${c}</code>`) - 1;
        return `\u0000C${idx}\u0000`;
      });
      s = s.replace(/\*\*([^\s*](?:[^*\n]*?[^\s*])?)\*\*/g, "<strong>$1</strong>");
      return s.replace(/\u0000C(\d+)\u0000/g, (_, idx) => codeTokens[+idx] || "");
    };
    return clean.split(/\n{2,}/).filter((p) => p.trim()).map((p) => `<p class="cot-prose">${fmtInline(p.trim())}</p>`).join("");
  }
  function tlChevronSvg() {
    return `<svg class="tl-chev" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.75L10.25 8 6 12.25"/></svg>`;
  }
  function tlThoughtIconSvg() {
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M8 2.5L9.4 6.6 13.5 8 9.4 9.4 8 13.5 6.6 9.4 2.5 8 6.6 6.6Z"/></svg>`;
  }
  function tlDoneCheckSvg() {
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="5.5" opacity=".45"/><path d="M5.6 8.2l1.6 1.6 3.4-3.6"/></svg>`;
  }
  function tlCrossSvg() {
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="5.5" opacity=".45"/><path d="M6.1 6.1l3.8 3.8M9.9 6.1l-3.8 3.8"/></svg>`;
  }
  function tlRetryResumeIconSvg() {
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M12.6 8a4.6 4.6 0 1 1-1.35-3.25"/><path d="M11.6 2.7v2.4h-2.4"/></svg>`;
  }
  function tlInterruptIconSvg() {
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="5.5" stroke-dasharray="24 6" opacity=".58"/><path d="M8 5.2v3.3"/><circle cx="8" cy="10.8" r=".75" fill="currentColor" stroke="none"/></svg>`;
  }
  function tlShortenPath(raw, cwd, home) {
    const s = String(raw || "").trim();
    if (!s) return "";
    const norm = (p) => String(p || "").trim().replace(/\\/g, "/").replace(/\/+$/, "");
    const cwdN = norm(cwd);
    const homeN = norm(home);
    const prefixes = [];
    if (cwdN) {
      prefixes.push(cwdN + "/");
      if (homeN && cwdN.startsWith(homeN + "/")) {
        prefixes.push("~/" + cwdN.slice(homeN.length + 1) + "/");
      }
      if (cwdN.startsWith("~/") && homeN) {
        prefixes.push(homeN + "/" + cwdN.slice(2) + "/");
      }
    }
    let out = s;
    for (const pre of prefixes) {
      if (!pre || pre === "/") continue;
      if (out.startsWith(pre)) {
        out = out.slice(pre.length);
        break;
      }
      if (out.includes(pre)) {
        out = out.split(pre).join("");
        break;
      }
    }
    const trimAbs = (token) => {
      const m = token.match(/^((?:~\/|\/)[^:\s]+)(:\d+(?:-\d+)?(?::\d+)?)?$/);
      if (!m) return token;
      const parts = m[1].replace(/^~\//, "").split("/").filter(Boolean);
      if (parts.length <= 2) return token;
      return parts.slice(-2).join("/") + (m[2] || "");
    };
    if (/^(?:~\/|\/)[^\s]+$/.test(out)) {
      return trimAbs(out);
    }
    return out.replace(/(?:^|\s)((?:~\/|\/)[^\s"'`]+)/g, (full, p) => full.slice(0, full.length - p.length) + trimAbs(p));
  }
  function tlShortenCommand(raw, cwd, home) {
    let out = String(raw || "").replace(/\s+/g, " ").trim();
    if (!out) return "";
    const norm = (p) => String(p || "").trim().replace(/\\/g, "/").replace(/\/+$/, "");
    const cwdN = norm(cwd);
    const homeN = norm(home);
    const cwdVariants = [];
    const addVariant = (v) => {
      if (v && v !== "/" && !cwdVariants.includes(v)) cwdVariants.push(v);
    };
    if (cwdN) {
      addVariant(cwdN);
      const dataHomeM = cwdN.match(/^\/data\d+(\/home\/.+)$/);
      if (dataHomeM) addVariant(dataHomeM[1]);
      if (homeN && cwdN.startsWith(homeN + "/")) addVariant("~/" + cwdN.slice(homeN.length + 1));
      if (cwdN.startsWith("~/") && homeN) addVariant(homeN + "/" + cwdN.slice(2));
    }
    const escRe = (x) => x.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    for (const v of cwdVariants) {
      const reV = escRe(v);
      out = out.replace(new RegExp(`^cd\\s+["']?${reV}["']?\\s*(?:&&|;)\\s*`), "");
      out = out.replace(new RegExp(`\\bgit\\s+-C\\s+["']?${reV}["']?\\s+`), "git ");
      out = out.split(v + "/").join("");
    }
    if (homeN && homeN !== "/") {
      out = out.split(homeN + "/").join("~/");
      const dataHomeH = homeN.match(/^\/data\d+(\/home\/[^/]+)$/);
      if (dataHomeH) out = out.split(dataHomeH[1] + "/").join("~/");
    }
    out = out.replace(/(^|[\s"'=])(\/(?:Users|home|data\d+|var|opt|mnt|Volumes)\/[^\s"'`|;&]+)/g, (full, pre, p) => {
      const parts = p.split("/").filter(Boolean);
      if (parts.length <= 2) return full;
      return pre + parts.slice(-2).join("/");
    });
    return out.replace(/\s+/g, " ").trim();
  }
  function tlShortenFileLabel(raw) {
    const s = String(raw || "").trim();
    if (!s) return "";
    const m = s.match(/^([^\s:]+)(:\d+(?:-\d+)?(?::\d+)?)?(.*)$/);
    if (!m) return s;
    const pathPart = m[1].replace(/\\/g, "/").replace(/\/+$/, "");
    const parts = pathPart.split("/").filter(Boolean);
    if (!parts.length) return s;
    const base = parts[parts.length - 1];
    const generic = /^(?:index|main|mod|init|lib|types|utils|config|readme|skill|agents|claude|package|makefile)(?:\.[^.]+)?$/i.test(base);
    const shortName = generic && parts.length >= 2 ? parts.slice(-2).join("/") : base;
    return shortName + (m[2] || "") + (m[3] || "");
  }
  function tlIsPlanToolName(name) {
    const nm = String(name || "").trim().toLowerCase();
    return nm === "update_steps" || nm === "todowrite" || nm === "todo_write" || nm === "update_plan"
      || nm === "mcp__ccd_turn__update_plan"; // the Claude desktop app's plan
  }
  function tlActiveLiveHeadline(pick) {
    const compact = (str, max = 96) => {
      const c = String(str || "").replace(/\s+/g, " ").trim();
      return c.length > max ? c.slice(0, max - 1) + "…" : c;
    };
    if (pick.kind === "thought") {
      const sum = compact(pick.target || pick.whisper || "", 80);
      if (!sum) return null;
      return { verb: tx("tl.liveThought", "思考"), target: sum, fullTitle: pick.target || sum, mono: false };
    }
    if (pick.kind === "tool") {
      if (tlIsPlanToolName(pick.rawName)) {
        const sum = compact(pick.target || pick.cmd || "", 72);
        return sum ? { verb: tx("tl.livePlan", "更新计划"), target: sum, fullTitle: pick.fullTarget || sum, mono: false } : null;
      }
      if (pick.category === "command") {
        const cmd = compact(pick.target || pick.cmd || pick.whisper || "", 96);
        if (!cmd) return null;
        return { verb: tx("tl.liveRun", "运行"), target: cmd, fullTitle: pick.fullTarget || pick.cmd || cmd, mono: !pick.label };
      }
      if (pick.category === "read") {
        const lbl = compact(tlShortenFileLabel(pick.target || pick.cmd || ""), 72);
        if (!lbl) return null;
        return { verb: tx("tl.liveRead", "读取"), target: lbl, fullTitle: pick.fullTarget || pick.target || lbl, mono: true };
      }
      if (pick.category === "edit") {
        const lbl = compact(tlShortenFileLabel(pick.target || pick.cmd || ""), 72);
        if (!lbl) return null;
        return { verb: tx("tl.liveEdit", "修改"), target: lbl, fullTitle: pick.fullTarget || pick.target || lbl, mono: true };
      }
      if (pick.category === "search") {
        const q = compact(pick.target || pick.cmd || "", 72);
        if (!q) return null;
        return { verb: tx("tl.liveSearch", "搜索"), target: q, fullTitle: pick.fullTarget || pick.target || q, mono: true };
      }
      if (pick.category === "web") {
        const q = compact(pick.target || pick.cmd || "", 72);
        if (!q) return null;
        return { verb: tx("tl.liveWeb", "检索"), target: q, fullTitle: pick.fullTarget || pick.target || q, mono: false };
      }
      if (pick.category === "subagent") {
        const q = compact(pick.target || pick.cmd || "", 72);
        if (!q) return null;
        return { verb: tx("tl.liveSubagent", "协同"), target: q, fullTitle: pick.fullTarget || pick.target || q, mono: false };
      }
      const other = compact(pick.target || pick.cmd || pick.rawName || "", 72);
      if (other) {
        return { verb: pick.verb || tx("tl.liveTool", "调用"), target: other, fullTitle: pick.fullTarget || other, mono: true };
      }
    }
    return null;
  }
  function buildTlStep(rawItem, turn, stepIdx, isLastInTurn, liveCtx, renderOpts, segActive = turn.status === "active", segWaiting = false) {
    const m = rawItem.msg;
    const stepId = m.step_id || `${turn.id}:s${stepIdx}:${m.kind}:${tlHash32((m.name || "") + "|" + (m.input || m.text || "").slice(0, 64))}`;
    const isEnded = !!(liveCtx?.isEnded ?? renderOpts?.isEnded);
    // A step under way shows its own time, but in the turn the open pane is at: the run line has that turn's, and one clock is enough.
    const timed = (startedAt) => {
      if (!(startedAt > 0) || (renderOpts.runLine && turn.isLastTurn && liveTurnOpen(liveCtx) && !liveCtx.isWaiting)) return false;
      return (renderOpts.hasTimedRunningStep = true);
    };
    if (m.kind === "thought") {
      const interrupted = m.status === "interrupted";
      const running = !isEnded && !interrupted && m.status === "running" && segActive;
      const summary = String(m.summary || "").trim() || tlSummaryFromText(m.text);
      const prose = String(m.text || "").trim();
      const startedAt = Number(m.started_at) || 0;
      const durationMs = Number(m.duration_ms) || 0;
      if (running) renderOpts.hasRunningStep = true;
      return {
        id: stepId,
        turnId: turn.id,
        kind: "thought",
        running,
        timed: running && timed(startedAt),
        interrupted,
        error: false,
        badge: interrupted ? { tone: "neutral", text: tx("tl.badgeInterrupted", "已中断") } : null,
        verb: running && !summary ? tx("tl.thinking", "思考中…") : tx("tl.verbThought", "思考"),
        target: summary,
        prose,
        truncated: !!m.truncated,
        startedAt,
        durationMs,
        whisper: running && isLastInTurn ? String(liveCtx?.liveTail || "").replace(/\s*\n+\s*/g, " · ").trim() : "",
        hasDetail: !!prose,
      };
    }
    const v = normalizeToolView(m);
    // A message to a sub-agent its card lists (by id, or the name it was given): continuing it, opened from here;
    // how the message itself went (failed, cut short, still on its way) shows as any call's.
    const to = m.to && renderOpts?.subRows?.find((s) => s.id === m.to || s.name === m.to);
    const toName = to ? to.name || to.type || to.id : "";
    const category = m.category || tlInferCategory(v.name, v.isSubagent);
    const error = !!(v.error || m.status === "error");
    const interrupted = !error && (
      m.status === "interrupted" || m.status === "stopped" || m.status === "canceled" ||
      (isEnded && (m.status === "running" || (!v.output && !m.status && !m.diff)))
    );
    // A background sub-agent runs on past its turn: its call stays running till it finishes.
    const bgRunning = v.isSubagent && m.status === "running" && !isEnded && !error && !interrupted;
    const running = bgRunning || (!isEnded && !error && !interrupted && segActive && (m.status === "running" || (!segWaiting && !v.output && !m.status && !m.diff && isLastInTurn)));
    const startedAt = Number(m.started_at) || 0;
    const durationMs = Number(m.duration_ms) || 0;
    if (running) renderOpts.hasRunningStep = true;
    const diff = String(m.diff || "").trim();
    const diffStat = tlParseDiffStat(m, category);
    const verb = to ? tx("tl.verbContinue", "继续") : tlVerbLabel(category, v.name);
    const rawTarget = to ? toName : v.isSubagent
      ? [v.title, v.brief].filter(Boolean).join(" · ")
      : String(m.summary || v.summary || tlSummaryFromText(v.detail) || "").trim();
    const label = category === "command" ? String(m.label || "") : ""; // what the agent says the command does
    const target = label || ((category === "read" || category === "edit" || category === "search")
      ? tlShortenPath(rawTarget, renderOpts?.cwd, renderOpts?.home)
      : category === "command"
        ? tlShortenCommand(rawTarget, renderOpts?.cwd, renderOpts?.home)
        : rawTarget);
    let badge = null;
    if (error) {
      const isRace = /DATA RACE/i.test(v.output || "");
      badge = { tone: "err", text: isRace ? "DATA RACE" : tx("tl.badgeErr", "异常") };
    } else if (interrupted) {
      badge = { tone: "neutral", text: tx("tl.badgeInterrupted", "已中断") };
    } else if (!running && category === "command" && v.output && (/\bPASS\b|^ok\s+\S+/m.test(v.output) || /^ok\b/i.test(v.output.trim()))) {
      badge = { tone: "ok", text: tx("tl.badgePass", "通过") };
    } else if (v.isSubagent && v.typeTag) {
      badge = { tone: "neutral", text: v.typeTag };
    }
    const hasDetail = !!(diff || v.output || v.detail || label || (v.isSubagent && v.prompt));
    const whisper = running && segActive && isLastInTurn ? String(liveCtx?.liveTail || "").replace(/\s*\n+\s*/g, " · ").trim() : "";
    return {
      id: stepId,
      turnId: turn.id,
      kind: "tool",
      category,
      verb,
      target,
      label,
      fullTarget: rawTarget,
      rawName: v.name || m.name || "",
      cmd: v.isSubagent ? v.title : (v.summary || rawTarget),
      detail: v.detail,
      output: v.output,
      diff,
      diffStat,
      subagent: v.isSubagent ? v : null,
      badge,
      running,
      timed: running && timed(startedAt),
      interrupted,
      error,
      startedAt,
      durationMs,
      whisper,
      hasDetail,
      openSubId: to?.id || "",
    };
  }
  function tlStepIconSvg(step) {
    if (step.kind === "thought") return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M8 2.2L9.5 6.5 13.8 8 9.5 9.5 8 13.8 6.5 9.5 2.2 8 6.5 6.5z"/></svg>`;
    if (step.category === "read" || step.kind === "read-group") return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M4 2.5h5.5L12.5 5.5v8h-8.5z"/><path d="M9.5 2.5v3h3"/></svg>`;
    if (step.category === "search" || step.category === "web") return `<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="7" cy="7" r="4"/><path d="M10.2 10.2L13.5 13.5"/></svg>`;
    if (step.category === "edit") return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M11.2 2.8l2 2L6 12H4v-2z"/></svg>`;
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3 4.5l3.5 3.5L3 11.5M8 11.5h5"/></svg>`;
  }
  function tlPhasePhrase(latestStep) {
    if (!latestStep || latestStep.kind === "thought") return tx("tl.phaseThinking", "正在思考");
    if (latestStep.category === "read") return tx("tl.phaseRead", "正在查阅代码");
    if (latestStep.category === "search") return tx("tl.phaseSearch", "正在检索引用");
    if (latestStep.category === "edit") return tx("tl.phaseEdit", "正在修改文件");
    if (latestStep.category === "command") return tx("tl.phaseCommand", "正在运行校验");
    if (latestStep.category === "subagent") return tx("tl.phaseSubagent", "正在协同子任务");
    if (latestStep.category === "web") return tx("tl.phaseWeb", "正在查阅资料");
    return tx("tl.phaseWork", "正在推进");
  }
  // What a run of work did (the hub's workSummary's shape, chat_turns.go): a grouped read brings it,
  // a live chat reckons it from its steps here.
  function tlWorkOf(steps, interrupted = false) {
    const w = { items: steps.length, read: 0, search: 0, edit: 0, command: 0, web: 0, subagent: 0, other: 0, thoughts: 0, errors: 0, files: 0, added: 0, removed: 0, interrupted: !!interrupted };
    const files = new Set();
    for (const s of steps) {
      if (s.kind === "thought") w.thoughts++;
      else if (s.kind === "tool") {
        if (s.error) w.errors++;
        if (["read", "search", "edit", "command", "web", "subagent"].includes(s.category)) w[s.category]++;
        else if (s.category !== "plan") w.other++;
        const d = s.diffStat;
        if (d && (d.added > 0 || d.removed > 0)) {
          w.added += d.added || 0;
          w.removed += d.removed || 0;
          files.add(s.fullTarget || s.target || "");
        }
      }
    }
    w.files = files.size;
    return w;
  }
  // What it read, searched, ran and changed; of a run of nothing but thought, that.
  function tlWorkCountsText(w) {
    const n = (key, one, many, v) => (v === 1 ? tx(key + "One", one) : tx(key, many, { n: v }));
    const parts = [];
    if (w.read) parts.push(n("tl.countRead", "读 1 个文件", "读 {n} 个文件", w.read));
    if (w.search) parts.push(n("tl.countSearch", "搜索 1 次", "搜索 {n} 次", w.search));
    if (w.web) parts.push(n("tl.countWeb", "查阅 1 次网页", "查阅 {n} 次网页", w.web));
    if (w.command) parts.push(n("tl.countCmd", "运行 1 条命令", "运行 {n} 条命令", w.command));
    if (w.files) parts.push(n("tl.countFiles", "改 1 个文件", "改 {n} 个文件", w.files));
    else if (w.edit) parts.push(n("tl.countEdit", "改 1 处", "改 {n} 处", w.edit));
    if (w.subagent) parts.push(n("tl.countSubagent", "1 个子任务", "{n} 个子任务", w.subagent));
    if (!parts.length && w.other) parts.push(n("tl.countTool", "调用 1 次工具", "调用 {n} 次工具", w.other));
    if (!parts.length && w.items === w.thoughts) parts.push(tx("tl.countThoughtFallback", "分析上下文"));
    return parts.join(curLang() === "en" ? ", " : "、");
  }
  function tlWorkLoadingHtml() {
    return `<div class="tl-step is-static is-loading"><div class="tl-step-row"><span class="tl-node" aria-hidden="true"></span>`
      + `<div class="tl-main"><div class="tl-line"><span class="tl-verb">${esc(tx("tl.loadingSteps", "正在读取步骤…"))}</span></div></div></div></div>`;
  }
  // A finished run's folded line: what it did.
  function tlWorkLabel(w) {
    const steps = w.items - w.thoughts, parts = [];
    const counts = tlWorkCountsText(w);
    if (counts) parts.push(counts);
    if (w.interrupted) parts.push(tx("tl.doneInterrupted", "已中断"));
    if (!parts.length) parts.push(steps === 1 ? tx("tl.doneStepOne", "执行 1 步") : tx("tl.doneStepsOnly", "执行 {n} 步", { n: steps }));
    return parts.join(" · ");
  }
  function tlGroupConsecutiveSteps(steps) {
    const out = [];
    let buf = [];
    const shortTarget = (s) => {
      const raw = String(s.target || s.cmd || "").trim();
      if (!raw) return s.rawName || "";
      const tok = raw.split(/\s+/)[0];
      const seg = tok.split("/").pop();
      return seg || raw.slice(0, 28);
    };
    const flush = () => {
      if (buf.length >= 2) {
        const rCount = buf.filter((x) => x.category === "read").length;
        const sCount = buf.filter((x) => x.category === "search").length;
        const verb = rCount && sCount
          ? tx("tl.readGroupBoth", "查阅 {r} 个文件并检索 {s} 次", { r: rCount, s: sCount })
          : rCount
            ? tx("tl.readGroupReads", "查阅了 {n} 个文件", { n: rCount })
            : tx("tl.readGroupSearches", "执行了 {n} 次检索", { n: sCount });
        const sep = curLang() === "en" ? ", " : "、";
        const names = buf.slice(0, 2).map(shortTarget).filter(Boolean);
        const target = names.join(sep) + (buf.length > 2 ? tx("tl.readGroupEtc", " 等") : "");
        const durMs = buf.reduce((acc, x) => acc + (x.durationMs > 0 ? x.durationMs : 0), 0);
        out.push({
          id: `grp:${buf[0].id}:${buf.length}`,
          turnId: buf[0].turnId,
          kind: "read-group",
          verb,
          target,
          items: buf.slice(),
          durationMs: durMs,
          hasDetail: true,
        });
      } else if (buf.length === 1) {
        out.push(buf[0]);
      }
      buf = [];
    };
    for (const s of steps) {
      if (s.kind === "tool" && !s.running && !s.error && !s.interrupted && (s.category === "read" || s.category === "search")) {
        buf.push(s);
      } else {
        flush();
        out.push(s);
      }
    }
    flush();
    return out;
  }
  // icon: the step stands for its whole run, and looks like a run's folded row with this one.
  function renderTlStep(step, tlState, icon = "") {
    if (step.kind === "read-group") {
      const isOpen = tlState.openGroupIds?.has?.(step.id);
      const durStr = step.durationMs > 0 ? tlFormatDurMs(step.durationMs) : "";
      const rowsHtml = step.items.map((it) => {
        const itDur = it.durationMs > 0 ? tlFormatDurMs(it.durationMs) : "";
        return `<div class="read-group-item"><span class="read-group-path">${esc(it.verb)} ${esc(it.target || it.cmd || "")}</span>${itDur ? `<span class="read-group-meta">${esc(itDur)}</span>` : ""}</div>`;
      }).join("");
      return `<div class="tl-step is-read-group${isOpen ? " is-group-open" : ""}" data-group-id="${esc(step.id)}">`
        + `<button type="button" class="tl-group-btn" data-toggle-read-group="${esc(step.id)}" aria-expanded="${isOpen ? "true" : "false"}">`
        + `<span class="tl-node" aria-hidden="true"><span class="tl-dot"></span></span>`
        + `<span class="tl-main"><span class="tl-line"><span class="tl-verb">${esc(step.verb)}</span>${step.target ? `<span class="tl-target">${esc(step.target)}</span>` : ""}${durStr ? `<span class="tl-dur">${esc(durStr)}</span>` : ""}${tlChevronSvg()}</span></span>`
        + `</button>`
        + `<div class="tl-det-shell"><div class="tl-det-clip"><div class="tl-detail"><div class="read-group-list">${rowsHtml}</div></div></div></div>`
        + `</div>`;
    }
    const isThought = step.kind === "thought";
    const isRunning = !!step.running;
    const kindCls = isThought ? " is-thought" : " is-tool";
    const runCls = isRunning ? " is-running" : "";
    const errCls = step.error ? " is-error" : "";

    let nodeHtml = `<span class="tl-dot"></span>`;
    if (isRunning) {
      nodeHtml = `<span class="tl-node-live"><span class="tl-node-core"></span></span>`;
    } else if (isThought) {
      nodeHtml = `<span class="tl-thought-ico">${tlThoughtIconSvg()}</span>`;
    } else if (icon && !step.error) {
      nodeHtml = `<span class="tl-cap-ico">${icon}</span>`;
    }

    const targetCls = isThought || step.label || step.category === "subagent" || step.openSubId ? "tl-target" : "tl-target is-mono"; // words or a sub-agent's name, no code
    let badgeHtml = "";
    if (step.diffStat) {
      const parts = [];
      if (step.diffStat.added > 0) parts.push(`<span class="diff-add">+${step.diffStat.added}</span>`);
      if (step.diffStat.removed > 0) parts.push(`<span class="diff-del">-${step.diffStat.removed}</span>`);
      if (parts.length) badgeHtml = `<span class="tl-badge is-diff">${parts.join("")}</span>`;
    } else if (step.badge) {
      const toneCls = step.badge.tone === "ok" ? " is-ok" : step.badge.tone === "err" ? " is-err" : "";
      badgeHtml = `<span class="tl-badge${toneCls}">${esc(step.badge.text)}</span>`;
    }

    let durHtml = "";
    if (step.timed) {
      const elapsed = Math.max(100, Date.now() - step.startedAt);
      durHtml = `<span class="tl-dur" data-dur-for="${esc(step.id)}" data-started-at="${step.startedAt}">${esc(tlFormatRunningMs(elapsed))}</span>`;
    } else if (step.durationMs > 0) {
      const formattedDur = tlFormatDurMs(step.durationMs);
      if (formattedDur) durHtml = `<span class="tl-dur">${esc(formattedDur)}</span>`;
    }

    const whisperHtml = isRunning
      ? `<div class="tl-whisper${isThought ? "" : " is-mono"}"${step.whisper ? "" : " hidden"}>${esc(step.whisper)}</div>`
      : "";

    if (!step.hasDetail) {
      return `<div class="tl-step is-static${kindCls}${runCls}${errCls}${step.openSubId ? " is-open-sub" : ""}" data-step-id="${esc(step.id)}"${step.openSubId ? ` data-open-sub-id="${esc(step.openSubId)}" role="button" tabindex="0"` : ""}>`
        + `<div class="tl-step-row">`
        + `<span class="tl-node" aria-hidden="true">${nodeHtml}</span>`
        + `<div class="tl-main"><div class="tl-line">`
        + `<span class="tl-verb">${esc(step.verb)}</span>`
        + (step.target ? `<span class="${targetCls}"${step.fullTarget && step.fullTarget !== step.target ? ` title="${esc(step.fullTarget)}"` : ""}>${esc(step.target)}</span>` : "")
        + badgeHtml + durHtml
        + `</div>${whisperHtml}</div>`
        + `</div></div>`;
    }

    const isOpen = tlState.openStepIds.has(step.id);
    let detailHtml = "";
    if (isThought) {
      const truncHtml = step.truncated
        ? `<div class="cot-trunc">${esc(tx("tl.cotTruncated", "思考过程较长，此处已截断展示"))}</div>`
        : "";
      detailHtml = `<div class="tl-detail"><div class="cot-box">${tlRenderCotProse(step.prose)}${truncHtml}</div></div>`;
    } else {
      const copyPayload = step.diff || step.output || step.detail || step.subagent?.prompt || step.cmd || "";
      if (copyPayload) tlState.copyPayloads.set(step.id, copyPayload);
      let bodyHtml = "";
      if (step.diff) {
        bodyHtml = tlRenderDiffHtml(step.diff);
      } else if (step.subagent) {
        const sub = step.subagent;
        bodyHtml = (sub.prompt ? `<div class="tool-panel-sec"><div class="tool-panel-sec-h"><span>${esc(tx("detail.toolPrompt", "任务指令"))}</span></div><pre class="tl-pre is-prose">${esc(sub.prompt)}</pre></div>` : "")
          + (sub.output ? `<div class="tool-panel-sec"><div class="tool-panel-sec-h"><span>${esc(tx("detail.toolResult", "返回结果"))}</span>${sub.subId ? `<span>${esc(sub.subId.slice(0, 8))}</span>` : ""}</div><pre class="tl-pre is-wrap">${esc(sub.output)}</pre></div>` : "");
      } else if (step.detail || step.label) {
        bodyHtml = `<div class="tool-panel-sec"><div class="tool-panel-sec-h"><span>${esc(step.label ? tx("detail.toolCmd", "命令") : tx("detail.toolArgs", "参数"))}</span></div><pre class="tl-pre is-wrap">${esc(step.detail || step.cmd)}</pre></div>`
          + (step.output ? `<div class="tool-panel-sec"><div class="tool-panel-sec-h"><span>${esc(tx("detail.toolOutput", "输出"))}</span></div><pre class="tl-pre is-wrap">${esc(step.output)}</pre></div>` : "");
      } else if (step.output) {
        bodyHtml = `<pre class="tl-pre is-wrap">${esc(step.output)}</pre>`;
      }
      const headCmd = step.label || step.cmd || step.target || step.rawName;
      detailHtml = `<div class="tl-detail"><div class="tool-panel${step.error ? " is-err" : ""}">`
        + `<div class="tool-panel-head">`
        + `<span class="tool-panel-cmd" title="${esc(headCmd)}">${esc(headCmd)}</span>`
        + `<span class="tool-panel-meta">`
        + (step.rawName ? `<span>${esc(step.rawName)}</span>` : "")
        + (step.subagent ? `<button type="button" class="copy-mini tl-open-sub" data-open-sub="${esc(step.id)}">${esc(tx("tl.openSub", "查看过程"))}</button>` : "")
        + (step.openSubId ? `<button type="button" class="copy-mini tl-open-sub" data-open-sub-id="${esc(step.openSubId)}">${esc(tx("tl.openSub", "查看过程"))}</button>` : "")
        + (copyPayload ? `<button type="button" class="copy-mini" data-copy-step="${esc(step.id)}">${esc(tx("common.copy", "复制"))}</button>` : "")
        + `</span></div>${bodyHtml}</div></div>`;
    }

    return `<div class="tl-step${kindCls}${runCls}${errCls}" data-step-id="${esc(step.id)}">`
      + `<details class="tl-step-det${isOpen ? " is-restored-open" : ""}" data-det-step="${esc(step.id)}" data-step-turn="${esc(step.turnId)}"${isOpen ? " open" : ""}>`
      + `<summary class="tl-step-sum">`
      + `<span class="tl-node" aria-hidden="true">${nodeHtml}</span>`
      + `<div class="tl-main"><div class="tl-line">`
      + `<span class="tl-verb">${esc(step.verb)}</span>`
      + (step.target ? `<span class="${targetCls}"${step.fullTarget && step.fullTarget !== step.target ? ` title="${esc(step.fullTarget)}"` : ""}>${esc(step.target)}</span>` : "")
      + badgeHtml + durHtml + tlChevronSvg()
      + `</div>${whisperHtml}</div>`
      + `</summary><div class="tl-det-shell"><div class="tl-det-clip">${detailHtml}</div></div></details></div>`;
  }
  // work: what the run did, the hub's on a grouped read; lazy: a collapsed run, its steps not read yet ({block, from,
  // to}, read when it opens: loadWorkSteps); pick: as I left it by hand (tlRowPick). A live run of no steps: the agent
  // thinks, and its thoughts are not shown.
  function renderTurnTimelineSegment(turn, steps, segKey, tlState, foldEnabled, segStatus = turn.status, anchorKey = "", segWaiting = false, segInterrupted = false, work = null, lazy = null, pick = undefined, renderOpts = null) {
    if (!steps.length && !lazy && segStatus === "done") return "";
    const anchorAttr = anchorKey ? ` data-anchor-key="${esc(anchorKey)}"` : "";
    if (segStatus === "done" && steps.length === 1) { // a run of one step is that step
      tlState.lazyTurns.delete(segKey);
      tlState.prevStepCounts?.delete?.(segKey);
      const cutShort = segInterrupted || steps[0].interrupted;
      return `<div class="tl-capsule is-done is-solo${cutShort ? " is-interrupted" : ""} is-expanded" data-capsule="${esc(segKey)}" data-seg-key="cap:${esc(segKey)}"${anchorAttr}>${renderTlStep(steps[0], tlState, cutShort ? tlInterruptIconSvg() : tlDoneCheckSvg())}</div>`;
    }
    const w = work || tlWorkOf(steps, segInterrupted);
    const errCount = w.errors || 0;
    const sumDurMs = steps.reduce((acc, s) => acc + (s.durationMs > 0 ? s.durationMs : 0), 0);
    const countsText = tlWorkCountsText(w);
    const warnHtml = errCount
      ? `<span class="tl-done-warn">· ${esc(errCount === 1 ? tx("tl.errOne", "1 处异常") : tx("tl.errCount", "{n} 处异常", { n: errCount }))}</span>`
      : "";

    if (segStatus === "done") {
      const isInterrupted = !!(segInterrupted || w.interrupted);
      const hasAnyProse = (turn.segments || []).some((s) => s.kind === "interim" || s.kind === "reply");
      const isOpen = pick ?? (!foldEnabled || (!isInterrupted && turn.status === "done" && !hasAnyProse && turn.asks.length === 0 && !turn.wrap && turn.isLastTurn));

      const summaryText = tlWorkLabel(isInterrupted ? { ...w, interrupted: true } : w);
      const diffHtml = (w.added || w.removed)
        ? `<span class="diff-stat tl-cap-diff">${w.added ? `<span class="diff-add">+${w.added}</span>` : ""}${w.removed ? `<span class="diff-del">−${w.removed}</span>` : ""}</span>`
        : "";
      const capTitle = summaryText + (diffHtml ? ` +${w.added} −${w.removed}` : "");

      let railInnerHtml = "";
      let lazyAttr = "";
      if (lazy && !steps.length) {
        lazyAttr = ` data-lazy-work="${esc(lazy.block)}" data-work-from="${esc(lazy.from)}" data-work-to="${esc(lazy.to)}"`;
        if (isOpen) railInnerHtml = tlWorkLoadingHtml();
      } else if (isOpen) {
        tlState.lazyTurns.delete(segKey);
        const grouped = tlGroupConsecutiveSteps(steps);
        railInnerHtml = grouped.map((s) => renderTlStep(s, tlState)).join("");
      } else {
        tlState.lazyTurns.set(segKey, steps);
        lazyAttr = ` data-lazy-turn="${esc(segKey)}"`;
      }
      tlState.prevStepCounts?.delete?.(segKey);

      const capIconHtml = isInterrupted ? tlInterruptIconSvg() : tlDoneCheckSvg();
      return `<div class="tl-capsule is-done${isInterrupted ? " is-interrupted" : ""}${isOpen ? " is-expanded" : ""}" data-capsule="${esc(segKey)}" data-seg-key="cap:${esc(segKey)}"${anchorAttr}>`
        + `<button type="button" class="tl-cap-head" data-toggle-capsule="${esc(segKey)}" aria-expanded="${isOpen ? "true" : "false"}" title="${esc(capTitle)}">`
        + `<span class="tl-cap-ico" aria-hidden="true">${capIconHtml}</span>`
        + `<span class="tl-cap-main"><span class="tl-cap-summary" title="${esc(capTitle)}">${esc(summaryText)}</span>${diffHtml}${warnHtml}</span>`
        + `<span class="tl-cap-right">${tlChevronSvg()}</span>`
        + `</button>`
        + `<div class="tl-ticker-shell" aria-hidden="true"><div class="tl-ticker-clip"><div class="tl-ticker-viewport"></div></div></div>`
        + `<div class="tl-rail-shell"${isOpen ? "" : " inert"}><div class="tl-rail-clip"><div class="tl-rail-inner tl-rail"${lazyAttr}>${railInnerHtml}</div></div></div>`
        + `</div>`;
    }

    const isExpanded = pick ?? (segWaiting || !foldEnabled);
    // The headline and its timer are of the step running now, a plan update only when nothing else is; none, the agent
    // thinks. In the open pane the run line says when it does, and has the time.
    const running = steps.filter((s) => s.running);
    const liveStep = running.findLast((s) => !tlIsPlanToolName(s.rawName)) || running.at(-1);
    const liveHead = liveStep ? tlActiveLiveHeadline(liveStep) : null;
    const phasePhrase = liveHead
      ? liveHead.verb
      : segWaiting ? tx("tl.phaseWaiting", "等待后台任务")
      : renderOpts?.runLine && !liveStep ? tx("tl.phaseWork", "正在推进") : tlPhasePhrase(liveStep);
    let liveSummaryHtml = "";
    if (liveHead) {
      liveSummaryHtml = `<span class="tl-cap-summary is-live-target${liveHead.mono ? " is-mono" : ""}"${liveHead.fullTitle ? ` title="${esc(liveHead.fullTitle)}"` : ""}>${esc(liveHead.target)}</span>`;
    } else if (countsText && steps.length) {
      liveSummaryHtml = `<span class="tl-cap-summary">· ${esc(countsText)}</span>`;
    }
    const prevCount = tlState.prevStepCounts?.get?.(segKey) || 0;
    const enteringNew = prevCount > 0 && steps.length > prevCount;
    tlState.prevStepCounts?.set?.(segKey, steps.length);

    // Thinking counts from my message; woken again after its reply, from the run's first step.
    const untimed = liveStep ? !liveStep.timed : segWaiting || renderOpts?.runLine;
    const startedAt = untimed ? 0 : liveStep ? liveStep.startedAt
      : (!turn.replies.length && Number(turn.user?.msg.started_at)) || steps.reduce((t, s) => (s.startedAt > 0 && !(t && t < s.startedAt) ? s.startedAt : t), 0);
    let durHtml = "";
    if (startedAt > 0) {
      const elapsed = Math.max(100, Date.now() - startedAt);
      durHtml = `<span class="tl-cap-dur" data-dur-for="${esc(segKey)}" data-started-at="${startedAt}">${esc(tlFormatRunningMs(elapsed))}</span>`;
      if (renderOpts) renderOpts.hasTimedRunningStep = true;
    } else if (sumDurMs > 0 && !liveStep && !untimed) {
      const ds = tlFormatDurMs(sumDurMs);
      if (ds) durHtml = `<span class="tl-cap-dur">${esc(ds)}</span>`;
    }

    // Build readable micro-viewport rows: guarantee every row has a verb or summary
    // (fallback to whisper/cmd/detail/rawName) and skip empty rows so bare icon rows never render.
    const tickerCandidates = [];
    for (const s of steps) {
      const tkVerb = String(s.verb || "").trim();
      let tkTarget = String(
        s.target || s.whisper || s.cmd || (s.text ? tlSummaryFromText(s.text) : "") || (s.detail ? tlSummaryFromText(s.detail) : "") || ""
      ).trim();
      if (!tkTarget && s.rawName && s.rawName !== tkVerb) {
        tkTarget = String(s.rawName).trim();
      }
      if (!tkVerb && !tkTarget) continue;
      tickerCandidates.push({ s, tkVerb, tkTarget });
    }
    const recent3 = tickerCandidates.slice(-3);
    const tickerRows = recent3.map(({ s, tkVerb, tkTarget }, idx) => {
      const age = recent3.length - 1 - idx;
      const enterCls = enteringNew && age === 0 ? " is-entering" : "";
      const monoCls = s.kind === "thought" || s.label ? "" : " is-mono";
      return `<div class="tl-ticker-row age-${age}${enterCls}" data-step-id="${esc(s.id)}">`
        + `<span class="tk-ico" aria-hidden="true">${tlStepIconSvg(s)}</span>`
        + (tkVerb ? `<span class="tk-verb">${esc(tkVerb)}</span>` : "")
        + (tkTarget ? `<span class="tk-target${monoCls}">${esc(tkTarget)}</span>` : "")
        + `</div>`;
    }).join("");

    const grouped = tlGroupConsecutiveSteps(steps);
    const railInnerHtml = grouped.map((s) => renderTlStep(s, tlState)).join("");

    const headTitle = liveHead?.fullTitle || liveHead?.target || (countsText && steps.length ? `${phasePhrase} · ${countsText}` : phasePhrase);
    return `<div class="tl-capsule is-live${segWaiting ? " is-waiting" : ""}${isExpanded ? " is-expanded" : ""}" data-capsule="${esc(segKey)}" data-seg-key="cap:${esc(segKey)}"${anchorAttr}>`
      + `<button type="button" class="tl-cap-head" data-toggle-capsule="${esc(segKey)}" aria-expanded="${isExpanded ? "true" : "false"}"${headTitle ? ` title="${esc(headTitle)}"` : ""}>`
      + `<span class="tl-cap-ico" aria-hidden="true"><span class="tl-spin"></span></span>`
      + `<span class="tl-cap-main"><span class="shimmer-phrase">${esc(phasePhrase)}</span>${liveSummaryHtml}${warnHtml}</span>`
      + `<span class="tl-cap-right">${durHtml}${tlChevronSvg()}</span>`
      + `</button>`
      + `<div class="tl-ticker-shell"><div class="tl-ticker-clip"><div class="tl-ticker-viewport" data-toggle-capsule="${esc(segKey)}" title="${esc(tx("tl.expandRailTitle", "点击展开完整执行轨"))}">${tickerRows}</div></div></div>`
      + `<div class="tl-rail-shell"${isExpanded ? "" : " inert"}><div class="tl-rail-clip"><div class="tl-rail-inner tl-rail">${railInnerHtml}</div></div></div>`
      + `</div>`;
  }
  // Codex asked it and went on without the answer.
  function isAsyncAsk(m) {
    return m.name === "request_user_input_async" || m.name === "message_user:request_user_input_async";
  }
  // item: the ask as its turn has it, with what later messages of mine made of it: the answers they brought (settleAsks),
  // or its end without one (endAsks).
  function renderTurnAsk(m, msgs, idx, el, liveCtx, item = null) {
    const qa = (m.qa || []).map((q, i) => ({ asked: q.question, answer: q.answer || item?.replied?.[i] })).filter((q) => q.asked);
    const given = qa.filter((q) => q.answer).length;
    const ended = m.status === "interrupted" ? tx("ask.stopped", "未回答，已中止") : item?.over ? tx("ask.replaced", "未回答，已被新消息取代") : "";
    if (given || (ended && qa.length && !m.output)) {
      return `<div class="ask-card is-${given ? "answered" : "over"}"><div class="ask-done">${given ? tlDoneCheckSvg() : tlCrossSvg()}`
        + `<span>${esc(given ? askAnsweredText(given, qa.length) : ended)}</span></div>`
        + qa.map((q) => `<div class="ask-qa"><div class="asked">${esc(q.asked)}</div>`
          + (given ? `<div class="said${q.answer ? "" : " none"}">${esc(q.answer || tx("ask.unanswered", "未回答"))}</div>` : "") + `</div>`).join("") + `</div>`;
    }
    const after = msgs.slice(idx + 1), next = after.findIndex((x) => x?.kind === "user"), later = next >= 0;
    const box = m.name === "wrap_up", aside = !box && isAsyncAsk(m);
    const isAskOpen = box ? !later : !m.output && !(aside && !m.qa && later); // with its questions told, item tells its end
    // History, an ended run or a read-only preview shows its options; only a live one answers them.
    const live = box && isAskOpen && !liveCtx?.isEnded;
    // The box's buttons, the agent's own pick first: a reply sends its label; an app action opens Calico's own dialog or
    // page (onWrapAct), so only a live pane's chat has one.
    const btns = box && m.actions ? m.actions : (m.options || []).map((label) => ({ label }));
    const opts = btns.map((a, i) => {
      const cls = `btn small${i ? "" : " primary"}`;
      if (a.action) {
        const label = { __proto__: null, archive: tx("wrap.archive", "关闭并归档会话"), new_session: tx("wrap.newSession", "新建会话"), commit: tx("wrap.commit", "提交改动") }[a.action];
        if (label && live && el.id === "thread") return `<button type="button" class="${cls}" data-act="wrap-app" data-app="${esc(a.action)}">${esc(label)}</button>`;
        // A commit that can't be asked for here, and what only the Claude app can do, are said and no more.
        return a.action === "archive" || a.action === "new_session" ? "" : `<span class="opt">${esc(label || a.label || a.action.replace(/_/g, " "))}</span>`;
      }
      return live ? `<button type="button" class="${cls}" data-act="ask-reply" data-text="${esc(a.label)}"${!i && el.id === "thread" ? ` data-key="${wrapKeyHint()}" aria-keyshortcuts="Meta+Enter Control+Enter"` : ""}>${esc(a.label)}</button>` : `<span class="opt">${esc(a.label)}</span>`;
    }).join("");
    const recap = m.input ? `<div class="recap">${esc(m.input)}</div>` : "";
    // The closing message may end on the box's question already: it is not asked twice.
    const end = box && recap && String((later ? after.slice(0, next) : after).findLast((x) => x?.kind === "assistant" && x.text)?.text || "").replaceAll("**", "").trimEnd();
    const asked = !!end && end.endsWith(m.text) && /(^|[\s。！？.!?])$/.test(end.slice(0, -m.text.length));
    // Answered, the box is its question in one line; opened, what it said and offered.
    if (box && later) {
      if (asked) return "";
      return `<details class="wrap-done"><summary>${esc(m.text)}<svg viewBox="0 0 16 16" aria-hidden="true"><path d="m6 3 5 5-5 5"/></svg></summary>`
        + recap + (opts ? `<div class="opts">${opts}</div>` : "") + `</details>`;
    }
    const q = asked ? "" : `<div class="q">${box ? "" : `<span class="dot ${isAskOpen ? "blocked" : "unknown"}"></span>`}${esc(m.text)}</div>`;
    // The box is its recap, its question and its buttons, the close button beside its first line. One the work waits on
    // (blocked) has none; that is told to a screen reader here, and in the sidebar.
    const said = live && !m.blocked
      ? `<div class="wrap-top">${recap || q}<button type="button" class="wrap-close" data-act="wrap-close" title="${esc(tx("wrap.close", "关闭"))}" aria-label="${esc(tx("wrap.close", "关闭"))}">×</button></div>${recap && q}`
      : recap + q;
    // An outside session whose actions say reveal (the Claude desktop app's) answers in that app.
    const reveal = el.id === "x-thread" && !!actsOf(shownExt()).reveal;
    return `<div class="ask-card ${isAskOpen ? "open" : ""}"${aside ? " data-aside" : ""}${box ? ` data-next="${m.blocked ? "blocked" : "suggest"}"` : ""}${live && (m.blocked || asked) ? ` role="group" aria-label="${esc(m.blocked ? tx("wrap.blocked", "等你回答后才能继续") : m.text)}"` : ""}>`
      + said
      + (opts ? `<div class="opts">${opts}</div>` : "")
      + (m.output ? `<div class="answer">${esc(m.output)}</div>`
        : isAskOpen && !box ? (reveal
          ? `<div class="where"><button type="button" class="btn small" data-act="ask-reveal">${esc(tx("ext.answerInClaude", "去 Claude 桌面版回答"))}</button><span>${esc(tx("ext.onlyDesktopDialog", "这个对话框只能在电脑上答"))}</span></div>`
          : (el.id === "thread" || el.id === "wd-thread") ? "" : `<div class="where">${esc(tx("ext.answerOnComputer", "在电脑上的会话里回答"))}</div>`) : "")
        + `</div>`;
  }
  function askAnsweredText(given, total) {
    return total === 1 ? tx("ask.answered", "已回答") : tx("ask.answeredN", "已回答 {n} 个问题", { n: given < total ? `${given}/${total}` : total });
  }
  // Pane chat (#thread) time + copy bar, a sibling right after its message so streaming
  // patches never touch it. The button holds the message number. The click reads the
  // text from el._copyMsgs (the msgs drawThread last saw).
  // canFork (a personal Codex / Claude Code session this Hub started): a fork button after the
  // copy one, read the same way (forkPaneMsg).
  function threadMsgActsHtml(segKey, m, idx, mine, canCopy, canFork = false, splitActs = false) {
    const at = toValidTs(m.started_at);
    const copy = canCopy ? copyActBtnHtml(`data-copy-msg="${mine ? "u" : "a"}:${idx}"`) : "";
    const forkLabel = esc(mine ? tx("fork.beforeHere", "从这条消息前分叉，并把它放进新会话的草稿") : tx("fork.here", "从这里分叉"));
    const fork = canFork
      ? `<button type="button" class="fork-btn" data-fork-msg="${mine ? "u" : "a"}:${idx}" title="${forkLabel}" aria-label="${forkLabel}"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="5" r="2"/><path d="M6 7v10M18 7v2a4 4 0 0 1-4 4h-4a4 4 0 0 0-4 4"/></svg></button>`
      : "";
    const across = canCopy && splitActs ? `<button type="button" class="fork-btn split-quote" data-split-quote="${mine ? "u" : "a"}:${idx}" title="${esc(tx("split.quote", "引用到另一栏"))}" aria-label="${esc(tx("split.quote", "引用到另一栏"))}"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 5h9M4 10h6M4 15h5M12 15h9m-4-4 4 4-4 4"/></svg></button>` : "";
    const toMain = SIDE_PAGE && !mine && canCopy
      ? `<button type="button" class="fork-btn" data-to-main="${idx}" title="${esc(tx("sidechat.toMain", "放进主会话的输入框"))}" aria-label="${esc(tx("sidechat.toMain", "放进主会话的输入框"))}"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 5v14M15 12H4M8.5 7.5L4 12l4.5 4.5"/></svg></button>`
      : "";
    if (!at && !copy && !fork) return "";
    const time = actTimeHtml(at, at ? fullTime(at) : "");
    return `<div class="msg-acts${mine ? " is-mine" : ""}" data-seg-key="acts:${esc(segKey)}">${mine ? time + copy + across + fork : copy + across + toMain + fork + time}</div>`;
  }
  function renderTurnBlock(turn, msgs, el, renderOpts) {
    const { fullTask, basePath, tlState, foldEnabled, liveCtx, cards } = renderOpts;
    const partsHtml = [];
    const seenAnchors = new Map(), chat = isChatPage(el);
    // A log line survives a growing reply, a folded repeat, and a different
    // page boundary. Several items on one line are always paged together.
    const allocAnchorKey = (prefix, seed, line) => {
      const base = chat && line ? `${prefix}:@${line}` : `${prefix}:${tlHash32(seed)}`;
      const cnt = seenAnchors.get(base) || 0;
      seenAnchors.set(base, cnt + 1);
      return cnt === 0 ? base : `${base}-${cnt}`;
    };

    if (turn.user) {
      const m = turn.user.msg;
      // Answers whose questions show answered on their cards: not asked again here.
      const n = turn.user.settled ? m.replies.length : 0;
      const parts = parseUserParts(!n ? m.text : n === 1 ? m.replies[0].answer : askAnsweredText(n, n));
      const mediaHtml = renderUserAttachments(parts);
      const bubbleHtml = renderWorkerUserBubble(parts, el, turn.user.index, turn.user.isFirstUser, fullTask, {
        turnId: turn.id, startupAutoExpand: !!(renderOpts.canAutoExpandBrief && turn.user.isFirstUser),
      });
      const uAnchor = allocAnchorKey("u", `${m.turn_id || ""}|${m.started_at || 0}|${(m.text || "").length}|${String(m.text || "").slice(0, 96)}`);
      if (mediaHtml && !parts.hasBubbleContent) {
        partsHtml.push(`<div class="msg user is-media-only" data-seg-key="u" data-anchor-key="${esc(uAnchor)}">${mediaHtml}</div>`);
      } else if (mediaHtml) {
        partsHtml.push(`<div class="mine-group" data-seg-key="u" data-anchor-key="${esc(uAnchor)}">${mediaHtml}${bubbleHtml}</div>`);
      } else {
        partsHtml.push(bubbleHtml.replace(/^<div /, `<div data-seg-key="u" data-anchor-key="${esc(uAnchor)}" `));
      }
      if (renderOpts.msgActs) {
        partsHtml.push(threadMsgActsHtml("u", m, turn.copyBase + turn.user.index, true, !!parts.bodyRaw.trim(), !!renderOpts.forkActs, renderOpts.splitActs));
      }
    }

    let stepSeq = 0;
    let stepSegCount = 0;
    let askSeq = 0;
    let proseSeq = 0; // one series: a reply the next step makes a note of keeps its key, and so its node
    let compactSeq = 0;
    let retrySeq = 0;
    let refusalSeq = 0;
    let apiErrSeq = 0;
    let lastStepSegIdx = -1;
    for (let si = 0; si < turn.segments.length; si++) {
      if (turn.segments[si].kind === "steps") lastStepSegIdx = si;
    }

    for (let si = 0; si < turn.segments.length; si++) {
      const seg = turn.segments[si];
      if (seg.kind === "steps") {
        const isLastStepSeg = si === lastStepSegIdx;
        const segStatus = seg.status || turn.status;
        const segActive = segStatus === "active";
        // A personal chat's plan calls show as its list alone, and thoughts only where asked for; what the hub summed up
        // of their run is reckoned without them. While nothing else runs, the live row says the agent thinks; the open
        // pane's run line does there, and a row of nothing is not drawn.
        const steps = seg.steps.filter((s) => (renderOpts.showThinking || s.msg.kind !== "thought") && !(renderOpts.selfChat && (s.msg.name === TURN_PLAN_TOOL || parseWorkerTodoMsg(s.msg))));
        const cut = steps.length < seg.steps.length;
        if (seg.lazyWork ? !renderOpts.showThinking && seg.work?.items === seg.work?.thoughts : !steps.length && (renderOpts.showThinking || renderOpts.runLine || !segActive || seg.waiting)) continue;
        const built = steps.map((rawItem, idx) => buildTlStep(rawItem, turn, stepSeq++, isLastStepSeg && idx === steps.length - 1, liveCtx, renderOpts, segActive, !!seg.waiting));
        const segKey = seg.segKey || (stepSegCount === 0 ? turn.id : `${turn.id}:seg${stepSegCount}`);
        stepSegCount++;
        const rawRef = segActive ? steps[0]?.msg : steps[steps.length - 1]?.msg;
        const refStep = segActive ? built[0] : built[built.length - 1];
        const capSeed = refStep
          ? `${rawRef?.step_id || ""}|${refStep.kind || ""}|${refStep.startedAt || Number(rawRef?.started_at) || 0}|${refStep.rawName || rawRef?.name || ""}|${String(refStep.target || refStep.text || rawRef?.text || "").slice(0, 64)}`
          : segKey;
        // In a paged chat the first step also identifies the collapsed run.
        // Older hubs can use one block for several separate capsules.
        const firstStep = chat && (seg.steps[0]?.msg.step_id || seg.lazyWork?.block);
        // A thought, some prose and another tool can share one line.
        // The thought may join the previous live run, changing the order.
        const capLine = firstStep && seg.line ? `${seg.line}:${tlHash32(firstStep)}` : seg.line;
        const capAnchor = allocAnchorKey("cap", firstStep || capSeed, capLine);
        const pick = seg.lazyWork && el?._pages?.expired ? false : tlRowPick(tlState, seg);
        partsHtml.push(renderTurnTimelineSegment(turn, built, segKey, tlState, foldEnabled, segStatus, capAnchor, !!seg.waiting, !!seg.interrupted, (!cut && seg.work) || null, seg.lazyWork || null, pick, renderOpts));
      } else if (seg.kind === "ask") {
        const am = seg.item.msg;
        const askAnchor = allocAnchorKey("ask", `${am.started_at || 0}|${am.name || ""}|${(am.text || "").length}|${String(am.text || "").slice(0, 96)}`, am.line);
        const askHtml = renderTurnAsk(am, msgs, seg.item.index, el, liveCtx, seg.item);
        partsHtml.push(askHtml.replace(/^<div /, `<div data-seg-key="ask:${askSeq++}" data-anchor-key="${esc(askAnchor)}" `));
      } else if (seg.kind === "compaction") {
        const cm = seg.item.msg;
        const compactKey = `${turn.id}:cmp:${compactSeq++}`;
        const cmpAnchor = allocAnchorKey("cmp", `${cm.started_at || 0}|${(cm.text || "").length}|${String(cm.text || "").slice(0, 96)}`, cm.line);
        const isOpen = !!el?._openCompactKeys?.has?.(compactKey);
        const label = [cm.idle ? tx("thread.compactIdle", "离开期间压缩了上下文") : tx("thread.compactContinuation", "上下文已自动压缩续接"),
          cm.pre_tokens > 0 ? tx("thread.compactFrom", "原 {n} tokens", { n: chpCompactTokens(cm.pre_tokens) }) : ""].filter(Boolean).join(" · ");
        const action = tx("thread.compactViewSummary", "查看摘要");
        partsHtml.push(
          `<details class="compact-sep" data-seg-key="cmp:${esc(compactKey)}" data-anchor-key="${esc(cmpAnchor)}" data-compact-key="${esc(compactKey)}"${isOpen ? " open" : ""}>`
          + `<summary class="compact-sep-sum">`
          + `<span class="compact-sep-pill">`
          + `<span class="compact-sep-label">${esc(label)}</span>`
          + `<span class="compact-sep-dot" aria-hidden="true">·</span>`
          + `<span class="compact-sep-act">${esc(action)}</span>`
          + `<span class="compact-sep-chev" aria-hidden="true">›</span>`
          + `</span>`
          + `</summary>`
          + `<div class="compact-sep-body">${md(cm.text || "")}</div>`
          + `</details>`
        );
      } else if (seg.kind === "retry") {
        const rm = seg.item.msg;
        const rtyKey = `rty:${retrySeq++}`;
        const rtyAnchor = allocAnchorKey("rty", `${rm.started_at || 0}|${(rm.text || "").length}|${String(rm.text || "").slice(0, 96)}`, rm.line);
        partsHtml.push(renderSystemRetryNoticeHtml(rm.text || "", ` data-seg-key="${rtyKey}" data-anchor-key="${esc(rtyAnchor)}"`));
      } else if (seg.kind === "refusal") {
        const fm = seg.item.msg;
        partsHtml.push(renderRefusalNoticeHtml(fm.name, ` data-seg-key="rfs:${refusalSeq++}" data-anchor-key="${esc(allocAnchorKey("rfs", String(fm.started_at || 0), fm.line))}"`));
      } else if (seg.kind === "api-error") {
        const em = seg.item.msg;
        const errKey = `err:${apiErrSeq++}`;
        const errAnchor = allocAnchorKey("err", `${em.started_at || 0}|${(em.text || "").length}|${String(em.text || "").slice(0, 96)}`, em.line);
        // Its open state lives with the compactions', so a redraw keeps it.
        const errOpenKey = `${turn.id}:${errKey}`;
        // Retried only on a retry that follows in its turn, retrying only while
        // one runs: a new message or a working agent is no retry.
        let errState = "interrupted";
        if (turn.segments.slice(si + 1).some((s) => s.kind === "retry")) {
          errState = "retried";
        } else if (turn.isLastTurn && si === turn.segments.length - 1 && liveCtx?.isRetrying) {
          errState = "retrying";
        }
        partsHtml.push(renderApiErrorNoticeHtml(em, seg.errKind, errState, ` data-seg-key="${errKey}" data-anchor-key="${esc(errAnchor)}" data-compact-key="${esc(errOpenKey)}"`, !!el?._openCompactKeys?.has?.(errOpenKey)));
      } else if (seg.kind === "interim" || seg.kind === "reply") {
        const isInterim = seg.kind === "interim";
        const rm = seg.item.msg;
        const segKey = `rep:${proseSeq++}`;
        const repAnchor = allocAnchorKey("rep", `${rm.started_at || 0}|${(rm.text || "").length}|${String(rm.text || "").slice(0, 128)}`, rm.line);
        const output = !isInterim && (!rm.status || rm.status === "done") && renderOpts.outputMachine !== undefined && mayIncludeReplyFile(rm.text)
          ? { machine: renderOpts.outputMachine, at: Number(rm.started_at) || 0 } : null;
        // Some logs append chunks without a status. Keep an already displayed preview if the
        // next task wakes the session before any new text arrives, even on untagged logs.
        const prev = el._streamMeta;
        const settled = output && (rm.phase === "final" || rm.status === "done"
          || (prev?.hasOutput && prev.turnId === turn.id && prev.segKey === segKey && prev.text === rm.text));
        const isStreamingReply = !isInterim && !settled && turn.isLastTurn && si === turn.segments.length - 1 && !!liveCtx?.isLiveWorking;
        const bodyHtml = isStreamingReply
          ? md(rm.text, { basePath, noCache: true, streaming: true })
          : md(rm.text, { basePath, output });
        partsHtml.push(`<div class="msg assistant${isInterim ? " is-interim" : ""}" data-seg-key="${segKey}" data-anchor-key="${esc(repAnchor)}">${bodyHtml}</div>`);
        // Only a finished turn's final reply forks: nothing but a compaction notice after it, once it stopped working.
        const canFork = !!renderOpts.forkActs && !isInterim && !!turn.user && turn.status === "done"
          && turn.segments.slice(si + 1).every((s) => s.kind === "compaction")
          && !(turn.isLastTurn && liveTurnOpen(liveCtx));
        if (renderOpts.msgActs) partsHtml.push(threadMsgActsHtml(segKey, rm, turn.copyBase + seg.item.index, false, true, canFork, renderOpts.splitActs));
      }
    }
    if (turn.isLastTurn && cards) partsHtml.push(cards.running);
    partsHtml.push(cards?.tasks.get(turn) || "");

    // The end-of-turn box under the closing reply, while it asks: not a recap alone (the reply says that, and a personal
    // session's sidebar row), nor one I closed. A personal chat shows it once the turn is over, and not beside a task
    // that waits for me, unless the work waits on it.
    const wm = turn.wrap?.msg;
    if (wm?.name === "wrap_up" && !wrapClosed(wm) && !(renderOpts.selfChat && turn.isLastTurn && (liveCtx?.isLiveWorking || (cards?.asks && !wm.blocked)))) {
      const wrapHtml = renderTurnAsk(wm, msgs, turn.wrap.index, el, liveCtx);
      const wrapAnchor = allocAnchorKey("ask", `${wm.started_at || 0}|${wm.name || ""}|${(wm.text || "").length}|${String(wm.text || "").slice(0, 96)}`, wm.line);
      if (wrapHtml) partsHtml.push(wrapHtml.replace(/^<\w+/, `$& data-seg-key="ask:wrap" data-anchor-key="${esc(wrapAnchor)}"`));
    }

    if (renderOpts.awaitingFirstProgress && turn.isLastTurn && turn.segments.length === 0) {
      partsHtml.push(renderStartupRailHtml(tx("worker.startingOutput", "正在启动，等待首条输出…"), { solo: false, segKey: "startup-rail" }));
    }

    return `<div class="turn" data-turn-id="${esc(turn.id)}" data-turn-status="${esc(turn.status)}">${partsHtml.join("")}</div>`;
  }
  function stopTlLiveTicker(el) {
    if (!el || !el._tlTicker) return;
    clearInterval(el._tlTicker);
    el._tlTicker = 0;
  }
  function syncTlLiveTicker(el) {
    if (!el || document.hidden || el._isEnded || !el._hasTimedLiveDur) {
      stopTlLiveTicker(el);
      return;
    }
    if (el._tlTicker) return;
    el._tlTicker = setInterval(() => {
      if (document.hidden || el._isEnded || !el._hasTimedLiveDur) {
        stopTlLiveTicker(el);
        return;
      }
      const nodes = el.querySelectorAll?.("[data-dur-for][data-started-at]");
      if (!nodes || !nodes.length) {
        stopTlLiveTicker(el);
        return;
      }
      const now = Date.now();
      for (const n of nodes) {
        const started = Number(n.dataset?.startedAt);
        if (!started) continue;
        const txt = tlFormatRunningMs(Math.max(100, now - started));
        if (n.textContent !== txt) n.textContent = txt;
      }
    }, 100);
  }
  function syncTlLiveWhisper(el, tail) {
    if (!el || !el._hasRunningStep) return;
    const flat = String(tail || "").replace(/\s*\n+\s*/g, " · ").trim();
    if (!flat) return;
    const nodes = el.querySelectorAll?.(".tl-step.is-running .tl-whisper");
    const last = nodes && nodes.length ? nodes[nodes.length - 1] : null;
    if (last) {
      if (last.textContent !== flat) last.textContent = flat;
      if (last.hidden) last.hidden = false;
    }
  }

  function renderWorkerTaskBriefHtml(task, el, opts = null) {
    const raw = String(task || "").trim();
    if (!raw) return "";
    const parts = parseUserParts(raw);
    const mediaHtml = renderUserAttachments(parts);
    const bubbleHtml = renderWorkerUserBubble(parts, el, 0, true, raw, {
      forceTaskBrief: true,
      startupAutoExpand: !!opts?.startupAutoExpand,
    });
    if (mediaHtml && !parts.hasBubbleContent) {
      return `<div class="msg user is-media-only">${mediaHtml}</div>`;
    }
    return mediaHtml ? `<div class="mine-group">${mediaHtml}${bubbleHtml}</div>` : bubbleHtml;
  }

  const STARTUP_FALLBACK_MS = 20000;
  const STARTUP_FALLBACK_WARM_MS = 3000;
  const STARTUP_CMD_RE = /--dangerously-|--full-auto|--ask-for-approval|--sandbox\b|--allowedTools|--append-system-prompt|--auto-approve|--approve\b|\bcalico\s+_bridge\b/;
  const STARTUP_UNIX_PROMPT_RE = /^(?:[\w.-]+@[\w.-]+[:\s][^\n]*?[$%#❯›>]|\[[^\]]+\][$%#]|[$%#])\s*\S/;
  const STARTUP_LAUNCH_CLI_RE = /^(?:(?:[\w.-]+@[\w.-]+[:\s][^\n]*?[$%#❯›>]|\[[^\]]+\][$%#]|[$%#❯›>])\s*)?(?:(?:env|exec|nohup|cd\s+(?:'[^']*'|"[^"]*"|\S+)\s*&&)\s+)*(?:[A-Z_][A-Z0-9_]*=(?:'[^']*'|"[^"]*"|\S+)\s+)*(?:~?\/[\w./-]+\/)?(?:claude|codex|gemini|agy|antigravity|cursor-agent|cursor|doubao|pi|omp|oh-my-pi|calico)\b/;
  const STARTUP_SHELL_INIT_LINE_RE = /^(?:-?(?:ba|z|da|k|c|tc|fi)?sh:\s+|last login:\s|[\w.-]+@[\w.-]+[:\s][^\n]*?[$%#❯›>]\s*$|\[[^\]]+\][$%#]\s*$|[$%#]\s*$)/i;
  const STARTUP_SHELL_RC_NOISE_RE = /^-?(?:ba|z|da|k|c|tc|fi)?sh:\s+(?:(?:[^:\s]*[/\\])?(?:\.(?:bash_profile|bash_aliases|bashrc|profile|zshrc|zprofile|zshenv|zlogin)|\/etc\/(?:profile(?:\.d\/\S+)?|bash\.bashrc|bashrc|zshrc)):|(?:line\s+\d+:\s+)?(?:dircolors|mesg|tput|stty|compinit|complete|bind|shopt|locale|fortune|neofetch|fastfetch|direnv|starship|oh-my-posh|zoxide)\s*:\s*(?:command not found|no such file or directory)|command not found:\s*(?:dircolors|mesg|tput|stty|compinit|complete|bind|shopt|locale|fortune|neofetch|fastfetch|direnv|starship|oh-my-posh|zoxide)\b)/i;
  const STARTUP_SHELL_ERR_RE = /\b(?:command not found|permission denied|no such file or directory|no such file|exec format error|cannot execute|segmentation fault|cannot find module)\b|\bexited with code [1-9]\d*\b/i;
  const STARTUP_HARD_ERR_LEAD_RE = /^(?:api )?error[:：\s]|^fatal[:：]|^panic:/i;
  const STARTUP_AGENT_BANNER_RE = /^(?:claude code|>?_?\s*openai codex|gemini cli|antigravity|cursor agent|welcome to |loading\b|initializing\b|booting\b|starting\b|connecting\b|[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]\s|\?\s*for shortcuts|shift\+tab)/i;
  const STARTUP_AGENT_ACTIVE_RE = /(?:^[○●]\s*(?:thought\s+for\s+\d|thinking\b|ran\s+(?:\d+\s+)?commands?\b|ran\s+\(|running\s+command|explored\s+\d+\s+files?\b|edited\s+\d+\s+files?\b|read\s+\d+\s+files?\b|searched\b)|(?:^|[\s·•第])\d+\/\d+\s*(?:steps?\b|步)|\b(?:esc|ctrl\+c)\s+to\s+(?:interrupt|cancel)\b|\bctrl\+o\s+to\s+expand\b)/i;
  const STARTUP_LIVE_ACTIVE_TAIL_RE = /(?:thought\s+for\s+\d|\b(?:thinking|pondering|working|running(?:\s+command)?|reading|writing|editing|searching|exploring|executing|compacting|planning)\b|\bran\s+(?:\d+\s+)?commands?\b|(?:^|[\s·•第])\d+\/\d+\s*(?:steps?\b|步)|正在(?:思考|运行|执行|读取|编辑|搜索))/i;
  const STARTUP_ALERT_RES = [
    ["prompt", /do you trust|trust this |hooks need review|enter to confirm|信任此文件夹|是否信任/i],
    ["auth", /select (?:login|auth)|sign in with|codex login|not (?:logged|signed) in|please sign in|login (?:reached|timed|expired)|(?:^|[\s·•])\/login\b|invalid api key|登录(?:超时|已?过期)|未登录|请重新登录/i],
    ["error", /\b(?:command not found|permission denied|no such file|exec format error|cannot execute|segmentation fault|cannot find module)\b|\bexited with code [1-9]\d*\b|^(?:api )?error[:：\s]|^fatal[:：]|^panic:/i],
  ];
  const STARTUP_ALERT_TX = {
    auth: ["worker.startupAlertAuth", "检测到登录提示"],
    prompt: ["worker.startupAlertPrompt", "检测到确认弹窗"],
    error: ["worker.startupAlertError", "检测到启动报错"],
  };

  function startupAlertHtml(st) {
    const label = STARTUP_ALERT_TX[st.alert];
    if (!label) return "";
    const action = canViewTerminal(find(current)) ? startupTermBtnHtml("detail", current, tx("worker.startupFullTerm", "打开实时终端")) : "";
    return esc(st.detail || tx(...label)) + action;
  }

  function normalizeStartupDetail(raw) {
    if (typeof raw !== "string") return "";
    const flat = raw.replace(/[\r\n\t]+/g, " ").replace(/\s+/g, " ").trim();
    if (!flat) return "";
    return flat.length > 160 ? flat.slice(0, 159).trimEnd() + "…" : flat;
  }

  function resolveStartupLogAlert(cleaned, opts) {
    if (typeof opts?.alert === "string") return opts.alert;
    if (opts?.ready || opts?.bootOnly || !cleaned) return "";
    const kept = [];
    for (const raw of cleaned.split("\n")) {
      const ln = raw.trim();
      if (!ln) continue;
      const isCmd = STARTUP_LAUNCH_CLI_RE.test(ln) ||
        (STARTUP_CMD_RE.test(ln) && !STARTUP_SHELL_ERR_RE.test(ln) && !STARTUP_HARD_ERR_LEAD_RE.test(ln) && !/^[✗✘■]\s+\S/.test(ln));
      if (isCmd) {
        const shouldReset = STARTUP_UNIX_PROMPT_RE.test(ln) ||
          STARTUP_CMD_RE.test(ln) ||
          (kept.length > 0 && kept.every((k) => STARTUP_SHELL_INIT_LINE_RE.test(k)));
        if (shouldReset) kept.length = 0;
        continue;
      }
      kept.push(ln);
    }
    if (!kept.length) return "";
    const promptRe = STARTUP_ALERT_RES[0][1];
    const authRe = STARTUP_ALERT_RES[1][1];
    const errRe = STARTUP_ALERT_RES[2][1];
    let lastAgentUI = -1;
    let lastActiveWork = -1;
    let lastPrompt = -1;
    for (let i = 0; i < kept.length; i++) {
      const ln = kept[i];
      const lead = ln.replace(/^[⚠■✗✘⎿⏺●•❯›>\s]+/, "").trim();
      if (authRe.test(ln) || (lead && authRe.test(lead))) return "auth";
      if (promptRe.test(ln) || (lead && promptRe.test(lead))) lastPrompt = i;
      const isErr = errRe.test(ln) || (lead && errRe.test(lead)) || (/^[✗✘■]\s+\S/.test(ln) && !/\b0\s+errors?\b/i.test(ln));
      if (!isErr) {
        if (STARTUP_AGENT_ACTIVE_RE.test(ln)) {
          lastActiveWork = i;
          lastAgentUI = i;
        } else if (STARTUP_AGENT_BANNER_RE.test(ln)) {
          lastAgentUI = i;
        }
      }
    }
    if (lastPrompt >= 0 && lastPrompt > lastActiveWork) return "prompt";
    for (let i = 0; i < kept.length; i++) {
      const ln = kept[i];
      if (STARTUP_SHELL_RC_NOISE_RE.test(ln)) continue;
      const lead = ln.replace(/^[⚠■✗✘⎿⏺●•❯›>\s]+/, "").trim();
      const isShellErr = STARTUP_SHELL_ERR_RE.test(ln) || (lead && STARTUP_SHELL_ERR_RE.test(lead));
      const isHardErr = (/^[✗✘■]\s+\S/.test(ln) && !/\b0\s+errors?\b/i.test(ln)) ||
        STARTUP_HARD_ERR_LEAD_RE.test(ln) ||
        (lead && STARTUP_HARD_ERR_LEAD_RE.test(lead));
      if (!isShellErr && !isHardErr) continue;
      if (i < lastActiveWork) continue;
      if (isShellErr && !isHardErr && i < lastAgentUI) continue;
      if (isShellErr && !isHardErr && lastActiveWork >= 0 && /^[└├╰│┃]/.test(ln)) continue;
      return "error";
    }
    return "";
  }

  function isLiveActiveWorkingProgress(live) {
    if (!live || live.status !== "working") return false;
    const tail = String(live.tail || "").trim();
    const meta = String(live.meta || "").trim();
    if (!tail && !meta) return false;
    if (tail && resolveStartupLogAlert(tail, {})) return false;
    if (meta) return true;
    return STARTUP_LIVE_ACTIVE_TAIL_RE.test(tail);
  }

  function startupTermBtnHtml(scope, paneId, btnLabel, ghost = false) {
    if (scope === "detail" && !canViewTerminal(find(paneId))) return "";
    const paneAttr = paneId ? ` data-pane="${esc(paneId)}"` : "";
    return `<button type="button" class="wd-startup-btn${ghost ? " is-ghost" : ""}" data-act="startup-term" data-scope="${esc(scope)}"${paneAttr}>`
      + `<svg class="wd-startup-btn-ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M2.5 3.5h11a1 1 0 0 1 1 1v7a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1v-7a1 1 0 0 1 1-1Z"/><path d="M4.5 6.5 6.75 8.25 4.5 10"/><path d="M8 10h3.25"/></svg>`
      + `<span>${esc(btnLabel)}</span></button>`;
  }

  function isMatureLiveWorker(ctx = null) {
    const c = ctx || resolveWorkerContext();
    const w = c?.supW;
    const pane = c?.liveAgent || (!c?.past ? c?.livePane : null);
    if (!pane || w?.ended) return false;
    const st = resolveEffectiveWorkerStatus(w, pane);
    if (st === "starting") return false;
    const createdMs = parseCreatedMs(w?.created_at || pane?.created_at || pane?.started);
    return !!(createdMs > 0 && (Date.now() - createdMs) >= 45000);
  }

  function clearStartupFallback(el) {
    if (!el) return;
    if (el._startup?.timer) clearTimeout(el._startup.timer);
    if (el._matureStartupGraceTimer) {
      clearTimeout(el._matureStartupGraceTimer);
      el._matureStartupGraceTimer = 0;
    }
    el._startup = null;
  }

  function computeStartupFallbackDelayMs(liveAgent, supW) {
    const createdMs = parseCreatedMs(supW?.created_at || liveAgent?.created_at || liveAgent?.started);
    if (createdMs > 0) {
      const age = Date.now() - createdMs;
      if (age >= STARTUP_FALLBACK_MS) return STARTUP_FALLBACK_WARM_MS;
      if (age >= 0) return Math.max(STARTUP_FALLBACK_WARM_MS, STARTUP_FALLBACK_MS - age);
    }
    return STARTUP_FALLBACK_MS;
  }

  function scheduleStartupFallback(el, opts = {}) {
    if (!el) return null;
    const scope = opts.scope || (el.id === "wd-thread" ? "wd" : "detail");
    const paneId = opts.paneId || (scope === "wd" ? wdPaneId : current) || "";
    const prev = el._startup;
    let st = prev && prev.scope === scope && prev.paneId === paneId ? prev : null;
    if (!st) {
      clearStartupFallback(el);
      st = {
        scope,
        paneId,
        task: opts.task || "",
        delayed: false,
        ready: false,
        alert: "",
        detail: "",
        timer: 0,
        isAlive: opts.isAlive || null,
      };
      el._startup = st;
    } else {
      if (opts.task !== undefined) st.task = opts.task;
      if (opts.isAlive) st.isAlive = opts.isAlive;
    }
    if (opts.ready === true) {
      st.ready = true;
      st.alert = "";
      st.detail = "";
      st.delayed = false;
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
    }
    const effSt = resolveEffectiveWorkerStatus(opts.supW, opts.liveAgent);
    const isSettledIdle = opts.status === "idle" || opts.status === "done";
    const serverClearedAlert = opts.alert === "";
    if (!st.alert && !st.ready && !opts.ready && !isSettledIdle && !opts.suppressEffError && !serverClearedAlert && (effSt === "error" || effSt === "failed")) {
      st.alert = "error";
      st.delayed = true;
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
    }
    if (!st.delayed && !st.ready && !opts.ready && !st.timer) {
      const waitMs = typeof opts.delayMs === "number"
        ? opts.delayMs
        : computeStartupFallbackDelayMs(opts.liveAgent, opts.supW);
      st.timer = setTimeout(() => {
        if (el._startup !== st) return;
        st.timer = 0;
        if ((st.isAlive && !st.isAlive()) || el._msgs?.length) {
          clearStartupFallback(el);
          return;
        }
        if (st.ready) return;
        st.delayed = true;
        const paint = () => {
          if (el._startup !== st || (st.isAlive && !st.isAlive()) || el._msgs?.length || st.ready) return;
          renderStartupPlaceholder(el, st.task);
        };
        if (scope === "wd" && !isDesktopDrawerViewport() && isWdSlidePending()) {
          scheduleAfterWdSlide(paint);
        } else {
          paint();
        }
      }, waitMs);
    }
    return st;
  }

  function syncStartupStatus(el, status, info = null) {
    if (!el) return false;
    if (el._msgs?.length) {
      clearStartupFallback(el);
      return false;
    }
    const st = el._startup;
    if (!st) return false;
    const isStructured = !!info?.structured;
    const isIdleOrDone = status === "idle" || status === "done";
    const isActiveWorking = isLiveActiveWorkingProgress(info);
    if (isStructured) {
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
      if (st.alert === "auth" || (!st.alert && !st.delayed)) return false;
      st.alert = "";
      st.detail = "";
      st.delayed = false;
      renderStartupPlaceholder(el, st.task);
      return true;
    }
    if (!isIdleOrDone && !isActiveWorking) return false;
    if (!st.alert || st.alert === "auth") return false;
    // A failed start at rest, still with no log, keeps the way to its terminal; a prompt just answered goes on loading.
    st.delayed = st.alert === "error" && isIdleOrDone && !st.ready && startsQuietly(el, st.task);
    st.alert = "";
    st.detail = "";
    if (!st.ready && !st.timer) {
      scheduleStartupFallback(el, {
        scope: st.scope,
        paneId: st.paneId,
        task: st.task,
        isAlive: st.isAlive,
        status,
        suppressEffError: true,
      });
    }
    renderStartupPlaceholder(el, st.task);
    return true;
  }

  function recordStartupLog(el, text, opts = {}) {
    if (!el) return;
    if (el._msgs?.length) {
      clearStartupFallback(el);
      return;
    }
    const st = scheduleStartupFallback(el, opts);
    if (!st) return;
    const cleaned = text ? cleanLog(String(text)) : "";
    const hasServerAlert = typeof opts?.alert === "string";
    const isReady = !!opts?.ready;
    const alert = isReady ? "" : resolveStartupLogAlert(cleaned, opts);
    const nextDetail = alert === "error" ? normalizeStartupDetail(opts?.detail) : "";
    if (isReady) {
      st.ready = true;
      st.alert = "";
      st.detail = "";
      st.delayed = false;
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
      renderStartupPlaceholder(el, st.task);
      return;
    }
    if (alert) {
      st.ready = false;
      st.alert = alert;
      st.detail = nextDetail;
      st.delayed = true;
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
      renderStartupPlaceholder(el, st.task);
      return;
    }
    if (hasServerAlert && st.alert) {
      st.alert = "";
      st.detail = "";
      st.delayed = false;
      scheduleStartupFallback(el, { ...opts, suppressEffError: true });
    } else if (st.ready && (opts?.ready === false || hasServerAlert)) {
      st.ready = false;
      scheduleStartupFallback(el, opts);
    }
    renderStartupPlaceholder(el, st.task);
  }

  function renderPlainShellFallback(el, text) {
    if (!el) return;
    setSessCardRaw(sessCardOf(el), true);
    if (el.id === "thread") syncPlan(null);
    clearStartupFallback(el);
    const hadSkel = !!el.querySelector?.(".thread-skel");
    const skelOpacity = hadSkel ? captureWdSkelOpacity(el) : "";
    const hadColdWait = el.id === "wd-thread" && (!!el._awaitingLoad || !!el.classList?.contains?.("is-switching-load"));
    const was = el._fresh || nearBottom(el) || !el.childElementCount;
    if (el.id === "wd-thread") {
      el._awaitingLoad = false;
      el.classList?.remove?.("is-switching-load");
    }
    const note = esc(tx("detail.fallbackShell", "普通终端，这里显示终端输出"));
    el._sig = "";
    el._rawMsgsSig = "";
    el._tailRawSig = "";
    el._tailCacheKey = "";
    el._renderedCacheKey = "";
    if (el.id === "wd-thread") el._renderedWorkerKey = activeWorkerKey || "";
    el._blocks = null;
    el._last = null;
    el._lazyRuns = null;
    el.innerHTML = `<div class="fallback-note">${note}</div><pre class="termcard">${esc(cleanLog(text || ""))}</pre>`;
    stick(el, was);
    if ((hadSkel || hadColdWait) && el.id === "wd-thread") triggerWdContentReveal(el, { fromSkel: hadSkel, skelOpacity });
  }

  // A chat of my own speaks of its start only when something is wrong: till its messages are read it is loading, and with
  // none to read it is an empty chat.
  function startsQuietly(el, task) {
    const v = el.id === "thread" ? find(current) : null;
    return el.id === "thread" && !task && !(v && isCalicoOwned(v));
  }

  function renderStartupPlaceholder(el, task, noteText, opts = null) {
    if (!el) return;
    setSessCardRaw(sessCardOf(el), false); // an agent starting: its card, not a terminal's
    if (el._opening) {
      // A real login/trust prompt or failure still needs attention. Keep the
      // conversation in place and put just that action above the composer.
      ncNotice(el._opening);
      return;
    }
    const rawTask = String(task || "").trim();
    const autoExpand = opts?.startupAutoExpand !== undefined ? !!opts.startupAutoExpand : shouldAutoExpandStartupBrief(el);
    const briefHtml = renderWorkerTaskBriefHtml(task, el, { startupAutoExpand: autoExpand });
    const kickerSig = tx("worker.taskBgLabel", "任务背景");
    if (el.id === "wd-thread") {
      el._hasTaskBriefFold = !!(briefHtml && rawTask);
      el._taskBriefPreview = rawTask ? (extractCleanIntent(rawTask) || firstCleanThreadLine(rawTask) || "") : "";
      if (activeWorkerKey) syncWdSummaryBar();
    }
    const st = el._startup;
    const isReady = !!(st?.ready && !st?.alert);
    const isDelayed = !!st?.delayed && !isReady;
    const scope = st?.scope || (el.id === "wd-thread" ? "wd" : "detail");
    const paneId = st?.paneId || (scope === "wd" ? wdPaneId : current) || "";
    let html = "";
    let sig = "";
    if (!isDelayed && startsQuietly(el, rawTask)) {
      if (isReady || el._msgs) {
        const label = tx("detail.emptyThread", "还没有对话。发一条消息开始吧。");
        // No log found: it may hold a conversation all the same, to be read in its terminal.
        const action = el._msgs ? "" : startupTermBtnHtml(scope, paneId, tx("worker.startupFullTerm", "打开实时终端"), true);
        html = sig = `<div class="thread-empty">${esc(label)}${action}</div>`;
      } else if (el.querySelector?.(".thread-skel, .thread-empty")) return; // an empty one stays so till its first message is in
      else html = sig = SKELETON;
    } else if (isReady) {
      const readyLabel = noteText || tx("worker.startupReady", "新会话已就绪，等待消息");
      const btnLabel = tx("worker.startupFullTerm", "打开实时终端");
      const actionHtml = paneId ? startupTermBtnHtml(scope, paneId, btnLabel, true) : "";
      const readyHtml = `<div class="wd-startup-note${briefHtml ? "" : " is-solo"} is-ready">`
        + `<span class="wd-startup-ready-msg"><span class="dot idle" aria-hidden="true"></span><span class="wd-startup-label">${esc(readyLabel)}</span></span>${actionHtml}`
        + `</div>`;
      html = briefHtml + readyHtml;
      sig = `startup-ready:${rawTask}|${kickerSig}|${readyLabel}|${paneId ? btnLabel : ""}`;
    } else if (!isDelayed) {
      const label = noteText || tx("worker.startingOutput", "正在启动，等待首条输出…");
      const btnLabel = tx("worker.startupFullTerm", "打开实时终端");
      const actionHtml = paneId ? startupTermBtnHtml(scope, paneId, btnLabel, true) : "";
      const statusHtml = renderStartupRailHtml(label, { solo: !briefHtml, actionHtml });
      html = briefHtml + statusHtml;
      sig = `startup:${rawTask}|${kickerSig}|${label}|${paneId ? btnLabel : ""}`;
    } else {
      const alertKind = st.alert || "";
      const alertTx = STARTUP_ALERT_TX[alertKind];
      const delayedLabel = noteText || (alertTx
        ? tx(alertTx[0], alertTx[1])
        : tx("worker.startupDelayed", "暂未检测到结构化对话记录"));
      const btnLabel = alertKind
        ? tx("worker.startupFullTerm", "打开实时终端")
        : tx("worker.startupOpenTerm", "查看终端输出");
      const btnHtml = paneId ? startupTermBtnHtml(scope, paneId, btnLabel, false) : "";
      const alertCls = alertKind ? ` is-alert is-alert-${alertKind}` : " is-timeout";
      const dotCls = alertKind === "error" ? "error" : alertKind ? "blocked" : "working";
      const detail = alertKind === "error" ? normalizeStartupDetail(st?.detail) : "";
      const roleAttr = alertKind === "error" ? ' role="alert"' : "";
      const detailHtml = detail ? `<div class="wd-startup-detail">${esc(detail)}</div>` : "";
      const boxHtml = `<div class="wd-startup-fallback${briefHtml ? "" : " is-solo"}">`
        + `<div class="wd-startup-note is-delayed${alertCls}${detail ? " has-detail" : ""}"${roleAttr}><span class="wd-startup-msg"><span class="dot ${dotCls}" aria-hidden="true"></span><span>${esc(delayedLabel)}</span></span>${btnHtml}${detailHtml}</div>`
        + `</div>`;
      html = briefHtml + boxHtml;
      sig = `startup-delayed:${rawTask}|${kickerSig}|${alertKind}|${delayedLabel}|${detail}|${paneId ? btnLabel : ""}`;
    }
    el._startupBriefAutoExpanded = !!(briefHtml && el._taskBriefManualState == null && briefHtml.includes("is-startup-open"));
    if (el._sig === sig) return;
    const hadSkel = !!el.querySelector?.(".thread-skel");
    const skelOpacity = hadSkel ? captureWdSkelOpacity(el) : "";
    const hadColdWait = el.id === "wd-thread" && (!!el._awaitingLoad || !!el.classList?.contains?.("is-switching-load"));
    const was = el._fresh || !el.childElementCount || nearBottom(el);
    if (el.id === "wd-thread") {
      el._awaitingLoad = false;
      el.classList?.remove?.("is-switching-load");
    }
    el._sig = sig;
    el._rawMsgsSig = "";
    el._tailRawSig = "";
    el._tailCacheKey = "";
    el._renderedCacheKey = "";
    if (el.id === "wd-thread") el._renderedWorkerKey = activeWorkerKey || "";
    el._blocks = null;
    el._last = null;
    el._lazyRuns = null;
    el.innerHTML = html;
    syncExpandedPrompts(el);
    if (briefHtml) hydrateRichContent(el);
    stick(el, was);
    if ((hadSkel || hadColdWait) && el.id === "wd-thread") triggerWdContentReveal(el, { fromSkel: hadSkel, skelOpacity });
  }

  function syncStartupTask(el, task) {
    if (el?._startup && !el._msgs?.length && task && el._startup.task !== task) {
      el._startup.task = task;
      renderStartupPlaceholder(el, task);
    }
  }

  function drawFallback(text, opts = null) {
    const el = $("#thread");
    const paneId = opts?.paneId || current;
    const v = find(paneId);
    const w = findWorkerForPane(paneId, v);
    if (isKnownAgentPane(paneId, v, w) || opts?.metaAgent || isMetaPending(v)) {
      recordStartupLog(el, text, {
        task: w?.task || "",
        paneId,
        scope: "detail",
        isAlive: opts?.isAlive || (() => paneId === current && curMode() === "chat"),
        liveAgent: (v && v.is_agent) ? v : { status: w?.status || "starting", created_at: w?.created_at },
        supW: w,
        status: opts?.status,
        alert: opts?.alert,
        bootOnly: opts?.bootOnly,
        ready: opts?.ready,
        detail: opts?.detail,
      });
      return;
    }
    renderPlainShellFallback(el, text);
  }

  const LIVE_PAREN_RE = /\s*[(（]([^()（）]*)[)）]\s*$/;
  const LIVE_KEY_RE = /\besc\b|ctrl\+|to (?:interrupt|cancel|expand)/i;
  const LIVE_PHASE_WORD_RE = /^(?:reasoning|compacting|waiting|streaming|working|running|planning|paused|retrying|evaluating)$|\b(?:thinking|thought)\b/i;
  function splitLiveTailMeta(tail = "", meta = "") {
    const flatTail = String(tail || "").replace(/\s*\n+\s*/g, " · ").trim();
    const flatMeta = String(meta || "").trim();
    if (!flatTail || flatMeta) return { tail: flatTail, meta: flatMeta };
    const m = LIVE_PAREN_RE.exec(flatTail);
    if (!m) return { tail: flatTail, meta: "" };
    const counters = [];
    for (const rawPart of m[1].split(/[·•]/)) {
      const p = rawPart.trim();
      if (!p || LIVE_KEY_RE.test(p) || LIVE_PHASE_WORD_RE.test(p)) continue;
      if (/\d/.test(p)) {
        counters.push(p);
      } else {
        return { tail: flatTail, meta: "" };
      }
    }
    if (!counters.length) return { tail: flatTail, meta: "" };
    const head = flatTail.slice(0, m.index).trim();
    return head ? { tail: head, meta: counters.join(" · ") } : { tail: flatTail, meta: "" };
  }
  let lastLive = null;
  // Whether #thread should draw again: its live context (the pane status merged with the live stream) moved off the
  // one it was drawn with, whichever of the two reported it. Never under a session other than the one it was drawn
  // with, and not before its first draw (the draw on its way reads the context itself).
  function liveRedrawDue(th) {
    if (!th?._msgs?.length || typeof th._redraw !== "function" || th._lastLiveWorking === undefined) return false;
    const drawnSession = th._forkSession || th._forkWait;
    const pane = find(current);
    if (drawnSession && drawnSession !== pane?.session) return false;
    const c = resolveThreadLiveContext(th);
    return !!th._lastLiveWorking !== !!c.isLiveWorking || !!th._lastLiveWaiting !== !!c.isWaiting
      || !!th._lastLiveBlocked !== !!c.isBlocked || !!th._lastLiveRetrying !== !!c.isRetrying || !!th._lastLiveFailed !== !!c.isFailed
      || th._threadCwd !== paneThreadCwd(pane) || th._threadMachine !== (pane ? machineOfPane(pane) : undefined)
      || (th._cardsSig !== undefined && th._cardsSig !== cardsSig(th));
  }
  // A live card's answers (its choices and dialog keys) open only while its pane takes dialog answers, as listed
  // now; its terminal view stays. Run on each draw and refresh, since the card's HTML may stay as it was.
  function syncAskActs(box, approve) {
    for (const b of box?.querySelectorAll?.(".ask .pq-opt") || []) {
      const off = !approve || !!b.hasAttribute?.("data-off");
      if (b.disabled !== off) b.disabled = off;
    }
  }
  // A card whose live event l didn't say what it waits for (a node's can't) follows the state, as the header above it does.
  function syncAskStop(box, l, stop) {
    const head = l?.approval && l.blocked_kind === undefined && box?.querySelector?.(".ask-head");
    if (!head) return;
    const cls = `dot blocked${stop ? ` is-${stop}` : ""}`, says = stopKindLabel(stop) || askWants(l.approval.call);
    const dot = head.querySelector(".dot"), wants = head.querySelector(".ask-wants");
    if (dot && dot.className !== cls) dot.className = cls;
    if (wants && wants.textContent !== says) wants.textContent = says;
  }
  // Asked again as the draw runs: the session may have moved meanwhile, or an earlier draw already showed this context.
  function redrawOnLiveChange(th) {
    if (th?._chatView && !th._msgs) restorePlan(th); // nothing from its stream yet
    else if (th && !showsPaneRun(th)) syncPlan(null);
    syncRunLine();
    const v = find(current);
    if (v?.status === "blocked") syncAskStop($("#live"), lastLive, stopKind("blocked", v));
    syncAskActs($("#live"), !!actsOf(find(current)).approve); // each drawLive and each header refresh (renderHead)
    if (liveRedrawDue(th)) queueMicrotask(() => { if (current && curMode() === "chat" && liveRedrawDue(th)) th._redraw(); });
  }
  // Its stream closed: the work it told of may be over by the time I am back. A dialog stays, as its card does on screen.
  function forgetLive() { if (lastLive?.status !== "blocked") lastLive = null; }
  // The open pane's terminal shows a dialog the chat offers to answer.
  function liveDialogShown() {
    const l = lastLive;
    return !!(l && l.status === "blocked" && !l.ask_silenced && l.asking !== false && l.approval);
  }
  function drawLive(l) {
    if (current) {
      const curAg = find(current);
      const curW = findWorkerForPane(current, curAg);
      const curSt = curAg ? resolveEffectiveWorkerStatus(curW, curAg) : "";
      if (curW?.ended || (curAg && (curSt === "gone" || curSt === "stopped" || curSt === "failed" || (!curAg.is_agent && curSt === "shell")))) {
        const th = $("#thread");
        const wasWorking = !!th?._lastLiveWorking;
        clearDetailLive();
        if (wasWorking && th?._msgs?.length && typeof th._redraw === "function") {
          queueMicrotask(() => { if (current && curMode() === "chat") th._redraw?.(); });
        }
        return;
      }
    }
    const prev = lastLive;
    lastLive = l;
    renderPaneQuestions(find(current)); // a dialog on screen comes before its questions
    const isBlockedAsk = liveDialogShown();
    if (current && l && l.status && typeof syncSuperAskFromLive === "function") {
      const curAg = find(current);
      syncSuperAskFromLive(current, curAg?.name || "", l);
    }
    const box = $("#live");
    const th = $("#thread");
    const was = nearBottom(th);
    const wasHidden = !!box.hidden;
    th.classList.toggle("asking", isBlockedAsk);
    if (l.status !== "working") settleOnceTyped(th);
    else if (l.tail) syncTlLiveWhisper(th, l.tail);
    let html = "";
    if (isBlockedAsk) {
      const v = find(current);
      html = askHTML(liveCardAsk(current, l, prev), v ? title(v) : "agent", v?.name === ROUTER, l.blocked_kind ?? stopKind("blocked", v));
    }
    const htmlChanged = html !== box._html;
    mountOrPatchAskBox(box, html, current);
    const nextHidden = !html;
    const changed = nextHidden !== wasHidden || (htmlChanged && !!html);
    box.hidden = nextHidden;
    if (changed) stick(th, was);
    redrawOnLiveChange(th);
  }

  let _askPatchTpl = null;
  function parseAskFragment(html) {
    if (!html || typeof document?.createElement !== "function") return null;
    if (!_askPatchTpl) _askPatchTpl = document.createElement("template");
    if (!_askPatchTpl || !("content" in _askPatchTpl) || !_askPatchTpl.content) return null;
    _askPatchTpl.innerHTML = html;
    return _askPatchTpl.content.firstElementChild || null;
  }
  function patchAskCardInPlace(curAsk, nextAsk) {
    if (!curAsk || !nextAsk) return false;
    const nextPane = nextAsk.getAttribute?.("data-pane");
    if (nextPane != null) curAsk.setAttribute("data-pane", nextPane);
    // Another request in this card (dialog fingerprint or showing): the last click's busy was not for it.
    let moved = false;
    for (const k of ["data-ask-id", "data-ask-interaction"]) {
      const v = nextAsk.getAttribute?.(k);
      if (v != null && curAsk.getAttribute?.(k) !== v) { curAsk.setAttribute(k, v); moved = true; }
    }
    const ticks = nextAsk.getAttribute?.("data-ask-ticks") || "", ticked = ticks && curAsk.getAttribute?.("data-ask-ticks") === ticks;
    curAsk.setAttribute("data-ask-ticks", ticks);
    // An older node's live card names no dialog: another question in it is another request too. Its question, text
    // and options as they read, every word and digit, block by block, spacing aside; not their cursor, nor the screen.
    if (!moved && nextAsk.getAttribute?.("data-ask-id") === "" && !nextAsk.getAttribute("data-ask-interaction")) {
      const said = (a) => {
        const qb = a.querySelector?.(".ask-q");
        return [qb?.querySelector?.(".q"), ...(qb?.querySelector?.(".ctx")?.children || []), ...(a.querySelector?.(".pq-opts")?.children || [])]
          .map((n) => String(n?.textContent || "").replace(/\s+/g, " ").trim()).join("\n");
      };
      moved = said(curAsk) !== said(nextAsk);
    }
    if (moved && curAsk.dataset?.busy) {
      delete curAsk.dataset.busy;
      curAsk.style.opacity = "";
    }
    if (moved) { // folded, opened and scrolled for the last request only
      setAskFold(curAsk, false);
      curAsk.classList?.toggle("is-full", false);
      for (const n of [curAsk, curAsk.querySelector?.(".q"), curAsk.querySelector?.(".ctx")]) if (n) n.scrollTop = 0;
    }
    const curHead = curAsk.querySelector?.(".ask-head");
    const nextHead = nextAsk.querySelector?.(".ask-head");
    if (curHead && nextHead) {
      const cd = curHead.querySelector?.(".dot"), nd = nextHead.querySelector?.(".dot");
      if (cd && nd && cd.className !== nd.className) cd.className = nd.className;
      const cw = curHead.querySelector?.(".who"), nw = nextHead.querySelector?.(".who");
      if (cw && nw && cw.textContent !== nw.textContent) cw.textContent = nw.textContent;
      const cv = curHead.querySelector?.(".ask-wants"), nv = nextHead.querySelector?.(".ask-wants");
      if (cv && nv && cv.textContent !== nv.textContent) cv.textContent = nv.textContent;
      const cs = curHead.querySelector?.(".ask-sum"), ns = nextHead.querySelector?.(".ask-sum");
      if (cs && ns && cs.textContent !== ns.textContent) cs.textContent = ns.textContent;
      const cr = curHead.querySelector?.("button[data-raw]"), nr = nextHead.querySelector?.("button[data-raw]");
      if (cr && nr && cr.textContent !== nr.textContent) cr.textContent = nr.textContent;
      else if (cr && !nr) cr.remove();
      else if (!cr && nr) curHead.insertBefore(nr.cloneNode(true), curHead.querySelector?.("[data-ask-fold]") || null);
      const ca = curHead.querySelector?.("a[href]"), na = nextHead.querySelector?.("a[href]");
      if (ca && na) {
        const nh = na.getAttribute("href") || "";
        if (ca.getAttribute("href") !== nh) ca.setAttribute("href", nh);
        if (ca.textContent !== na.textContent) ca.textContent = na.textContent;
      }
    }
    const curQBox = curAsk.querySelector?.(".ask-q");
    const nextQBox = nextAsk.querySelector?.(".ask-q");
    if (curQBox && nextQBox) {
      const cq = curQBox.querySelector?.(".q"), nq = nextQBox.querySelector?.(".q");
      if (cq && nq && cq.textContent !== nq.textContent) cq.textContent = nq.textContent;
      const curCtx = curQBox.querySelector?.(".ctx"), nextCtx = nextQBox.querySelector?.(".ctx");
      if (curCtx && nextCtx) {
        const cKids = curCtx.children || [];
        const nKids = nextCtx.children || [];
        let sameShape = cKids.length === nKids.length;
        for (let i = 0; sameShape && i < cKids.length; i++) {
          if (cKids[i].tagName !== nKids[i].tagName || cKids[i].className !== nKids[i].className) sameShape = false;
        }
        if (sameShape) {
          for (let i = 0; i < cKids.length; i++) {
            if (cKids[i].textContent !== nKids[i].textContent) cKids[i].textContent = nKids[i].textContent;
          }
        } else {
          curCtx.innerHTML = nextCtx.innerHTML;
        }
      } else if (!curCtx && nextCtx) {
        curQBox.appendChild(nextCtx.cloneNode(true));
      } else if (curCtx && !nextCtx) {
        curCtx.remove();
      }
    }
    const curRaw = curAsk.querySelector?.(".ask-raw");
    const nextRaw = nextAsk.querySelector?.(".ask-raw");
    if (curRaw && nextRaw) {
      const prevTop = curRaw.scrollTop;
      if (curRaw.textContent !== nextRaw.textContent) {
        curRaw.textContent = nextRaw.textContent;
        curRaw.scrollTop = prevTop;
      }
    } else if (!curRaw && nextRaw) {
      const cloned = nextRaw.cloneNode(true);
      if (curQBox && curQBox.parentNode === curAsk) curAsk.insertBefore(cloned, curQBox.nextSibling);
      else curAsk.appendChild(cloned);
    } else if (curRaw && !nextRaw) {
      curRaw.remove();
    }
    // Another request's buttons are new ones, even alike: a press on the last one's never becomes a click on these.
    const curOpts = curAsk.querySelector?.(".pq-opts"), nextOpts = nextAsk.querySelector?.(".pq-opts");
    if (curOpts && nextOpts) {
      const cBtns = [...(curOpts.children || [])], nBtns = [...(nextOpts.children || [])];
      const same = (a, b) => a.className === b.className && ["data-choice", "data-k", "data-off"].every((k) => a.getAttribute(k) === b.getAttribute(k)) && a.innerHTML === b.innerHTML;
      nBtns.forEach((nb, i) => {
        if (!cBtns[i]) curOpts.appendChild(nb.cloneNode(true));
        else if (moved || !same(cBtns[i], nb)) curOpts.replaceChild(nb.cloneNode(true), cBtns[i]);
      });
      for (let i = cBtns.length - 1; i >= nBtns.length; i--) cBtns[i].remove();
    }
    let curFreeform = curAsk.querySelector?.(".ask-freeform");
    const nextFreeform = nextAsk.querySelector?.(".ask-freeform");
    // Another request: its input starts clean, not with the last one's draft, disabled state or pending reply. An answer
    // ticked makes none (askTicks), unless a reply is on its way.
    if (moved && curFreeform && !(ticked && !curFreeform.querySelector?.(".ask-freeform-input")?.disabled)) {
      curFreeform.remove();
      curFreeform = null;
    }
    if (curFreeform && nextFreeform) {
      const ci = curFreeform.querySelector?.(".ask-freeform-input");
      const ni = nextFreeform.querySelector?.(".ask-freeform-input");
      if (ci && ni) {
        const nph = ni.getAttribute?.("placeholder") || "";
        if (ci.getAttribute?.("placeholder") !== nph) ci.setAttribute("placeholder", nph);
        const nal = ni.getAttribute?.("aria-label") || "";
        if (ci.getAttribute?.("aria-label") !== nal) ci.setAttribute("aria-label", nal);
      }
      const cb = curFreeform.querySelector?.(".ask-freeform-send");
      const nb = nextFreeform.querySelector?.(".ask-freeform-send");
      if (cb && nb && cb.textContent !== nb.textContent) cb.textContent = nb.textContent;
    } else if (!curFreeform && nextFreeform) {
      const cloned = nextFreeform.cloneNode(true);
      if (curOpts?.parentNode === curAsk) curAsk.insertBefore(cloned, curOpts.nextSibling);
      else curAsk.appendChild(cloned);
    } else if (curFreeform && !nextFreeform) {
      curFreeform.remove();
    }
    const curHint = curAsk.querySelector?.(".ask-login-hint");
    const nextHint = nextAsk.querySelector?.(".ask-login-hint");
    if (curHint && nextHint) {
      if (curHint.textContent !== nextHint.textContent) curHint.innerHTML = nextHint.innerHTML;
    } else if (!curHint && nextHint) {
      curAsk.appendChild(nextHint.cloneNode(true));
    } else if (curHint && !nextHint) {
      curHint.remove();
    }
    if (moved && curAsk.animate) highlightRequest(curAsk);
    return true;
  }
  // pane: whose card it is. Another pane's card is drawn anew, never patched: its fold, draft and busy are not this one's.
  // With no html, the card goes even when an answer already let go of _html.
  function mountOrPatchAskBox(box, html, pane = "") {
    if (!box) return;
    if (!html) {
      box._html = "";
      if (box.innerHTML !== "") box.innerHTML = "";
      return;
    }
    const samePane = box._askPane === pane;
    if (html === box._html && samePane) return;
    box._askPane = pane;
    const curAsk = samePane && box.firstElementChild?.classList?.contains?.("ask") ? box.firstElementChild : null;
    if (curAsk) {
      if (box._html === "" && curAsk.dataset?.busy) {
        delete curAsk.dataset.busy;
        curAsk.style.opacity = "";
      }
      const freshAsk = parseAskFragment(html);
      if (freshAsk?.classList?.contains?.("ask") && patchAskCardInPlace(curAsk, freshAsk)) {
        box._html = html;
        return;
      }
    }
    box._html = html;
    box.innerHTML = html;
    if (box.firstElementChild?.animate) highlightRequest(box.firstElementChild);
  }
  // A live card folds to its head line on this page alone: nothing goes to its pane, and its choices and typed
  // answer stay as they are, only hidden. Patches of the request it shows keep it folded; another request
  // (patchAskCardInPlace), or the card drawn anew, opens. th: the thread above, kept at its bottom if it was there.
  function toggleAskFold(btn, th) {
    const ask = btn.closest(".ask");
    if (!ask) return;
    const was = nearBottom(th);
    const fold = !ask.classList.contains("is-folded");
    setAskFold(ask, fold);
    if (fold && ask.contains(document.activeElement)) btn.focus({ preventScroll: true }); // its input just hid
    stick(th, was);
  }
  // Opens a card's long code, or closes it again; like the fold, this page's own.
  function toggleAskFull(btn, th) {
    const was = nearBottom(th);
    btn.closest(".ask")?.classList.toggle("is-full");
    stick(th, was);
  }
  function setAskFold(ask, fold) {
    ask.classList?.toggle("is-folded", fold);
    const b = ask.querySelector?.("[data-ask-fold]");
    if (!b) return;
    b.setAttribute("aria-expanded", String(!fold));
    b.title = fold ? tx("calico.askUnfoldTip", "展开确认卡片") : tx("calico.askFoldTip", "只折叠这张卡片，不会作答");
    b.textContent = fold ? tx("calico.askUnfold", "展开") : tx("calico.askFold", "折叠");
  }
  function patchNeedsBoxInPlace(curNeeds, it) {
    if (!curNeeds?.classList?.contains?.("needs")) return null;
    const freshNeeds = parseSuperNode(it.render());
    if (!freshNeeds?.classList?.contains?.("needs")) return null;
    const keyOf = (node) => {
      if (!node) return "";
      if (node.classList?.contains("ask")) {
        const p = node.getAttribute?.("data-pane") || "";
        return p ? "ask:" + p : "";
      }
      if (node.classList?.contains("need")) {
        const h = node.getAttribute?.("href") || "";
        return h ? "need:" + h : "";
      }
      return "";
    };
    const existingByKey = new Map();
    const curKids = [...(curNeeds.children || [])];
    for (const c of curKids) {
      const k = keyOf(c);
      if (k && !existingByKey.has(k)) existingByKey.set(k, c);
    }
    const nextKids = [...(freshNeeds.children || [])];
    const used = new Set();
    let structureChanged = false;
    let cursor = curNeeds.firstElementChild;
    for (let i = 0; i < nextKids.length; i++) {
      const nk = nextKids[i];
      const key = keyOf(nk);
      const ex = key ? existingByKey.get(key) : null;
      if (ex && !used.has(ex)) {
        used.add(ex);
        if (key.startsWith("ask:")) {
          patchAskCardInPlace(ex, nk);
        } else {
          const cn = ex.querySelector?.(".name"), nn = nk.querySelector?.(".name");
          if (cn && nn && cn.textContent !== nn.textContent) cn.textContent = nn.textContent;
          const cs = ex.querySelector?.(".sub"), ns = nk.querySelector?.(".sub");
          if (cs && ns && cs.textContent !== ns.textContent) cs.textContent = ns.textContent;
        }
        if (ex === cursor) {
          cursor = cursor.nextElementSibling;
        } else {
          curNeeds.insertBefore(ex, cursor);
          structureChanged = true;
        }
      } else {
        curNeeds.insertBefore(nk, cursor);
        used.add(nk);
        structureChanged = true;
      }
    }
    for (const c of curKids) {
      if (!used.has(c) && c.parentNode === curNeeds) {
        curNeeds.removeChild(c);
        structureChanged = true;
      }
    }
    curNeeds._calicoSig = it.sig;
    return { layoutChanged: structureChanged };
  }

  // Rewrap hard-wrapped terminal dialogs into paragraphs.
  const CJK = /[　-鿿＀-￯]/;
  const BLOCK_ART_ONLY_RE = /^[\s.*░▒▓█▀▄\u2580-\u259F╔╗╚╝═║╭╮╰╯┌┐└┘─━│┃]+$/;
  const BLOCK_ART_GLYPH_RE = /[░▒▓█▀▄\u2580-\u259F╔╗╚╝]|(?:[.*]\s*){4,}/;
  const DIALOG_TAB_LINE_RE = /^\s*(?:(?:←\s*)?[☐☒]\s|←\s*✔\s|✔\s+Submit(?:\s|$)|✔\s+.*[☐☒✔]\s)/;
  const DIALOG_TOOL_LEAD_RE = /^\s*[●⏺]\s+(?:[A-Z][A-Za-z0-9 _.-]{0,40}\(|(?:Stop\s+Task|Monitor|Read|Explored|Edited|Wrote|Created|Deleted|Ran|Searched|Listed|Updated|Called|Fetched|Checked|Bash|Task|Agent|Skill|Grep|Glob|Edit|Write|WebFetch|WebSearch|NotebookEdit|TodoWrite|Subagent)\b)/;
  const DIALOG_TOOL_SUMMARY_RE = /^\s*(?:[●⏺•]\s+)?(?:Read|Explored|Edited|Wrote|Created|Deleted|Ran|Searched|Listed|Updated|Checked|Fetched)\s+\d+\s+(?:files?|commands?|matches?|patterns?|lines?|tools?|tasks?|searches?)\b/i;
  const DIALOG_TOOL_EXPAND_RE = /\(ctrl\+o\s+to\s+expand\)\s*$/i;
  const DIALOG_TOOL_RESULT_RE = /^\s*⎿/;
  const DIALOG_TOOL_GLYPH_RE = /^\s*[●⏺⎿]\s/;
  function isBlockArtLine(l) {
    const t = String(l || "").trim();
    return !!t && BLOCK_ART_ONLY_RE.test(t) && BLOCK_ART_GLYPH_RE.test(t);
  }
  function isDialogToolOutputLine(l) {
    return DIALOG_TOOL_RESULT_RE.test(l) || DIALOG_TOOL_LEAD_RE.test(l) || DIALOG_TOOL_SUMMARY_RE.test(l) || DIALOG_TOOL_EXPAND_RE.test(l);
  }
  function isDialogToolOutputBlock(b) {
    const t = String(b?.text || "").trim();
    if (!t) return false;
    return DIALOG_TOOL_GLYPH_RE.test(t) || isDialogToolOutputLine(t);
  }
  // A dialog reads the same wherever it shows (the live card, the drawer, the to-do queue) and whoever asks: from what
  // the Hub says it asks leave for (call: kind, what) and what each choice does (act, for, what). Only a dialog the Hub
  // could not tell that of shows its terminal's own words.
  function askTitle(call) {
    const what = call.what || "";
    if (call.kind === "session") return tx("task.ask", "为「{what}」开启新会话吗？", { what });
    if (call.reason) return call.reason;
    if (call.kind === "command") return tx("calico.askRunIt", "允许运行这个命令吗？");
    if (call.kind === "tool") return tx("calico.askUse", "允许使用 {what} 吗？", { what });
    if (call.kind === "write") return call.over ? tx("calico.askOverwrite", "允许覆盖 {what} 吗？", { what }) : tx("calico.askCreate", "允许新建 {what} 吗？", { what });
    if (call.kind === "edit") return what ? tx("calico.askEdit", "允许修改 {what} 吗？", { what }) : tx("calico.askEditIt", "允许这样修改文件吗？");
    return tx("calico.askContinue", "要继续吗？");
  }
  function askWants(call) {
    if (call?.kind === "command") return tx("calico.askWantsRun", "等你批准运行命令");
    if (call?.kind === "edit" || call?.kind === "write") return tx("calico.askWantsEdit", "等你批准修改文件");
    return tx("calico.askNeedsConfirm", "需要你确认");
  }
  const ASK_ALWAYS = {
    rule: ["calico.askYesRule", "允许，以后不再询问：{what}"],
    prefix: ["calico.askYesPrefix", "允许，以后不再询问以 {what} 开头的命令"],
    command: ["calico.askYesSession", "允许，本会话不再询问这个命令"],
    files: ["calico.askYesFiles", "允许，以后不再询问这些文件"],
    edits: ["calico.askYesEdits", "允许，本会话之后自动同意修改文件和常用文件命令"],
    auto: ["calico.askYesAuto", "允许，并切换到自动模式，以后由它处理这类确认"],
  };
  function askChoiceSaid(c) {
    if (c.act === "allow") return tx("calico.askYes", "允许");
    if (c.act === "refuse") return tx("calico.askNo", "拒绝");
    if (c.act === "session") return tx("task.start", "开启新会话");
    if (c.act === "here") return tx("task.here", "在此处理");
    const always = c.act === "always" && ASK_ALWAYS[c.for];
    return always ? tx(always[0], always[1], { what: c.what || "" }) : c.label;
  }
  // A dialog's buttons, one row of them; off: shown, not to press. A dialog with no choices takes Enter or Esc.
  // A choice that is an input box (act "type") has no button: askFreeformHTML shows it.
  function askOptsHTML(a, { off = false, more = "", alwaysLast = false } = {}) {
    const choices = a.choices || [], dis = off ? " disabled" : "";
    // Read off the screen, it may not be all of it: it can be refused here, and allowed in its terminal (the Hub's rule too).
    const cut = (c) => (a.call?.cut && c.act !== "refuse" ? ` data-off${off ? "" : " disabled"}` : "");
    const first = Math.max(0, choices.findIndex((c) => c.current && c.act !== "type"));
    const key = (k, label, cls = "is-ghost") => `<button type="button" class="pq-opt ${cls}" data-k="${k}"${dis}${k === "enter" ? cut({}) : ""}>${esc(label)}</button>`;
    const rows = choices.map((c, i) => [c, i]).filter(([c]) => c.act !== "type");
    if (alwaysLast) rows.sort(([a], [b]) => (a.act === "always") - (b.act === "always"));
    const picks = rows.map(([c, i]) => `<button type="button" class="pq-opt${i === first ? " is-primary" : ""}" data-choice="${i}"${alwaysLast && c.act === "always" ? " data-always" : ""}${dis}${cut(c)}><span>${esc(askChoiceSaid(c) || c.text || String(i + 1))}${c.desc ? `<span class="d">${esc(c.desc)}</span>` : ""}</span></button>`).join("");
    const keys = choices.some((c) => c.act === "refuse") ? "" // Esc is that choice
      : choices.length || a.freeform ? key("esc", tx("calico.askEscCancel", "Esc 取消"))
        : key("enter", tx("calico.askConfirm", "确认 ↵"), "is-primary") + key("esc", "Esc");
    return `<div class="pq-opts">${picks}${keys}${more}</div>`;
  }
  // What a dialog says besides the call it asks leave for: that only a part shows, where it runs, its warnings.
  function askCallNotes(call) {
    return [call.cut ? tx("calico.askCut", "这是从终端屏幕读到的，可能不完整，请到终端看全文再批准。") : "", ...String(call.note || "").split("\n")].filter(Boolean);
  }
  // A dialog as a card shows it: its title and the blocks under it. call (askCall) is the command or edit it asks
  // leave for, laid out by the Hub; without one, the dialog's text as its terminal wrapped it.
  function readDialog(text, call) {
    if (call) {
      const blocks = [{ code: true, text: call.detail }, ...askCallNotes(call).map((text) => ({ code: false, text }))];
      if (call.kind === "session" && !call.detail) blocks.shift(); // an offer: its title is all there is
      return { q: askTitle(call), blocks };
    }
    let raw = (text || "").split("\n").map((l) => (isBlockArtLine(l) ? "" : l));
    const ind = (l) => l.match(/^ */)[0].length;
    // If Claude's AskUserQuestion tab bar ("☐ Scope  ✔ Submit") is present,
    // drop everything above it before computing base indentation and title so
    // column-0 prior tool output never forces indented dialog prose into code
    // blocks or hijacks the card headline.
    let tabIdx = -1;
    for (let i = raw.length - 1; i >= 0; i--) {
      if (DIALOG_TAB_LINE_RE.test(raw[i])) {
        tabIdx = i;
        break;
      }
    }
    if (tabIdx >= 0) {
      raw = raw.slice(tabIdx + 1).some((l) => l.trim()) ? raw.slice(tabIdx + 1) : raw.slice(tabIdx);
    } else {
      let lastTool = -1;
      for (let i = raw.length - 1; i >= 0; i--) {
        if (isDialogToolOutputLine(raw[i])) {
          lastTool = i;
          break;
        }
      }
      if (lastTool >= 0) {
        let cut = lastTool + 1;
        if (DIALOG_TOOL_RESULT_RE.test(raw[lastTool])) {
          const resInd = ind(raw[lastTool]);
          while (cut < raw.length && raw[cut].trim() && !/[?？]\s*$/.test(raw[cut]) && ind(raw[cut]) > resInd && raw.slice(cut + 1).some((l) => l.trim())) {
            cut++;
          }
        }
        if (raw.slice(cut).some((l) => l.trim())) {
          raw = raw.slice(cut);
        }
      }
    }
    const filled = raw.filter((l) => l.trim());
    const base = filled.length ? Math.min(...filled.map(ind)) : 0;
    const paras = [];
    let cur = [];
    for (const l of raw) {
      if (l.trim()) cur.push(l);
      else if (cur.length) { paras.push(cur); cur = []; }
    }
    if (cur.length) paras.push(cur);
    // A line that ends mid-word and is followed by a capitalised line is a real
    // line break ("This command requires approval" / "Do you want…"), not a wrap.
    const split = [];
    for (const p of paras) {
      let part = [p[0]];
      for (let k = 1; k < p.length; k++) {
        const prev = p[k - 1].trim(), next = p[k].trim();
        if (ind(p[k]) === ind(p[k - 1]) && /[A-Za-z0-9]$/.test(prev) && /^[A-Z]/.test(next)) { split.push(part); part = []; }
        part.push(p[k]);
      }
      split.push(part);
    }
    let blocks = split.map((p) => {
      const t0 = p[0].trim();
      // Indented deeper than the dialog's text, or a lone path: show as-is.
      if (p.every((l) => ind(l) > base) || (p.length === 1 && /^[~/.][^\s]*$/.test(t0))) {
        const cut = Math.min(...p.map(ind));
        return { code: true, text: p.map((l) => l.slice(cut)).join("\n") };
      }
      let t = "";
      for (const l of p.map((x) => x.trim())) t += !t ? l : (CJK.test(t.slice(-1)) && CJK.test(l[0]) ? "" : " ") + l;
      return { code: false, text: t };
    });
    // Terminal chrome that means nothing in a card.
    // Claude's question box heads itself with tabs ("☐ Color  ✔ Submit").
    blocks = blocks.filter((b) => !/^(←\s*)?[☐☒✔]\s/.test(b.text.trim()));
    blocks = blocks.filter((b, i) => b.code || !(/^tip:/i.test(b.text) ||
      (i === blocks.length - 1 && b.text.split(/\s+/).length <= 3 && !/[.:?？。：]/.test(b.text))));
    // The question is the last sentence ending in "?"; it becomes the title.
    for (let i = blocks.length - 1; i >= 0; i--) {
      const b = blocks[i];
      if (b.code || isDialogToolOutputBlock(b)) continue;
      const ms = [...b.text.matchAll(/[^.!?。！？]*[?？]/g)];
      if (!ms.length) continue;
      const m = ms[ms.length - 1];
      const rest = (b.text.slice(0, m.index) + b.text.slice(m.index + m[0].length)).trim();
      const out = blocks.slice();
      if (rest) out[i] = { code: false, text: rest }; else out.splice(i, 1);
      // "Quick safety check: Is this…" → the label adds nothing to a title.
      const q = m[0].trim().replace(/^[^:：?？]{1,24}[:：]\s*(?=\S)/, "");
      return { q, blocks: out };
    }
    let last = -1;
    for (let i = blocks.length - 1; i >= 0; i--) {
      if (!blocks[i].code && !isDialogToolOutputBlock(blocks[i])) {
        last = i;
        break;
      }
    }
    if (last < 0) return { q: tx("calico.askContinue", "要继续吗？"), blocks };
    return { q: blocks[last].text, blocks: blocks.filter((_, k) => k !== last) };
  }

  // Under the router's dialog, where the Hub says it is its CLI's own sign-in page (sign_in): one that only speaks of
  // signing in has none, nor has another session's, which its button would not start again.
  function loginAuthHintHTML() {
    const sentence = esc(tx("calico.askLoginProxyHint", "该引擎可能未登录。请先登录后重试，或点左上角切换其他引擎。"));
    const retryBtn = `<button type="button" class="ask-login-retry" data-act="login-retry"><svg class="ask-login-retry-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.34-5.66" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round"/><path d="M20 4v4h-4" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/></svg><span class="ask-login-retry-label">${esc(tx("calico.askLoginRetry", "我已登录，重试"))}</span></button>`;
    return `<div class="ask-login-hint" role="note"><svg class="ask-login-ico" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" stroke-width="1.8"/><path d="M12 11v5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/><circle cx="12" cy="7.6" r="1.15" fill="currentColor"/></svg><span class="ask-login-text">${sentence}</span>${retryBtn}</div>`;
  }

  // The text under a card's title. Long code shows its first lines till opened (toggleAskFull).
  function askBodyHTML(blocks) {
    return blocks.map((b) => {
      if (!b.code) return `<p>${esc(b.text)}</p>`;
      const n = b.text.split("\n").length, long = n > 8 || b.text.length > 800;
      if (!long) return `<pre class="ctx-code">${esc(b.text)}</pre>`;
      return `<pre class="ctx-code is-long">${esc(b.text)}</pre>`
        + `<button type="button" class="ask-more" data-ask-full>${esc(n > 8 ? tx("calico.askShowLines", "显示全部 {n} 行", { n }) : tx("calico.askShowAll", "显示全部"))}</button>`
        + `<button type="button" class="ask-less" data-ask-full>${esc(tx("calico.askShowLess", "收起"))}</button>`;
    }).join("");
  }

  // A question that takes several answers, by its words without its ticks, else "": each answer ticked is another showing
  // of it, and one being typed for it stays.
  function askTicks(a) {
    const words = [a?.question, ...(a?.choices || []).map((c) => c.label)].join("\n");
    return /^\[[ ✔]\] /m.test(words) ? words.replace(/[✔☐☒]/g, " ").replace(/\s+/g, " ") : "";
  }
  // Choice i hands in a question that takes several answers while text typed for it was never sent: what to say instead.
  function askUnsent(a, i, text) {
    const c = a?.choices?.[i];
    return text?.trim() && c && askTicks(a) && !/^\[[ ✔]\] /.test(c.label) ? tx("calico.askUnsent", "还有没发送的文字，先发送，或清空后再提交") : "";
  }
  // What an answer being typed in the queue or the sheet is for (globalAskDrafts).
  function askDraftKey(pane, a) {
    return JSON.stringify([pane, find(pane)?.binding || "", askTicks(a) || askShowing(a) || a?.key || a?.id || ""]);
  }
  // Where a dialog takes words: on a request for leave they refuse it and go to the agent; on a question they answer it,
  // or note the option picked (Codex's). inForm: it goes inside a form, which can hold no other.
  function askFreeformHTML(a, { off = false, inForm = false, draft = "" } = {}) {
    const notes = a.choices?.length && !a.choices.some((c) => c.act === "type"), dis = off ? " disabled" : "";
    const ph = esc(a.call ? tx("calico.askRefusePlaceholder", "不同意？写下理由，它会按你说的继续…")
      : notes ? tx("calico.askNotesPlaceholder", "补充说明或自定义回复…") : tx("calico.askAnswerPlaceholder", "输入你的回答…"));
    const tag = inForm ? "div" : "form";
    return `<${tag} class="ask-freeform" data-ask-freeform><input type="text" class="ask-freeform-input"${draft && ` data-draft="${esc(draft)}"`} placeholder="${ph}" aria-label="${ph}" autocomplete="off" enterkeyhint="send"${dis}><button type="${inForm ? "button" : "submit"}" class="ask-freeform-send" data-ask-send${dis}>${esc(tx("calico.askSend", "发送"))}</button></${tag}>`;
  }

  // The live card of a pane's dialog: who asks, what (askBodyHTML), and the answers (askOptsHTML).
  // stop: what it waits for besides you (stopKind), as the live event that brought it says, else (a node's) the state.
  function askHTML(a, who, router = false, stop = "") {
    const { q, blocks } = readDialog(a.question, a.call);
    const body = askBodyHTML(blocks);
    const freeformHTML = a.freeform || !a.call && !a.choices?.length ? askFreeformHTML(a) : "";
    return `<div class="ask" data-ask-id="${esc(a.key || a.id || "")}" data-ask-interaction="${esc(a.interaction?.id || "")}" data-ask-ticks="${esc(askTicks(a))}">
      <div class="ask-head"><span class="dot blocked${stop ? ` is-${esc(stop)}` : ""}"></span><span class="who">${esc(who)}</span><span class="ask-wants">${esc(stopKindLabel(stop) || askWants(a.call))}</span><span class="ask-sum">${esc(q)}</span><span class="spacer"></span>
      ${a.screen ? `<button type="button" data-raw>${esc(showRaw ? tx("calico.askHideTerm", "收起终端") : tx("calico.askViewTerm", "查看终端"))}</button>` : ""}<button type="button" class="ask-fold" data-ask-fold aria-expanded="true" title="${esc(tx("calico.askFoldTip", "只折叠这张卡片，不会作答"))}">${esc(tx("calico.askFold", "折叠"))}</button></div>
      <div class="ask-q"><div class="q">${esc(q)}</div>${body ? `<div class="ctx">${body}</div>` : ""}</div>
      ${showRaw && a.screen ? `<pre class="ask-raw">${esc(a.screen)}</pre>` : ""}
      ${askOptsHTML({ ...a, freeform: !!freeformHTML })}
      ${freeformHTML}
      ${router && a.sign_in ? loginAuthHintHTML() : ""}
    </div>`;
  }

  // A typed answer goes through the Hub like a choice: it names the dialog and the showing the card shows
  // (data-ask-id, data-ask-interaction), so it lands on that one only, once. A card from an older node has no
  // dialog id and types the text into its pane (cmd: the pane's session target). approve: whether this view
  // answers dialogs at all. The text stays in the input until the answer is taken.
  function submitAskFreeform(form, paneId, liveBox, cmd, approve) {
    if (!form || !paneId) return;
    const ask = form.closest?.(".ask");
    if (ask?.dataset.busy) return;
    if (!approve) {
      toast(tx("ext.cantSendHere", "这里没法发消息，去电脑上回答"), "attn");
      return;
    }
    const input = form.querySelector?.(".ask-freeform-input");
    const text = input ? String(input.value || "").trim() : "";
    if (!text) {
      input?.focus?.({ preventScroll: true });
      return;
    }
    const sendBtn = form.querySelector?.(".ask-freeform-send");
    if (ask) {
      ask.dataset.busy = "1";
      ask.style.opacity = ".5";
    }
    if (input) input.disabled = true;
    if (sendBtn) sendBtn.disabled = true;
    const id = ask?.dataset.askId || "", it = ask?.dataset.askInteraction || "";
    // The card has moved on to another request: this reply is not for what it shows now.
    const stale = () => (ask?.dataset.askId || "") !== id || (ask?.dataset.askInteraction || "") !== it;
    const sent = id
      ? answerAsk(paneId, { id, ...(it && { interaction: { id: it } }) }, { text })
      : sessionCommand(cmd, "text", { text, enter: true });
    return sent
      .then(() => {
        if (stale()) return;
        if (input) input.value = "";
        setTimeout(() => { if (liveBox && !stale()) liveBox._html = ""; }, 600);
      })
      .catch((err) => {
        if (stale()) return;
        if (ask) {
          delete ask.dataset.busy;
          ask.style.opacity = "";
        }
        if (input) {
          input.disabled = false;
          input.focus?.({ preventScroll: true });
        }
        if (sendBtn) sendBtn.disabled = false;
        toast(askAnswerError(err) || String(err), "attn");
      });
  }

  // A card's answer p came back: one that did nothing leaves the card open to another, if it still shows that request.
  function askSettled(p, ask, redraw) {
    const { askId, askInteraction } = ask.dataset;
    Promise.resolve(p).then((took) => {
      if (took !== false || ask.dataset.askId !== askId || ask.dataset.askInteraction !== askInteraction) return;
      delete ask.dataset.busy;
      ask.style.opacity = "";
    }).finally(() => setTimeout(redraw, 600));
  }
  $("#live").addEventListener("mousedown", (e) => { if (e.target.closest(".ask button")) e.preventDefault(); });
  $("#live").addEventListener("keydown", (e) => {
    if (e.key === "Enter" && (e.isComposing || e.keyCode === 229) && e.target?.closest?.(".ask-freeform-input")) {
      e.preventDefault();
    }
  });
  $("#live").addEventListener("submit", (e) => {
    const form = e.target?.closest?.(".ask-freeform");
    if (!form || !current) return;
    e.preventDefault();
    const v = find(current);
    submitAskFreeform(form, current, $("#live"), paneCmd(v), actsOf(v).approve);
  });
  $("#live").addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (!b || !current) return;
    if (b.hasAttribute("data-ask-fold")) { toggleAskFold(b, $("#thread")); return; }
    if (b.hasAttribute("data-ask-full")) { toggleAskFull(b, $("#thread")); return; }
    if (b.hasAttribute("data-raw")) { showRaw = !showRaw; if (lastLive) drawLive(lastLive); return; }
    if (!actsOf(find(current)).approve) return; // choices and keys: only where its pane takes dialog answers
    const ask = b.closest(".ask");
    if (ask?.dataset.busy) return;
    const id = ask?.dataset.askId, it = ask?.dataset.askInteraction || "";
    let p;
    if (b.dataset.choice != null) {
      const unsent = askUnsent(lastLive?.approval, +b.dataset.choice, ask?.querySelector(".ask-freeform-input")?.value);
      if (unsent) { toast(unsent, "attn"); return; }
      p = answerLiveChoice(current, lastLive?.approval, +b.dataset.choice, sendToPane, id, it);
      if (!p) return;
    } else if (b.dataset.k) {
      p = answerLiveKey(current, b.dataset.k, sendToPane, id, it);
    } else return;
    if (ask) {
      ask.dataset.busy = "1";
      ask.style.opacity = ".5";
      askSettled(p, ask, () => { $("#live")._html = ""; });
    }
  });

  $("#kbd-toggle").addEventListener("click", () => {
    const on = $("#keys").classList.toggle("open");
    $("#kbd-toggle").classList.toggle("on", on);
  });

  // What a path's names are made of. Prose may follow a file's name with no space (/tmp/a.png和/tmp/b.png), so no Chinese
  // goes on right after an extension.
  const PATH_CH = String.raw`(?:[\w.\-+@%~]|(?<!\.[A-Za-z0-9]{1,8})[\u4e00-\u9fff])`;
  // Escaped file path token (~/... or /... with extension).
  const FILE_RE = new RegExp(String.raw`(^|[\s\x60(（：，、；>;])((?:~|\/)(?:${PATH_CH}|\/)*\/${PATH_CH}+\.[A-Za-z0-9]{1,8})(?![\w\/])`, "g");
  const NON_LINK_LOCAL_EXT_RE = /\.(?:plist|service|socket|timer|target|mount|path|slice|scope|sock|pid|lock|lck|dylib|so|dll|exe|dmg|pkg|deb|rpm|app|bin|o|a|class|pyc|pyo|wasm|mobileconfig|provisionprofile|xcodeproj|xcworkspace|pbxproj|icns|ttf|otf|woff2?|eot|pem|key|crt|cer|der|p12|pfx|keystore|jks|sqlite|sqlite3|db|db-shm|db-wal|swp|swo|bak|tmp)$/i;
  const NON_URL_HOST_EXT_RE = /\.(?:plist|service|socket|timer|target|mount|slice|scope|sock|pid|lock|lck|dylib|dll|exe|dmg|pkg|deb|rpm|bin|pyc|pyo|wasm|mobileconfig|xcodeproj|xcworkspace|pbxproj|icns|ttf|otf|woff2?|eot|pem|crt|cer|der|p12|pfx|keystore|jks|sqlite|sqlite3|swp|swo|bak|tmp|jsonl|yaml|yml|toml|conf|cfg|ini|env|txt|pdf|docx?|xlsx?|pptx?|csv|tsv|xml|html?|css|scss|less|tsx|jsx|mjs|cjs|cpp|hpp|java|swift|kt|vue|svelte|diff|patch|log|png|jpe?g|gif|webp|svg|bmp|ico|mp4|webm|m4v|tar|gz|tgz|bz2|xz|7z|rar)$/i;
  function isNonLinkLocalPath(rawPath) {
    const p = String(rawPath || "").trim();
    return !!p && NON_LINK_LOCAL_EXT_RE.test(p);
  }
  function isNonUrlLocalHost(hostname) {
    const h = String(hostname || "").trim().replace(/\.+$/, "");
    return !!h && NON_URL_HOST_EXT_RE.test(h);
  }

