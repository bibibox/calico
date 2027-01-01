  // ───────────────────────────── one agent: thread render & patch
  const SUBAGENT_TOOL_RE = /^(?:invoke_subagent|agent|task|spawn_agent)$/i;
  const SUBAGENT_ID_RE = /"(?:conversationId|agentId|conversation_id|agent_id)"\s*:\s*"([^"]+)"/;
  const LONG_TOOL_KEY_RE = /^(?:prompt|message|brief|systemprompt|system_prompt|description|content|replacement|target|script|text|body)$/i;

  function unwrapToolVal(v) {
    if (typeof v !== "string") return v;
    const s = v.trim();
    if (s.length >= 2 && ((s[0] === '"' && s[s.length - 1] === '"') || (s[0] === "{" && s[s.length - 1] === "}") || (s[0] === "[" && s[s.length - 1] === "]"))) {
      try { return JSON.parse(s); } catch {}
    }
    return v;
  }
  function parseToolJSON(raw) {
    if (typeof raw !== "string") return null;
    const s = raw.trim();
    if (!s.startsWith("{") || !s.endsWith("}")) return null;
    try {
      const obj = JSON.parse(s);
      if (!obj || typeof obj !== "object" || Array.isArray(obj)) return null;
      const out = {};
      for (const [k, v] of Object.entries(obj)) out[k] = unwrapToolVal(v);
      return out;
    } catch { return null; }
  }
  function toolArg(obj, keys) {
    for (const k of keys) if (k in obj && obj[k] != null) return obj[k];
    for (const k of keys) {
      const lk = k.toLowerCase();
      for (const [mk, mv] of Object.entries(obj)) if (mk.toLowerCase() === lk && mv != null) return mv;
    }
    return null;
  }
  function toolScalar(v) {
    if (v == null) return "";
    if (typeof v === "string") return v.trim();
    if (typeof v === "number" || typeof v === "boolean") return String(v);
    if (Array.isArray(v)) return v.map(toolScalar).filter(Boolean).join(", ");
    return "";
  }
  function firstToolLine(s) {
    for (const raw of String(s || "").replace(/\r\n/g, "\n").split("\n")) {
      const l = raw.trim().replace(/^[#>*•\-]+\s*/, "").replace(/\s+/g, " ").trim();
      if (l) return l;
    }
    return "";
  }
  function shortToolRef(s) {
    const t = String(s || "").trim();
    return UUID_FULL_RE.test(t) ? t.slice(0, 8) : t;
  }
  function formatToolParams(obj) {
    const keys = Object.keys(obj).filter((k) => k.toLowerCase() !== "toolsummary").sort((a, b) => {
      const la = LONG_TOOL_KEY_RE.test(a), lb = LONG_TOOL_KEY_RE.test(b);
      return la !== lb ? (la ? 1 : -1) : a.toLowerCase().localeCompare(b.toLowerCase());
    });
    const parts = [];
    for (const k of keys) {
      const v = obj[k];
      if (v == null) continue;
      let text = "", multi = false;
      if (typeof v === "string") {
        text = v.trim();
        multi = text.includes("\n") || text.length > 100;
      } else if (typeof v === "number" || typeof v === "boolean") {
        text = String(v);
      } else {
        try { text = JSON.stringify(v, null, 2); multi = text.includes("\n"); } catch {}
      }
      if (!text) continue;
      parts.push(multi ? `${parts.length ? "\n" : ""}${k}:\n${text}` : `${k}: ${text}`);
    }
    return parts.join("\n");
  }
  function summarizeToolObj(name, obj) {
    const low = String(name || "").toLowerCase();
    const str = (...ks) => toolScalar(toolArg(obj, ks));
    if (low === "generate_image") {
      const img = str("ImageName", "image_name", "name");
      const ratio = str("AspectRatio", "aspect_ratio");
      const pr = firstToolLine(str("Prompt", "prompt"));
      const head = img && ratio ? `${img} (${ratio})` : (img || ratio);
      return [head, pr].filter(Boolean).join(" · ");
    }
    if (low === "send_message") {
      const rcpt = shortToolRef(str("Recipient", "recipient", "to", "target"));
      const body = firstToolLine(str("Message", "message", "content", "text"));
      return [rcpt ? `→ ${rcpt}` : "", body].filter(Boolean).join(" · ");
    }
    for (const k of ["command", "cmd", "CommandLine", "file_path", "path", "Path", "AbsolutePath", "TargetFile", "pattern", "query", "url", "toolSummary", "description", "title", "summary", "message", "prompt", "brief", "text", "task", "action", "name"]) {
      const v = firstToolLine(str(k));
      if (v) return v;
    }
    const pairs = [];
    for (const [k, v] of Object.entries(obj)) {
      if (k.toLowerCase() === "toolsummary") continue;
      const sv = shortToolRef(firstToolLine(toolScalar(v)));
      if (!sv) continue;
      pairs.push(`${k}: ${sv.length > 60 ? sv.slice(0, 60) + " …" : sv}`);
      if (pairs.length >= 3) break;
    }
    return pairs.join(" · ");
  }
  function extractSubagentId(text) {
    const m = SUBAGENT_ID_RE.exec(String(text || ""));
    return m ? m[1] : "";
  }
  // A Codex v2 Fernet token, whole or clipped (" …"), is no text to show.
  const unsealed = (s) => (/^gAAAAA[\w-]*=*(?:\s*…)?$/.test(String(s || "").trim()) ? "" : String(s || "").trim());
  function normalizeToolView(t) {
    const name = String(t.name || "");
    const rawIn = String(t.input || "");
    const out = String(t.output || "");
    let sub = t.subagent || null;
    let summary = rawIn;
    let detail = String(t.detail || "");
    if (!sub) {
      const parsed = parseToolJSON(rawIn);
      if (parsed) {
        const isSwarmAdd = /^swarm$/i.test(name) && /^add$/i.test(toolScalar(toolArg(parsed, ["action"])));
        if (SUBAGENT_TOOL_RE.test(name) || isSwarmAdd) {
          const model = toolScalar(toolArg(parsed, ["Model", "model"]));
          sub = {
            type: isSwarmAdd ? "swarm" : toolScalar(toolArg(parsed, ["TypeName", "type_name", "subagent_type", "agent_type", "type"])),
            role: toolScalar(toolArg(parsed, ["task_name", "Role", "role", "description", "nickname", "name"])),
            prompt: toolScalar(toolArg(parsed, ["Prompt", "prompt", "brief", "message"])),
            model: /^inherit$/i.test(model) ? "" : model,
          };
          summary = firstToolLine(sub.prompt) || [sub.role, sub.type].filter(Boolean).join(" · ");
        } else {
          summary = summarizeToolObj(name, parsed) || rawIn;
          if (!detail) detail = formatToolParams(parsed);
        }
      } else if (SUBAGENT_TOOL_RE.test(name)) {
        // Cut short (no JSON): its task's name where it says one, never the rest (Codex's brief is encrypted).
        sub = { type: "", role: rawIn.match(/"task_name"\s*:\s*"([^"]+)"/)?.[1] || "", prompt: "" };
        if (/^spawn_agent$/i.test(name)) summary = "";
      }
    }
    if (sub) {
      const role = String(sub.role || "").trim();
      const type = String(sub.type || "").trim();
      const title = role || type || name || "subagent";
      const typeTag = type && type !== title ? type : "";
      const rawModelTag = sub.model && !/^inherit$/i.test(sub.model) ? String(sub.model).trim() : "";
      const modelTag = modelNameOf(rawModelTag);
      const prompt = unsealed(sub.prompt); // Codex v2 hands a brief over encrypted, raw or as an older hub built it
      let brief = firstToolLine(unsealed(summary) || prompt);
      if (brief === title) brief = "";
      const subId = String(sub.id || "").trim() || extractSubagentId(out);
      return { isSubagent: true, title, typeTag, modelTag, rawModelTag, brief, prompt, output: out, subId, error: !!t.error };
    }
    return { isSubagent: false, name, summary, detail, output: out, error: !!t.error };
  }
  function renderToolItem(t, k, open) {
    const v = normalizeToolView(t);
    const pending = !v.output || (v.isSubagent && t.status === "running"); // a background sub-agent runs past its launch
    const cls = v.error ? "err" : (pending ? "pending" : "");
    const isOpen = open.has(String(k));
    if (v.isSubagent) {
      const hasBody = !!(v.prompt || v.output);
      const stateLabel = v.error ? tx("detail.toolError", "出错") : (pending ? tx("st.unknown", "运行中") : "");
      const body = hasBody
        ? `<div class="sub-body">`
          + (v.prompt ? `<div class="tool-sec"><div class="tool-sec-h"><span>${esc(tx("detail.toolPrompt", "任务指令"))}</span></div><pre class="tool-pre sub-prompt">${esc(v.prompt)}</pre></div>` : "")
      + (v.output ? `<div class="tool-sec"><div class="tool-sec-h"><span>${esc(tx("detail.toolResult", "返回结果"))}</span>${v.subId ? `<span class="tool-sec-meta">${esc(v.subId.slice(0, 8))}</span>` : ""}</div><pre class="tool-pre">${esc(v.output)}</pre></div>` : "")
          + `</div>`
        : "";
      return `<details class="tool subagent ${cls}${hasBody ? " has-body" : ""}" data-i="${k}"${isOpen ? " open" : ""}>`
        + `<summary class="sub-sum">`
        + `<span class="sub-head"><span class="sub-dot" aria-hidden="true"></span><span class="sub-role">${esc(v.title)}</span>`
        + (v.typeTag ? `<span class="sub-tag">${esc(v.typeTag)}</span>` : "")
        + (v.modelTag ? `<span class="sub-meta"${v.rawModelTag && v.rawModelTag !== v.modelTag ? ` title="${esc(v.rawModelTag)}"` : ""}>${esc(v.modelTag)}</span>` : "")
        + (stateLabel ? `<span class="sub-state">${esc(stateLabel)}</span>` : "")
        + `</span>`
        + (v.brief ? `<span class="sub-brief">${esc(v.brief)}</span>` : "")
        + `</summary>${body}</details>`;
    }
    const hasBody = !!(v.detail || v.output);
    let body = "";
    if (v.detail) {
      body = `<div class="tool-detail">`
        + `<div class="tool-sec"><div class="tool-sec-h"><span>${esc(tx("detail.toolArgs", "参数"))}</span></div><pre class="tool-pre">${esc(v.detail)}</pre></div>`
      + (v.output ? `<div class="tool-sec"><div class="tool-sec-h"><span>${esc(tx("detail.toolOutput", "输出"))}</span></div><pre class="tool-pre">${esc(v.output)}</pre></div>` : "")
        + `</div>`;
    } else if (v.output) {
      body = `<pre>${esc(v.output)}</pre>`;
    }
    return `<details class="tool ${cls}${hasBody ? " has-body" : ""}" data-i="${k}"${isOpen ? " open" : ""}>`
      + `<summary><span class="tname">${esc(v.name)}</span><span class="targ">${esc(v.summary)}</span></summary>`
      + body + `</details>`;
  }

  const WORKER_EVENT_WRAP_RE = /^\[calico\]\s+\d+\s+new\s+events?(?:\s*\([^)]*\))?\s*\n+/i;
  const WORKER_TRIGGER_HEAD_RE = /^#(t\d+)\s*·\s*([^\n]+)\n/;
  const WORKER_FOLLOW_WRAP_RE = /^\[calico\]\s+(?:Follow-up for this task|\d+\s+follow-ups for this task\s*\([^)]*\))\s*\n+/i;
  const WORKER_FOLLOW_HEAD_RE = /^#(t\d+)\s*·\s*(\d{1,2}:\d{2})\s*\n/;
  const WORKER_FOLLOW_SECTION_RE = /\n*#(t\d+)\s*·\s*\d{1,2}:\d{2}\s*\n/g;
  const WORKER_FOLLOW_WRAP_NEW_RE = /^Follow-up\s+\(ref\s+#(t\d+)\)\s*:\s*\n+/i;
  const WORKER_FOLLOW_BATCH_NEW_RE = /^Follow-ups\s+\(\d+\)\s*:\s*\n+/i;
  const WORKER_FOLLOW_REF_HEAD_RE = /^Ref\s+#(t\d+)\s*:\s*\n/i;
  const WORKER_FOLLOW_REF_SEC_RE = /\n*Ref\s+#(t\d+)\s*:\s*\n/gi;
  const WORKER_BRIEF_HEAD_RE = /^You are worker "([^"]+)", managed by Calico \([^)]+\)\.\s*Your task:\s*\n*/i;
  const WORKER_BRIEF_FOOT_RE = /\n+How this works:\s*\n[\s\S]*Calico relays between you and the human[\s\S]*$/i;
  const WORKER_BRIEF_FOOT_NEW_RE = /\n+Local collaboration notes for worker\s+"([^"]+)"\s*\(thread\s+[^)]+\)\s*:\s*\n[\s\S]*?(?=\n*(?:#t\d+\s*·\s*\d{1,2}:\d{2}|Ref\s+#t\d+:)\s*\n|$)/i;
  const WORKER_SPILLED_TAIL_RE = /(?:\s*(?:…|\.\.\.)\s*)?\[spilled;\s*run\s+`?(?:[^\s`]*\/)?calico\s+show\s+([a-z0-9_-]+)`?\]\s*$/i;
  const WORKER_MD_SIGNAL_RE = /(?:^|\n)\s*(?:#{1,4}\s|[-*+]\s|\d+\.\s|>\s|```)|`[^`\n]+`|\*\*[^*\n]+\*\*|\[[^\]]+\]\(https?:\/\//m;

  function isExplicitTaskBriefText(raw) {
    let body = String(raw || "").replace(/\r\n/g, "\n").trim();
    if (!body) return false;
    if (WORKER_FOLLOW_WRAP_RE.test(body) || WORKER_FOLLOW_WRAP_NEW_RE.test(body) || WORKER_FOLLOW_BATCH_NEW_RE.test(body)) {
      return false;
    }
    if (WORKER_EVENT_WRAP_RE.test(body)) {
      body = body.replace(WORKER_EVENT_WRAP_RE, "").trimStart();
      const headM = WORKER_TRIGGER_HEAD_RE.exec(body);
      if (headM) body = body.slice(headM[0].length);
      body = body.replace(/^  /gm, "").trim();
    }
    return WORKER_BRIEF_HEAD_RE.test(body) || WORKER_BRIEF_FOOT_NEW_RE.test(body);
  }

  function cleanSpilledMarkdownTail(src) {
    let s = String(src || "").replace(/(?:\s*(?:…|\.\.\.))+$/, "").trimEnd();
    if (!s) return "";
    const lines = s.split("\n");
    let last = lines[lines.length - 1];
    // Close an unmatched inline backtick or strip an unmatched opening bold marker caused by mid-token spill slicing.
    const ticks = (last.match(/(?<!\\)`/g) || []).length;
    if (ticks % 2 === 1) {
      const idx = last.lastIndexOf("`");
      last = idx === last.length - 1 ? last.slice(0, idx).trimEnd() : (last + "`");
    }
    const bolds = (last.match(/(?<!\\)\*\*/g) || []).length;
    if (bolds % 2 === 1) {
      const idx = last.lastIndexOf("**");
      last = last.slice(0, idx) + last.slice(idx + 2);
    }
    lines[lines.length - 1] = last.trimEnd();
    s = lines.join("\n").trimEnd();
    return s ? (s.endsWith("…") ? s : s + "…") : "";
  }

  function parseWorkerPromptEnvelope(raw, opts = {}) {
    let body = String(raw || "").replace(/\r\n/g, "\n").trim();
    let isEventEnvelope = false;
    let isTaskBrief = false;
    let isWorkerFollow = false;
    let triggerId = "";
    let time = "";
    let spilled = false;
    let spilledId = "";
    let restoredFull = false;

    if (WORKER_EVENT_WRAP_RE.test(body)) {
      isEventEnvelope = true;
      body = body.replace(WORKER_EVENT_WRAP_RE, "").trimStart();
      const headM = WORKER_TRIGGER_HEAD_RE.exec(body);
      if (headM) {
        triggerId = headM[1] || "";
        const timeM = headM[2].match(/\b(\d{1,2}:\d{2})\b(?:\s*$)/);
        if (timeM) time = timeM[1];
        body = body.slice(headM[0].length);
      }
      body = body.replace(/^  /gm, "").trim();
    }

    if (WORKER_FOLLOW_WRAP_RE.test(body)) {
      isWorkerFollow = true;
      isEventEnvelope = true;
      body = body.replace(WORKER_FOLLOW_WRAP_RE, "").trimStart();
      const headM = WORKER_FOLLOW_HEAD_RE.exec(body);
      if (headM) {
        triggerId = headM[1] || "";
        time = headM[2] || "";
        body = body.slice(headM[0].length).trim();
      }
    } else if (WORKER_FOLLOW_WRAP_NEW_RE.test(body)) {
      isWorkerFollow = true;
      isEventEnvelope = true;
      const m = WORKER_FOLLOW_WRAP_NEW_RE.exec(body);
      if (m) {
        triggerId = m[1] || "";
        body = body.slice(m[0].length).trim();
      }
    } else if (WORKER_FOLLOW_BATCH_NEW_RE.test(body)) {
      isWorkerFollow = true;
      isEventEnvelope = true;
      body = body.replace(WORKER_FOLLOW_BATCH_NEW_RE, "").trimStart();
      const headM = WORKER_FOLLOW_REF_HEAD_RE.exec(body);
      if (headM) {
        triggerId = headM[1] || "";
        body = body.slice(headM[0].length).trim();
      }
    }

    if (WORKER_BRIEF_HEAD_RE.test(body)) {
      isTaskBrief = true;
      body = body.replace(WORKER_BRIEF_HEAD_RE, "").trim();
      body = body.replace(WORKER_BRIEF_FOOT_RE, "").trim();
    }

    const newFootM = WORKER_BRIEF_FOOT_NEW_RE.exec(body);
    if (newFootM) {
      isTaskBrief = true;
      body = body.slice(0, newFootM.index).trim();
    }

    if (isWorkerFollow) {
      body = body.replace(WORKER_FOLLOW_SECTION_RE, "\n\n").replace(WORKER_FOLLOW_REF_SEC_RE, "\n\n").replace(/\n{3,}/g, "\n\n").trim();
    }

    const spillM = WORKER_SPILLED_TAIL_RE.exec(body);
    if (spillM) {
      spilled = true;
      spilledId = spillM[1] || "";
      body = body.slice(0, spillM.index).trimEnd();
    }

    const fullTask = String(opts?.fullTask || "").replace(/\r\n/g, "\n").trim();
    if (isTaskBrief && spilled && fullTask) {
      const headA = body.replace(/\s+/g, "").slice(0, 32);
      const headB = fullTask.replace(/\s+/g, "").slice(0, 32);
      if (fullTask.length > body.length && (!headA || headB.startsWith(headA.slice(0, 16)))) {
        body = fullTask;
        spilled = false;
        restoredFull = true;
      }
    }

    if (spilled) {
      body = cleanSpilledMarkdownTail(body);
    }

    if (opts?.forceTaskBrief && body) {
      isTaskBrief = true;
    }

    const isDispatched = isEventEnvelope || isTaskBrief || spilled || restoredFull;
    const useMarkdown = isDispatched || WORKER_MD_SIGNAL_RE.test(body);
    return { body, isDispatched, isTaskBrief, triggerId, time, spilled, spilledId, restoredFull, useMarkdown };
  }

  function renderWorkerUserBubble(parts, el, idx, isFirstUser, fullTask, opts = null) {
    const bodyRaw = parts.bodyRaw || "";
    const env = parseWorkerPromptEnvelope(bodyRaw, { fullTask: isFirstUser ? fullTask : "", forceTaskBrief: !!opts?.forceTaskBrief });
    const promptKey = `${opts?.turnId || idx}:${tlHash32(bodyRaw)}`;
    const bodyId = `wd-pb-${el.id || "th"}-${promptKey}`;
    const isInitialTask = !!(isFirstUser && (el?.id === "wd-thread" || env.isTaskBrief || opts?.forceTaskBrief));
    const isDispatchedFollowup = !!(!isFirstUser && env.isDispatched);
    const shouldFoldDispatch = !!((isInitialTask || isDispatchedFollowup) && (env.body || parts.textHtml));
    if (shouldFoldDispatch) {
      const renderedHtml = env.body ? (env.useMarkdown || WORKER_MD_SIGNAL_RE.test(env.body) ? md(env.body) : linkUserFiles(esc(env.body))) : parts.textHtml;
      const kickerLabel = isInitialTask
        ? tx("worker.taskBgLabel", "任务背景")
        : tx("worker.followupLabel", "追发指令");
      const expandAria = isInitialTask
        ? tx("worker.taskBgExpandAria", "展开或收起初始任务背景")
        : tx("worker.followupExpandAria", "展开或收起追发指令");
      const preview = extractCleanIntent(env.body || bodyRaw) || firstCleanThreadLine(env.body || bodyRaw) || kickerLabel;
      const manualBrief = isInitialTask ? (el?._taskBriefManualState || null) : null;
      const hasManualKey = !!el?._expandedPromptKeys?.has?.(promptKey);
      const autoStartupOpen = !!(isInitialTask && opts?.startupAutoExpand && manualBrief == null && !hasManualKey);
      const expanded = manualBrief === "expanded"
        ? true
        : manualBrief === "collapsed"
          ? false
          : (hasManualKey || autoStartupOpen);
      const timeHtml = (!isInitialTask && env.time)
        ? `<span class="wd-tf-sep" aria-hidden="true">·</span><span class="wd-tf-time">${esc(env.time)}</span>`
        : "";
      return `<div class="msg user is-md is-task-fold${isDispatchedFollowup ? " is-followup" : ""}${expanded ? " is-expanded" : ""}${autoStartupOpen ? " is-startup-open" : ""}" data-prompt-key="${esc(promptKey)}"${isInitialTask ? ' data-initial-task="1"' : ""}>`
        + `<button type="button" class="wd-task-fold-head" aria-expanded="${expanded ? "true" : "false"}" aria-controls="${esc(bodyId)}" aria-label="${esc(expandAria)}">`
        + `<span class="wd-dp-bar" aria-hidden="true"></span>`
        + `<span class="wd-tf-kicker">${esc(kickerLabel)}</span>`
        + timeHtml
        + `<span class="wd-tf-sep" aria-hidden="true">·</span>`
        + `<span class="wd-tf-preview">${esc(preview)}</span>`
        + (env.spilled && !env.restoredFull ? `<span class="wd-tf-trunc">${esc(tx("worker.promptTruncated", "仅显示前段"))}</span>` : "")
        + tlChevronSvg()
        + `</button>`
        + `<div class="wd-task-fold-shell" id="${esc(bodyId)}"><div class="wd-task-fold-clip"><div class="wd-task-fold-body">${renderedHtml}</div></div></div>`
        + `</div>`;
    }
    const html = env.useMarkdown ? md(env.body) : parts.textHtml;
    if (el.id === "wd-thread") return `<div class="msg user${env.useMarkdown ? " is-md" : ""}">${html}</div>`;
    const open = el._expandedPromptKeys?.has(promptKey);
    return `<div class="msg user${env.useMarkdown ? " is-md" : ""}${open ? " is-expanded" : ""}" data-prompt-key="${esc(promptKey)}"><div class="wd-prompt-clip"><div class="wd-prompt-body" id="${esc(bodyId)}">${html}</div></div></div>`;
  }

  // Measure the natural body, never the clipped box. Width, text size and Markdown
  // all change how much room a question needs. Short messages get no control.
  function foldPrompt(body, { width, height }) {
    if (!body.isConnected || !width) return;
    const msg = body.parentElement.parentElement;
    const tall = height > 12 * parseFloat(getComputedStyle(body).lineHeight) + 0.5;
    if (tall === msg.classList.contains("is-collapsible")) return;
    msg.classList.toggle("is-collapsible", tall);
    if (!tall) { msg.querySelector(".wd-prompt-toggle")?.remove(); return; }
    msg.insertAdjacentHTML("beforeend", `<button type="button" class="wd-prompt-toggle" aria-expanded="${msg.classList.contains("is-expanded")}" aria-controls="${esc(body.id)}"><span class="wd-pt-more">${esc(tx("worker.promptExpand", "展开全文"))}</span><span class="wd-pt-less">${esc(tx("worker.promptCollapse", "收起"))}</span><svg viewBox="0 0 16 16" aria-hidden="true"><path d="M4.25 6.25L8 10l3.75-3.75"/></svg></button>`);
  }
  const promptSizes = typeof ResizeObserver === "function" && new ResizeObserver((entries) => {
    for (const { target, contentRect } of entries) foldPrompt(target, contentRect);
  });

  function cancelBriefAutoCollapse(el) {
    if (!el) return;
    if (el._briefCollapseRaf1 && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(el._briefCollapseRaf1);
    }
    if (el._briefCollapseRaf2 && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(el._briefCollapseRaf2);
    }
    clearTimeout(el._briefCapTimer);
    el._briefCollapseRaf1 = 0;
    el._briefCollapseRaf2 = 0;
    el._briefCapTimer = 0;
  }

  function clearStartupCapAfterCollapse(el, foldEl) {
    if (!foldEl?.classList?.contains?.("is-startup-open")) return;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced) {
      foldEl.classList.remove("is-startup-open");
      return;
    }
    if (el) clearTimeout(el._briefCapTimer);
    const timer = setTimeout(() => {
      if (el) el._briefCapTimer = 0;
      if (!foldEl.classList.contains("is-expanded")) {
        foldEl.classList.remove("is-startup-open");
      }
    }, 240);
    if (el) el._briefCapTimer = timer;
  }

  function scheduleStartupBriefAutoCollapse(el) {
    if (!el || el._taskBriefManualState != null) return;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced || typeof requestAnimationFrame !== "function") return;
    const foldEl = el.querySelector?.('.msg.user.is-task-fold[data-initial-task="1"]');
    if (!foldEl || !foldEl.classList?.contains?.("is-task-fold") || foldEl.classList.contains("is-expanded")) return;
    const headBtn = foldEl.querySelector?.(".wd-task-fold-head");
    cancelBriefAutoCollapse(el);
    foldEl.classList.add("is-expanded", "is-startup-open");
    syncStartupBriefVH(foldEl);
    if (headBtn) headBtn.setAttribute("aria-expanded", "true");
    el._briefCollapseRaf1 = requestAnimationFrame(() => {
      el._briefCollapseRaf1 = 0;
      if (el._taskBriefManualState != null || !foldEl.isConnected) return;
      el._briefCollapseRaf2 = requestAnimationFrame(() => {
        el._briefCollapseRaf2 = 0;
        if (el._taskBriefManualState != null || !foldEl.isConnected) return;
        foldEl.classList.remove("is-expanded");
        if (headBtn) headBtn.setAttribute("aria-expanded", "false");
        clearStartupCapAfterCollapse(el, foldEl);
      });
    });
  }

  function hasTurnRealProgress(groups) {
    if (!Array.isArray(groups) || !groups.length) return false;
    if (groups.length > 1) return true;
    const g0 = groups[0];
    if (!g0) return false;
    return (Array.isArray(g0.segments) && g0.segments.length > 0) || !!g0.wrap || !g0.user?.isFirstUser;
  }

  function shouldAutoExpandStartupBrief(el, ctx = null) {
    if (!el || el._taskBriefManualState != null) return false;
    if (el._hadRealProgress) return false;
    const c = ctx || (el.id === "wd-thread" ? resolveWorkerContext() : null);
    if (c) {
      const w = c.supW;
      const pane = c.liveAgent || (!c.past ? c.livePane : null);
      if (w?.ended || w?.last_report || c.past) return false;
      const st = resolveEffectiveWorkerStatus(w, pane);
      if (st === "done" || st === "idle" || st === "gone" || st === "error" || st === "failed") return false;
      if (st !== "starting") {
        const createdMs = parseCreatedMs(w?.created_at || pane?.created_at || pane?.started);
        if (createdMs > 0 && (Date.now() - createdMs) >= 45000) return false;
      }
    } else if (el.id === "thread" && current) {
      const curAgent = find(current);
      const curW = findWorkerForPane(current, curAgent);
      if (curW?.ended || curW?.last_report) return false;
      const st = resolveEffectiveWorkerStatus(curW, curAgent);
      if (st === "done" || st === "idle" || st === "gone" || st === "error" || st === "failed") return false;
      if (st !== "starting") {
        const createdMs = parseCreatedMs(curW?.created_at || curAgent?.created_at || curAgent?.started);
        if (createdMs > 0 && (Date.now() - createdMs) >= 45000) return false;
      }
    }
    return true;
  }

  function renderStartupRailHtml(label, opts = null) {
    const soloCls = opts?.solo ? " is-solo" : "";
    const segAttr = opts?.segKey ? ` data-seg-key="${esc(opts.segKey)}"` : "";
    const actHtml = opts?.actionHtml || "";
    return `<div class="wd-startup-note${soloCls} tl-rail is-startup-rail"${segAttr}>`
      + `<div class="tl-step is-static is-running is-startup-node">`
      + `<div class="tl-step-row">`
      + `<span class="tl-node" aria-hidden="true"><span class="tl-node-live"><span class="tl-node-core"></span></span></span>`
      + `<div class="tl-main"><div class="tl-line${actHtml ? " wd-startup-rail-line" : ""}"><span class="tl-verb wd-startup-label">${esc(label)}</span>${actHtml}</div></div>`
      + `</div></div></div>`;
  }

  function syncStartupBriefVH(root, v = lastVH) {
    if (!root || !v) return;
    const briefBody = root.classList?.contains?.("is-startup-open")
      ? root.querySelector?.(":scope > .wd-task-fold-shell .wd-task-fold-body")
      : root.querySelector?.(".msg.user.is-task-fold.is-startup-open > .wd-task-fold-shell .wd-task-fold-body");
    if (briefBody) setVHProp(briefBody, v);
  }

  function syncExpandedPrompts(el) {
    if (!el || typeof el.querySelectorAll !== "function") return;
    syncStartupBriefVH(el);
    if (promptSizes) for (const body of el.querySelectorAll(".wd-prompt-body")) promptSizes.observe(body);
    const keys = el._expandedPromptKeys;
    const manualBrief = el._taskBriefManualState || null;
    if (!keys?.size && !manualBrief) return;
    for (const node of el.querySelectorAll(".msg.user.is-collapsible[data-prompt-key], .msg.user.is-task-fold[data-prompt-key]")) {
      const isInit = node.dataset?.initialTask === "1";
      const btn = node.querySelector?.(".wd-prompt-toggle, .wd-task-fold-head");
      if (isInit && manualBrief === "collapsed") {
        node.classList.remove("is-expanded", "is-startup-open");
        if (btn) btn.setAttribute("aria-expanded", "false");
        continue;
      }
      if (isInit && manualBrief === "expanded") {
        node.classList.add("is-expanded");
        node.classList.remove("is-startup-open");
        if (btn) btn.setAttribute("aria-expanded", "true");
        continue;
      }
      const k = node.dataset?.promptKey;
      if (!k || !keys?.has?.(k)) continue;
      node.classList.add("is-expanded");
      if (btn) btn.setAttribute("aria-expanded", "true");
    }
  }

  function cancelStepDetAnim(det) {
    if (!det) return;
    if (det._stepOpenRaf1) {
      if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(det._stepOpenRaf1);
      det._stepOpenRaf1 = 0;
    }
    if (det._stepOpenRaf2) {
      if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(det._stepOpenRaf2);
      det._stepOpenRaf2 = 0;
    }
    if (det._stepCloseTimer) {
      clearTimeout(det._stepCloseTimer);
      det._stepCloseTimer = 0;
    }
    if (det._stepCloseOnEnd && det._stepCloseShell) {
      det._stepCloseShell.removeEventListener?.("transitionend", det._stepCloseOnEnd);
    }
    det._stepCloseOnEnd = null;
    det._stepCloseShell = null;
  }
  function getStepDetShell(det) {
    if (!det) return null;
    try {
      const s = det.querySelector?.(":scope > .tl-det-shell");
      if (s) return s;
    } catch {}
    return det.querySelector?.(".tl-det-shell") || null;
  }
  // byHand: I opened it, and so its row, not a redraw putting it back as it was.
  function syncStepDetOpenState(el, det, isOpen, byHand = true) {
    const st = el ? ensureTlState(el) : null;
    if (!st || !det) return;
    const sid = det.dataset?.detStep;
    const tid = det.dataset?.stepTurn || "";
    const capKey = det.closest?.(".tl-capsule[data-capsule]")?.dataset?.capsule || tid;
    if (!sid) return;
    if (isOpen) {
      st.openStepIds.add(sid);
      if (capKey && byHand) pickTlRow(el, capKey, true);
    } else {
      st.openStepIds.delete(sid);
    }
  }
  function bindLazyToolRuns(el) {
    if (!el || el._lazyRunBound || typeof el.addEventListener !== "function") return;
    el._lazyRunBound = true;
    el.addEventListener("toggle", (ev) => {
      const det = ev.target;
      if (!det) return;
      if (!det.open) {
        cancelStepDetAnim(det);
        det.classList?.remove?.("is-restored-open", "is-opening-prep", "is-closing");
      }
      if (det.classList?.contains?.("compact-sep") || det.dataset?.sysNote === "api-error") {
        const wasProgrammatic = consumeProgrammaticToggle(det);
        const ck = det.dataset?.compactKey;
        if (ck) {
          if (!el._openCompactKeys) el._openCompactKeys = new Set();
          if (det.open) el._openCompactKeys.add(ck);
          else el._openCompactKeys.delete(ck);
        }
        if (det.open && !wasProgrammatic) {
          scrollExpandedFoldIntoView(el, det, det.querySelector?.("summary") || det);
        }
        return;
      }
      if (det.open && det.classList?.contains?.("toolrun")) {
        const body = det.querySelector?.(".toolrun-body[data-lazy-run]");
        const k = body?.dataset?.lazyRun;
        if (!k) return;
        const rec = el._lazyRuns?.get?.(k);
        if (!rec) return;
        delete body.dataset.lazyRun;
        const emptyOpen = new Set();
        body.innerHTML = rec.items.map((t, idx) => renderToolItem(t, rec.start + idx, emptyOpen)).join("");
        return;
      }
      const st = ensureTlState(el);
      if (det.classList?.contains?.("tl-step-det")) {
        const wasProgrammatic = consumeProgrammaticToggle(det);
        const sid = det.dataset?.detStep;
        if (!sid) return;
        if (det.open) {
          if (det.classList?.contains?.("is-closing")) return;
          const byHand = !wasProgrammatic && !det.classList?.contains?.("is-restored-open");
          syncStepDetOpenState(el, det, true, byHand);
          if (byHand) {
            scrollExpandedFoldIntoView(el, det, det.querySelector?.("summary.tl-step-sum") || det);
          }
        } else {
          syncStepDetOpenState(el, det, false);
        }
      }
    }, true);
    const buttonMsg = (idx) => el._copyMsgs?.[Number(idx) - el._copyBase];
    el.addEventListener("click", (ev) => {
      const stepSum = ev.target?.closest?.("summary.tl-step-sum");
      if (stepSum) {
        if (ev.target?.closest?.("a, button, input, select, textarea")) return;
        const det = stepSum.closest?.("details.tl-step-det");
        if (!det) return;
        const shell = getStepDetShell(det);
        const noMotion = prefersReducedMotion() || (typeof document !== "undefined" && document.hidden) || !shell;
        const isClosing = !!det.classList?.contains?.("is-closing");
        const isOpeningPrep = !!det.classList?.contains?.("is-opening-prep");

        if (det.open && isClosing) {
          // Rapid click mid-close: cancel closing and smoothly reverse back to open.
          ev.preventDefault();
          cancelStepDetAnim(det);
          det.classList.remove("is-closing", "is-opening-prep", "is-restored-open");
          syncStepDetOpenState(el, det, true);
          scrollExpandedFoldIntoView(el, det, stepSum);
          return;
        }
        if (det.open && isOpeningPrep) {
          // Rapid click before Frame 1 even expanded: abort cleanly back to closed.
          ev.preventDefault();
          cancelStepDetAnim(det);
          det.classList.remove("is-opening-prep", "is-closing", "is-restored-open");
          syncStepDetOpenState(el, det, false);
          det.open = false;
          return;
        }
        if (det.open) {
          if (noMotion) {
            cancelStepDetAnim(det);
            det.classList?.remove?.("is-opening-prep", "is-closing", "is-restored-open");
            return;
          }
          ev.preventDefault();
          cancelStepDetAnim(det);
          det.classList.remove("is-restored-open", "is-opening-prep");
          syncStepDetOpenState(el, det, false);
          const sc = scroller(el);
          if (sc) cancelFoldRevealScroll(sc);
          det.classList.add("is-closing");
          const finishClose = (tev) => {
            if (tev) {
              if (tev.target !== shell) return;
              if (tev.propertyName && tev.propertyName !== "grid-template-rows") return;
            }
            if (!det.classList?.contains?.("is-closing")) {
              cancelStepDetAnim(det);
              return;
            }
            cancelStepDetAnim(det);
            det.classList.remove("is-closing");
            det.open = false;
          };
          det._stepCloseShell = shell;
          det._stepCloseOnEnd = finishClose;
          shell.addEventListener?.("transitionend", finishClose);
          det._stepCloseTimer = setTimeout(() => finishClose(null), 260);
          return;
        }
        if (noMotion) {
          cancelStepDetAnim(det);
          det.classList?.remove?.("is-opening-prep", "is-closing", "is-restored-open");
          return;
        }
        ev.preventDefault();
        cancelStepDetAnim(det);
        det.classList.remove("is-closing", "is-restored-open");
        det.classList.add("is-opening-prep");
        det.open = true;
        syncStepDetOpenState(el, det, true);
        const releaseOpenPrep = () => {
          det._stepOpenRaf1 = 0;
          det._stepOpenRaf2 = 0;
          det.classList?.remove?.("is-opening-prep");
        };
        if (typeof requestAnimationFrame === "function") {
          det._stepOpenRaf1 = requestAnimationFrame(() => {
            det._stepOpenRaf1 = 0;
            if (!det.open || det.classList?.contains?.("is-closing")) {
              det.classList?.remove?.("is-opening-prep");
              return;
            }
            det._stepOpenRaf2 = requestAnimationFrame(releaseOpenPrep);
          });
        } else {
          releaseOpenPrep();
        }
        return;
      }
      const capToggle = ev.target?.closest?.("[data-toggle-capsule]");
      if (capToggle) {
        const cap = capToggle.closest?.(".tl-capsule[data-capsule]");
        if (!cap) return;
        const st = ensureTlState(el);
        const segKey = cap.dataset.capsule;
        if (!segKey) return;
        const work = cap.querySelector?.(".tl-rail-inner[data-lazy-work]");
        if (work && el._pages?.expired && !cap.classList.contains("is-expanded")) {
          toast(el._pages.expired, "attn");
          return;
        }
        const expanded = cap.classList.toggle("is-expanded");
        const headBtn = cap.querySelector?.(".tl-cap-head");
        if (headBtn) headBtn.setAttribute("aria-expanded", expanded ? "true" : "false");
        const railShell = cap.querySelector?.(":scope > .tl-rail-shell") || cap.querySelector?.(".tl-rail-shell");
        if (railShell) {
          railShell.inert = !expanded;
          if (expanded) railShell.removeAttribute?.("inert");
          else railShell.setAttribute?.("inert", "");
        }
        pickTlRow(el, segKey, expanded);
        if (expanded) {
          if (work && !work.childElementCount) work.innerHTML = tlWorkLoadingHtml();
          if (work) void loadWorkSteps(el, work);
          const inner = cap.querySelector?.(".tl-rail-inner[data-lazy-turn]");
          const key = inner?.dataset?.lazyTurn;
          if (key && st.lazyTurns.has(key)) {
            const lazySteps = st.lazyTurns.get(key);
            st.lazyTurns.delete(key);
            delete inner.dataset.lazyTurn;
            const grouped = tlGroupConsecutiveSteps(lazySteps);
            inner.innerHTML = grouped.map((s) => renderTlStep(s, st)).join("");
            if (inner.nodeType === 1) hydrateRichContent(inner);
          }
          scrollExpandedFoldIntoView(el, cap, headBtn || cap);
        }
        return;
      }
      const grpToggle = ev.target?.closest?.("[data-toggle-read-group]");
      if (grpToggle) {
        const stepEl = grpToggle.closest?.(".tl-step[data-group-id]");
        if (!stepEl) return;
        const st = ensureTlState(el);
        const gid = stepEl.dataset.groupId;
        if (!gid) return;
        const open = stepEl.classList.toggle("is-group-open");
        grpToggle.setAttribute("aria-expanded", open ? "true" : "false");
        if (open) {
          st.openGroupIds.add(gid);
          scrollExpandedFoldIntoView(el, stepEl, grpToggle);
        } else {
          st.openGroupIds.delete(gid);
        }
        return;
      }
      const forkBtn = ev.target?.closest?.("[data-fork-msg]");
      if (forkBtn) {
        ev.preventDefault();
        ev.stopPropagation();
        const [kind, idx] = String(forkBtn.dataset.forkMsg || "").split(":");
        const m = buttonMsg(idx);
        if (m && el._forkSession && m.kind === (kind === "u" ? "user" : "assistant")) forkPaneMsg(forkBtn, m, el._forkSession);
        return;
      }
      const toMain = ev.target?.closest?.("[data-to-main]");
      if (toMain) {
        sideToMain(buttonMsg(toMain.dataset.toMain)?.text);
        return;
      }
      const across = ev.target?.closest?.("[data-split-quote]");
      const msgCopy = across || ev.target?.closest?.("[data-copy-msg]");
      if (msgCopy) {
        ev.preventDefault();
        ev.stopPropagation();
        // Read the message drawThread last saw at this index, so a streamed or replaced text copies current.
        const [kind, idx] = String(msgCopy.dataset.splitQuote || msgCopy.dataset.copyMsg || "").split(":");
        const m = buttonMsg(idx);
        const text = m?.kind !== (kind === "u" ? "user" : "assistant") ? ""
          : kind === "u" ? parseUserParts(m.text).bodyRaw : String(m.text || "");
        if (across) { quoteAcross(text); return; }
        Promise.resolve(text && copyText(text)).then((ok) => reportCopy(msgCopy, ok));
        return;
      }
      const btn = ev.target?.closest?.("[data-copy-step]");
      if (!btn) return;
      ev.preventDefault();
      ev.stopPropagation();
      const sid = btn.dataset?.copyStep;
      const payload = sid ? el._tlState?.copyPayloads?.get?.(sid) : "";
      if (!payload) return;
      copyText(payload).then((ok) => {
        toast(ok ? tx("common.copied", "已复制") : tx("common.copyFailed", "复制失败"), ok ? "ok" : "attn");
        if (!ok) return;
        btn.classList?.add("is-copied");
        clearTimeout(btn._copyResetTimer);
        btn._copyResetTimer = setTimeout(() => {
          btn.classList?.remove("is-copied");
        }, 1500);
      });
    });
  }
  function tlHash32(s) {
    let h = 2166136261;
    const str = String(s || "");
    for (let i = 0; i < str.length; i++) {
      h ^= str.charCodeAt(i);
      h = Math.imul(h, 16777619);
    }
    return (h >>> 0).toString(16);
  }
  // A retry the hub marked (kind "retry"): its prompt says whose, the watchdog's or a model interruption's.
  const SYSTEM_RETRY_WORKER_RE = /^(?:\[calico\]\s+)?retrying after a temporary model interruption\s*[—–-]{1,2}\s*please continue your previous task from where you left off\.?$/i;
  const SYSTEM_RETRY_ROUTER_RE = /^\[calico\]\s+your last turn stopped after a temporary interruption\.\s+carry on with what you were doing;\s+the events you had are still yours to handle\.?$/i;
  const SYSTEM_RETRY_WATCHDOG_RE = /^\[calico\]\s+your last turn stopped:\s+nothing on your screen changed for \d+\s+min,\s+so calico interrupted it\.\s+carry on with what you were doing;\s+the events you had are still yours to handle\.(?:\s+a command that hangs is a job for a worker:\s+hand it over\.?)?$/i;
  function classifySystemRetryPromptText(text) {
    const norm = String(text || "").replace(/\s+/g, " ").trim();
    if (!norm) return "";
    if (SYSTEM_RETRY_WORKER_RE.test(norm) || SYSTEM_RETRY_ROUTER_RE.test(norm)) return "model";
    if (SYSTEM_RETRY_WATCHDOG_RE.test(norm)) return "watchdog";
    return "";
  }
  function renderSystemRetryNoticeHtml(rawText, extraAttrs = "") {
    const full = String(rawText || "").replace(/\s+/g, " ").trim();
    const label = classifySystemRetryPromptText(full) === "watchdog"
      ? tx("thread.autoRetryWatchdog", "长时间无响应，已自动打断并续跑")
      : tx("thread.autoRetryResume", "模型临时中断，已自动续跑");
    const titleAttr = full ? ` title="${esc(full)}"` : "";
    return sysNoteHtml("retry", tlRetryResumeIconSvg(), label, extraAttrs + titleAttr);
  }
  // A safety classifier stopped the agent's reply (kind "refusal"): it tried again, or model went on instead.
  function renderRefusalNoticeHtml(model, extraAttrs = "") {
    const label = model
      ? tx("thread.refusalSwitched", "被安全分类器拦截，改由 {model} 继续", { model: modelNameOf(model) })
      : tx("thread.refusalRetried", "被安全分类器拦截，已重试");
    return sysNoteHtml("refusal", tlInterruptIconSvg(), label, extraAttrs);
  }
  function sysNoteHtml(kind, icon, label, attrs) {
    return `<div class="tl-sys-note is-${kind}" role="note" data-sys-note="${kind}"${attrs}>`
      + `<span class="tl-sys-ico" aria-hidden="true">${icon}</span>`
      + `<span class="tl-sys-text">${esc(label)}</span>`
      + `</div>`;
  }
  // An API error (err_kind, the hub's word) is a one-line note that opens to when it happened and the
  // error's own text: kept as written (spaces, lines), shown as text, copyable.
  function renderApiErrorNoticeHtml(m, errKind = "", state = "interrupted", extraAttrs = "", open = false) {
    const raw = String(m?.text || "").replace(/^⚠ /, ""); // only the mark the server puts ahead
    const kind = errKind || "api";
    const st = (state === "retrying" || state === "retried" || state === "interrupted") ? state : "interrupted";
    let label = "";
    if (kind === "stream") {
      label = st === "retrying"
        ? tx("thread.apiErrStreamRetrying", "上游流式中断，正在自动续跑…")
        : st === "retried"
          ? tx("thread.apiErrStreamRetried", "上游流式中断，已触发续跑")
          : tx("thread.apiErrStreamInterrupted", "上游流式中断，回复未完成");
    } else if (kind === "rate-limit") {
      label = st === "retrying"
        ? tx("thread.apiErrRateRetrying", "请求触发限流，正在自动续跑…")
        : st === "retried"
          ? tx("thread.apiErrRateRetried", "请求触发限流，已触发续跑")
          : tx("thread.apiErrRateInterrupted", "请求触发限流，回复未完成");
    } else if (kind === "failed" && st === "interrupted") {
      label = tx("thread.apiErrFailed", "模型请求失败");
    } else {
      label = st === "retrying"
        ? tx("thread.apiErrGenericRetrying", "上游响应中断，正在自动续跑…")
        : st === "retried"
          ? tx("thread.apiErrGenericRetried", "上游响应中断，已触发续跑")
          : tx("thread.apiErrGenericInterrupted", "上游响应中断，回复未完成");
    }
    const icoHtml = st === "retrying"
      ? `<span class="tl-spin" aria-hidden="true"></span>`
      : tlInterruptIconSvg();
    const at = Number(m?.started_at) || 0;
    const timeHtml = at > 0 ? `<time datetime="${esc(new Date(at).toISOString())}">${esc(fullTime(at))}</time>` : "";
    return `<details class="tl-sys-note is-api-err is-${esc(st)}${kind === "failed" ? " is-failed" : ""}" data-sys-note="api-error" data-api-err-state="${esc(st)}"${extraAttrs}${open ? " open" : ""}>`
      + `<summary>`
      + `<span class="tl-sys-ico" aria-hidden="true">${icoHtml}</span>`
      + `<span class="tl-sys-text">${esc(label)}</span>`
      + `<span class="tl-sys-chev" aria-hidden="true">›</span>`
      + `</summary>`
      + `<div class="tl-err-raw" data-code-block>`
      + `<div class="tl-err-raw-head">${timeHtml}<button type="button" class="mini-btn" data-copy-code>${esc(tx("common.copy", "复制"))}</button></div>`
      + `<pre><code>${esc(raw)}</code></pre>`
      + `</div>`
      + `</details>`;
  }
  // A run of work a grouped read collapsed: its steps, read when it opens (/api/transcript/work), kept by
  // block on the chat till it reads another log. rail is the run's rail, its data saying which run.
  async function loadWorkSteps(el, rail) {
    const got = el?._workSteps, block = rail?.dataset?.lazyWork;
    if (!got || !el._workURL || !block || got.has(block) || el._pages?.expired) return;
    got.set(block, null); // on its way
    let msgs = null, failed = "";
    try {
      const log = el._pages?.log;
      const url = el._workURL({ block, from: rail.dataset.workFrom || "0", to: rail.dataset.workTo || "0" });
      msgs = (await api(url + (log ? "&log=" + encodeURIComponent(log) : "")))?.messages || [];
    } catch (err) {
      if (err.code === "log_changed" && el._workSteps === got && got.has(block)) {
        return discardChatPages(el, err.message);
      }
      failed = err.message;
    }
    if (el._workSteps !== got || !got.has(block)) return; // another log or page meanwhile
    if (!msgs?.length) { // failed, or its log changed since: folded back with a word, read again when it opens next
      got.delete(block);
      toast(failed || tx("tl.stepsGone", "读不到这段步骤，会话记录可能已经变了"), "attn");
      const key = rail.closest?.(".tl-capsule[data-capsule]")?.dataset?.capsule;
      if (key) pickTlRow(el, key, false);
      // The click opened the DOM directly. On a second failed read the
      // old render signature already says "closed".
      el._sig = "";
    } else got.set(block, msgs);
    el._grp = null; // its run's turn groups anew
    el._redraw?.();
  }
  // Runs drawn open with their steps not read yet: read them.
  function loadOpenWork(el) {
    if (!el?._workSteps || typeof el.querySelectorAll !== "function") return;
    for (const rail of el.querySelectorAll(".tl-capsule.is-expanded .tl-rail-inner[data-lazy-work]")) void loadWorkSteps(el, rail);
  }

  // My answers to questions the agent asked and went on without (a message's replies), each put on the ask it answers, in
  // a turn before: its card shows it from now on, so that turn and those after are signed anew. False when one finds no ask
  // (its page not loaded yet) or says nothing.
  function settleAsks(turns, replies) {
    let all = true;
    for (const r of replies) {
      const asked = (a) => a.msg.step_id === r.ask && !!r.answer && !!a.msg.qa?.[r.index]?.question;
      const at = turns.findLastIndex((t) => t.asks.some(asked)), ask = turns[at]?.asks.find(asked);
      if (!ask) { all = false; continue; }
      if (ask.replied?.[r.index] === r.answer) continue;
      ask.replied = { ...ask.replied, [r.index]: r.answer };
      forgetTurns(turns.slice(at));
    }
    return all;
  }

  // A message of mine that answers no question ends those the agent asked before and went on without: they say so from
  // now on. Not one asked after I sent it (sent_at, which may come a read later), before the agent took it.
  function endAsks(turns, u) {
    const by = u.turn_id || "me"; // the message that ended it
    const over = (a) => (a.over && a.over !== by ? a.over
      : isAsyncAsk(a.msg) && !a.replied && !(u.sent_at && a.msg.started_at > u.sent_at) ? by : "");
    const at = turns.findIndex((t) => t.asks.some((a) => (a.over || "") !== over(a)));
    if (at < 0) return;
    for (const t of turns.slice(at)) for (const a of t.asks) a.over = over(a);
    forgetTurns(turns.slice(at));
  }

  // A chat's turns as the hub grouped them (chat_turns.go), its live tail, history and previews alike: a user
  // line opens a turn; a step carries its run of work (block), prose its phase, an API error its err_kind, a
  // compaction or retry its kind; a collapsed run is one "work" message, its steps read when it opens
  // (opts.workSteps, by block). Nothing but what shows between them cuts steps into runs, so an older computer's
  // draw by the same rules, its plain messages (no block, prose without a phase a reply) and the notes it keeps
  // inside a run. Only the tail is the chat's own, from its live context (opts): while the session works or waits,
  // its last turn is active and its last run live.
  // prior (groupThreadFor): an earlier grouping of the same messages, its first prior.keep turns standing as they are
  // (none of them its last). Grouping goes on from where the next one began, the ids counted on; prior takes the result.
  function groupThreadMsgs(msgs, opts = {}, prior = null) {
    const keep = prior?.keep || 0;
    const turns = keep ? prior.turns.slice(0, keep) : [], starts = prior?.starts || [], bases = prior?.bases || [];
    const ids = prior?.ids || new Map();
    for (let i = keep; i < bases.length; i++) ids.set(bases[i], ids.get(bases[i]) - 1);
    const from = keep ? starts[keep] : 0;
    starts.length = bases.length = keep;
    let cur = null, seenUser = turns.some((t) => t.user);
    const startTurn = (u, at, first) => {
      const base = first?._partAt ? "part-" + first._partAt : first?.turn_id || "turn-" + tlHash32(u ? "u:" + String(u.text || "").slice(0, 96) : "pre:" + turns.length);
      const n = ids.get(base) || 0;
      ids.set(base, n + 1);
      const isFirstUser = !!u && !seenUser && (!!u.first || !opts.hasEarlier || isExplicitTaskBriefText(u.text)
        || (!!opts.fullTask && isSameBriefText(parseUserParts(u.text).bodyRaw || u.text, opts.fullTask)));
      seenUser = seenUser || !!u;
      const settled = !!u?.replies && settleAsks(turns, u.replies);
      if (u && !u.replies) endAsks(turns, u);
      cur = { kind: "turn", id: n ? `${base}-${n}` : base, copyBase: opts.copyBase || 0, user: u ? { msg: u, index: at, isFirstUser, settled } : null,
        rawItems: [], segments: [], replies: [], asks: [], status: "done", isLastTurn: false, isRetrying: false, isWaiting: false };
      turns.push(cur);
      starts.push(at);
      bases.push(base);
    };
    const put = (item) => {
      const m = item.msg, segs = cur.segments, last = segs[segs.length - 1];
      if (m.kind === "work" || m.kind === "thought" || m.kind === "tool") {
        const block = m.block || "", work = m.work || null, prev = last?.kind === "steps" ? last.steps[last.steps.length - 1] : null;
        if (prev && m.kind !== "work" && last.block === block) { last.steps.push(item); return; }
        // Pieces of one run, cut at a page's edge in a turn over a page long, each with its own block and work: it goes
        // on, what the whole did reckoned from its steps (tlWorkOf), its end the later piece's. One read as it opened
        // (index -1) is whole.
        if (prev?.index >= 0 && item.index >= 0 && m.kind !== "work" && m.turn_id && prev.msg.turn_id === m.turn_id) {
          Object.assign(last, { block, work: null, interrupted: !!work?.interrupted }).steps.push(item);
          return;
        }
        const nth = segs.filter((s) => s.kind === "steps").length;
        const seg = { kind: "steps", segKey: nth ? `${cur.id}:seg${nth}` : cur.id, line: m.line, block, status: "done", work, interrupted: !!work?.interrupted, steps: [] };
        if (m.kind === "work") seg.lazyWork = { block, from: work?.from || 0, to: work?.to || 0 };
        else seg.steps.push(item);
        segs.push(seg);
      } else if (m.kind === "ask" && (m.name === "wrap_up" || m.name === "recap")) {
        cur.wrap = item; // called before the closing reply, shown under all the turn says: its last word alone
      } else if (m.kind === "ask") {
        cur.asks.push(item);
        segs.push({ kind: "ask", item });
      } else if (m.kind === "compaction" || m.kind === "retry" || m.kind === "refusal") {
        segs.push({ kind: m.kind, item });
      } else if (m.kind === "assistant" && String(m.text || "").trim()) {
        if (m.err_kind) segs.push({ kind: "api-error", item, errKind: m.err_kind });
        else if (m.phase === "interim" || m.block) segs.push({ kind: "interim", item });
        else { cur.replies.push(item); segs.push({ kind: "reply", item }); }
      }
    };
    for (let i = from; i < msgs.length; i++) {
      const m = msgs[i];
      if (!m) continue;
      if (m.kind === "user") { startTurn(m, i, m); continue; }
      if (!cur || m._partAt) startTurn(null, i, m);
      const item = { msg: m, index: i };
      cur.rawItems.push(item);
      const read = m.kind === "work" && opts.workSteps?.get?.(m.block);
      if (Array.isArray(read)) for (const s of read) put({ msg: s, index: -1 });
      else put(item);
    }
    if (prior) Object.assign(prior, { turns, starts, bases, ids });
    const tail = turns[turns.length - 1];
    if (!tail) return turns;
    tail.isLastTurn = true;
    if (!opts.isEnded) markLiveTail(tail, opts);
    return turns;
  }
  // drawThread's grouping of el's messages, from where they first differ from its last (el._grp): the turns ending
  // before that, short of the last (its live marks move), stand as they were; a new start or anything else that groups
  // them (a first brief, earlier pages, its runs read so far) groups them all again.
  function groupThreadFor(el, grp, msgs, opts, from) {
    const key = `${opts.hasEarlier ? 1 : 0}|${opts.copyBase}|${opts.fullTask || ""}`;
    let prior = { keep: 0 };
    if (grp && from > 0 && grp.key === key && grp.workSteps === opts.workSteps) {
      let keep = grp.turns.length - 1;
      while (keep > 0 && grp.starts[keep] >= from) keep--;
      if (keep > 0) prior = { keep, turns: grp.turns, starts: grp.starts, bases: grp.bases, ids: grp.ids };
    }
    const groups = groupThreadMsgs(msgs, opts, prior);
    // What stands of it next draw (n): a live view's list (threadMsgs) up to where applyPatch writes it; any other none.
    el._grp = { ...prior, key, workSteps: opts.workSteps, list: msgs, n: msgs === el._view?.all || msgs === el._reading?.messages ? msgs.length : 0 };
    return groups;
  }
  // The tail's last run: live while it ends the turn and the session works or a step of it still runs (one says so,
  // or its last tool has no result yet); while the session waits, live as waiting wherever it is.
  function markLiveTail(tail, opts) {
    const working = !!(opts.isLiveWorking ?? opts.isWorking), waiting = !!opts.isWaiting, segs = tail.segments;
    let run = null;
    for (const s of segs) if (s.kind === "steps" && s.steps.length) run = Object.assign(s, { status: "done", waiting: false });
    const lastStep = run?.steps[run.steps.length - 1].msg;
    if (run && run === segs[segs.length - 1] && (working || run.steps.some((s) => s.msg.status === "running")
      || (lastStep.kind === "tool" && !lastStep.output && !lastStep.error && !lastStep.status))) run.status = "active";
    else if (run && waiting) Object.assign(run, { status: "active", waiting: true });
    else run = null;
    const active = !!run || ((working || waiting) && !tail.replies.length);
    Object.assign(tail, { status: active ? "active" : "done", isWaiting: active && waiting, isRetrying: !working && !!opts.isRetrying });
  }
  function captureWdSkelOpacity(el) {
    if (!el || typeof el.querySelector !== "function") return "";
    const sk = el.querySelector(".thread-skel .sk");
    if (!sk || typeof getComputedStyle !== "function") return "";
    try {
      const raw = parseFloat(getComputedStyle(sk).opacity);
      if (Number.isFinite(raw) && raw > 0.05) {
        return Math.max(0.35, Math.min(0.85, raw)).toFixed(3);
      }
    } catch {}
    return "";
  }

  function clearWdSkelVeil(el) {
    if (!el) return;
    clearTimeout(el._veilTimer);
    el._veilTimer = 0;
    const veil = el._skelVeil;
    el._skelVeil = null;
    if (veil) {
      if (el._veilOnEnd) veil.removeEventListener?.("animationend", el._veilOnEnd);
      veil.remove?.();
      if (veil.parentElement?.removeChild) {
        try { veil.parentElement.removeChild(veil); } catch {}
      }
    }
    el._veilOnEnd = null;
  }

  function spawnWdSkelVeil(el, skelOpacity = "") {
    if (!el || el.id !== "wd-thread" || typeof document.createElement !== "function") return;
    const host = el.parentElement || $("#wd-chat");
    if (!host || typeof host.appendChild !== "function") return;
    clearWdSkelVeil(el);
    const veil = document.createElement("div");
    veil.className = "wd-skel-veil";
    veil.setAttribute("aria-hidden", "true");
    if (skelOpacity) veil.style?.setProperty?.("--wd-skel-start-op", String(skelOpacity));
    veil.innerHTML = SKELETON;
    el._skelVeil = veil;
    host.appendChild(veil);
    const finish = (ev) => {
      if (ev && ev.target !== veil) return;
      if (el._skelVeil === veil) clearWdSkelVeil(el);
    };
    el._veilOnEnd = finish;
    veil.addEventListener?.("animationend", finish);
    el._veilTimer = setTimeout(finish, 190);
  }

  function isWdCrispRevealBlock(node) {
    if (!node || node.nodeType !== 1) return false;
    const tag = String(node.tagName || "").toUpperCase();
    if (tag === "PRE" || tag === "TABLE" || tag === "FIGURE" || tag === "IMG" || tag === "SVG" || tag === "DETAILS" || tag === "HR") return true;
    const cl = node.classList;
    if (!cl || typeof cl.contains !== "function") return false;
    return !!(
      cl.contains("code-block") || cl.contains("md-code") || cl.contains("md-table") || cl.contains("md-table-card") ||
      cl.contains("md-math-block") || cl.contains("rv-card") || cl.contains("md-metrics") || cl.contains("md-steps") ||
      cl.contains("thumbs") || cl.contains("md-img-btn") || cl.contains("snap-card") || cl.contains("artifact-chips") ||
      cl.contains("file-gallery-wrap") || cl.contains("file-gallery") || cl.contains("md-gallery") ||
      cl.contains("att-video-wrap") || cl.contains("att-video-card") || cl.contains("msg-files") ||
      cl.contains("md-callout") || cl.contains("md-fold") || cl.contains("tl-capsule") ||
      cl.contains("ask-card") || cl.contains("compact-sep") || cl.contains("tl-sys-note") || cl.contains("mine-group") ||
      cl.contains("termcard") || (cl.contains("msg") && cl.contains("user"))
    );
  }

  function stripWdRevealUnits(el) {
    if (!el) return;
    const nodes = el._revealNodes;
    el._revealNodes = null;
    if (!Array.isArray(nodes) || !nodes.length) return;
    for (const n of nodes) {
      n?.removeAttribute?.("data-wd-reveal");
      n?.style?.removeProperty?.("--wd-delay");
    }
  }

  function detachWdRevealListeners(el) {
    if (!el) return;
    if (el._revealOnEnd) {
      el.removeEventListener?.("animationend", el._revealOnEnd);
      el._revealOnEnd = null;
    }
    if (el._revealFastForward) {
      const sc = el._revealFastSc || scroller(el);
      sc?.removeEventListener?.("touchstart", el._revealFastForward);
      sc?.removeEventListener?.("wheel", el._revealFastForward);
      sc?.removeEventListener?.("pointerdown", el._revealFastForward);
      el._revealFastForward = null;
      el._revealFastSc = null;
    }
  }

  function clearWdContentReveal(el) {
    if (!el) return;
    clearTimeout(el._revealTimer);
    el._revealTimer = 0;
    el._revealBackfillDelay = 0;
    detachWdRevealListeners(el);
    stripWdRevealUnits(el);
    el.classList?.remove?.("is-content-reveal");
  }

  function clearWdSwitchFade(el) {
    if (!el) return;
    clearTimeout(el._swapTimer);
    el._swapTimer = 0;
    if (el._swapOnEnd) {
      el.removeEventListener?.("animationend", el._swapOnEnd);
      el._swapOnEnd = null;
    }
    if (!el.classList?.contains?.("is-content-reveal")) {
      stripWdRevealUnits(el);
    }
    el.classList?.remove?.("is-worker-swap");
  }

  function applyWdRevealStagger(el, mode = "reveal") {
    const kids = getThreadTurnNodes(el);
    if (!kids.length) return { units: [], lastTarget: null, maxDelay: 0, settleMs: mode === "swap" ? 180 : 240 };
    const tailKids = kids.length > 6 ? kids.slice(kids.length - 6) : kids;
    const sc = scroller(el);
    const scRect = typeof sc?.getBoundingClientRect === "function" ? sc.getBoundingClientRect() : null;
    const hasGeom = !!(scRect && scRect.height > 0 && (sc?.clientHeight || 0) > 0);
    const vpTop = hasGeom ? scRect.top - 16 : -Infinity;
    const vpBot = hasGeom ? scRect.bottom + 24 : Infinity;

    // Batch-read bounding rects first (zero interleaved read/write layout thrash).
    const isVisibleNode = (n) => {
      if (!hasGeom || typeof n?.getBoundingClientRect !== "function") return true;
      const r = n.getBoundingClientRect();
      if (!r || (r.height <= 0 && r.width <= 0)) return false;
      return r.bottom > vpTop && r.top < vpBot;
    };

    const collected = [];
    const pushAssistantUnits = (msgEl) => {
      const blocks = msgEl.children ? Array.from(msgEl.children) : [];
      if (blocks.length < 2) {
        collected.push(msgEl);
        return;
      }
      const visBlocks = hasGeom ? blocks.filter(isVisibleNode) : blocks.slice(-6);
      const source = visBlocks.length ? visBlocks : blocks.slice(-4);
      for (const b of source) {
        const tag = String(b.tagName || "").toUpperCase();
        if ((tag === "UL" || tag === "OL") && b.children && b.children.length >= 2 && b.children.length <= 6 && collected.length < 6) {
          const lis = Array.from(b.children).filter((li) => String(li.tagName || "").toUpperCase() === "LI");
          const visLis = hasGeom ? lis.filter(isVisibleNode) : lis;
          if (visLis.length >= 2) {
            for (const li of visLis.slice(0, 4)) collected.push(li);
            continue;
          }
        }
        collected.push(b);
      }
    };

    const visRows = hasGeom ? tailKids.filter(isVisibleNode) : tailKids;
    const activeRows = visRows.length ? visRows : tailKids.slice(-4);
    for (const row of activeRows) {
      if (row.classList?.contains?.("turn") && row.children?.length) {
        const segs = Array.from(row.children);
        const visSegs = hasGeom ? segs.filter(isVisibleNode) : segs;
        const chosenSegs = visSegs.length ? visSegs : segs;
        for (const seg of chosenSegs) {
          if (seg.classList?.contains?.("assistant")) pushAssistantUnits(seg);
          else collected.push(seg);
        }
      } else if (row.classList?.contains?.("assistant")) {
        pushAssistantUnits(row);
      } else {
        collected.push(row);
      }
    }

    // Keep stagger budget tight and viewport-focused (max 8 slots; overflow shares the cap delay).
    const units = collected.length > 10 ? collected.slice(collected.length - 10) : collected;
    const isSwap = mode === "swap";
    const maxDelayCap = isSwap ? 72 : 132;
    const n = units.length;
    const step = isSwap
      ? (n <= 4 ? 20 : 14)
      : (n <= 3 ? 34 : n <= 5 ? 28 : n <= 7 ? 22 : 18);
    const durFluid = isSwap ? 180 : 240;
    const durCrisp = isSwap ? 180 : 210;
    let maxDelay = 0;
    let lastTarget = null;
    let maxEnd = durFluid;

    // Batch-write GPU animation attributes and delays (zero layout reads after this point).
    for (let i = 0; i < units.length; i++) {
      const u = units[i];
      const crisp = isWdCrispRevealBlock(u);
      const delay = Math.min(i * step, maxDelayCap);
      u.setAttribute?.("data-wd-reveal", crisp ? "crisp" : "fluid");
      if (delay > 0) u.style?.setProperty?.("--wd-delay", `${delay}ms`);
      else u.style?.removeProperty?.("--wd-delay");
      const endAt = delay + (crisp ? durCrisp : durFluid);
      if (endAt >= maxEnd || !lastTarget) {
        maxEnd = endAt;
        maxDelay = Math.max(maxDelay, delay);
        lastTarget = u;
      }
    }
    el._revealNodes = units;
    return { units, lastTarget, maxDelay, settleMs: maxEnd };
  }

  function triggerWdSwitchFade(el) {
    if (!el?.classList) return;
    clearWdSwitchFade(el);
    clearWdContentReveal(el);
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced) return;
    const { lastTarget, settleMs } = applyWdRevealStagger(el, "swap");
    el.classList.add("is-worker-swap");
    const done = (ev) => {
      if (ev) {
        if (ev.animationName && ev.animationName !== "wd-switch-lift" && ev.animationName !== "wd-switch-fade") return;
        if (lastTarget && ev.target !== lastTarget && ev.target !== el) {
          if (typeof el.getAnimations === "function") {
            const running = el.getAnimations({ subtree: true }).some(
              (a) => a.playState === "running" && (a.animationName === "wd-switch-lift" || a.animationName === "wd-switch-fade")
            );
            if (running) return;
          } else {
            return;
          }
        }
      }
      clearWdSwitchFade(el);
    };
    el._swapOnEnd = done;
    el.addEventListener?.("animationend", done);
    el._swapTimer = setTimeout(done, settleMs + 60);
  }

  function triggerWdContentReveal(el, opts = null) {
    if (!el?.classList) return;
    clearWdSwitchFade(el);
    clearWdContentReveal(el);
    clearWdSkelVeil(el);
    el.classList.remove("is-switching-load");
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced) return;
    const { lastTarget, settleMs } = applyWdRevealStagger(el, "reveal");
    if (opts?.fromSkel) spawnWdSkelVeil(el, opts.skelOpacity || "");
    el._revealBackfillDelay = Math.max(220, Math.min(320, settleMs));
    el.classList.add("is-content-reveal");
    const done = (ev) => {
      if (ev) {
        if (ev.animationName && ev.animationName !== "wd-content-reveal" && ev.animationName !== "wd-turn-lift") return;
        if (lastTarget && ev.target !== lastTarget && ev.target !== el) {
          if (typeof el.getAnimations === "function") {
            const running = el.getAnimations({ subtree: true }).some(
              (a) => a.playState === "running" && (a.animationName === "wd-content-reveal" || a.animationName === "wd-turn-lift")
            );
            if (running) return;
          } else {
            return;
          }
        }
      }
      clearWdContentReveal(el);
    };
    el._revealOnEnd = done;
    el.addEventListener?.("animationend", done);
    const sc = scroller(el);
    if (sc && typeof sc.addEventListener === "function") {
      const fastForward = () => { clearWdContentReveal(el); };
      el._revealFastForward = fastForward;
      el._revealFastSc = sc;
      sc.addEventListener("touchstart", fastForward, { passive: true, once: true });
      sc.addEventListener("wheel", fastForward, { passive: true, once: true });
      sc.addEventListener("pointerdown", fastForward, { passive: true, once: true });
    }
    el._revealTimer = setTimeout(done, settleMs + 70);
  }

  function markStreamBlockEntering(node, staggerIdx = 0) {
    if (!node || node.nodeType !== 1 || typeof node.setAttribute !== "function") return;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced) return;
    const crisp = isWdCrispRevealBlock(node);
    const delay = staggerIdx > 0 ? Math.min(staggerIdx * 28, 112) : 0;
    node.setAttribute("data-wd-stream-in", crisp ? "crisp" : "1");
    if (delay > 0) node.style?.setProperty?.("--wd-delay", `${delay}ms`);
    else node.style?.removeProperty?.("--wd-delay");
    clearTimeout(node._streamInTimer);
    if (node._streamInOnEnd) {
      node.removeEventListener?.("animationend", node._streamInOnEnd);
      node._streamInOnEnd = null;
    }
    const done = (ev) => {
      if (ev && ev.target !== node) return;
      clearTimeout(node._streamInTimer);
      node._streamInTimer = 0;
      if (node._streamInOnEnd) {
        node.removeEventListener?.("animationend", node._streamInOnEnd);
        node._streamInOnEnd = null;
      }
      node.removeAttribute?.("data-wd-stream-in");
      node.style?.removeProperty?.("--wd-delay");
    };
    node._streamInOnEnd = done;
    node.addEventListener?.("animationend", done);
    node._streamInTimer = setTimeout(done, delay + 270);
  }

  function markAssistantBubbleReveal(assistantEl) {
    if (!assistantEl || !assistantEl.classList?.contains?.("assistant")) return false;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced) return false;
    const blocks = assistantEl.children ? Array.from(assistantEl.children) : [];
    if (blocks.length < 2) {
      markStreamBlockEntering(assistantEl, 0);
      return true;
    }
    const cap = Math.min(blocks.length, 6);
    for (let i = 0; i < cap; i++) {
      markStreamBlockEntering(blocks[i], i);
    }
    return true;
  }

  function markNodeEntering(node) {
    if (!node?.classList) return;
    if (node.animate && node.matches('.task-card, .ask-card.open:not([data-next="suggest"])')) return highlightRequest(node);
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced) return;
    node.classList.add("is-entering");
    clearTimeout(node._enterTimer);
    const done = () => {
      clearTimeout(node._enterTimer);
      node._enterTimer = 0;
      node.classList?.remove?.("is-entering");
    };
    node.addEventListener?.("animationend", done, { once: true });
    node._enterTimer = setTimeout(done, 260);
  }
  function markNodeEarlierEntering(node, staggerIdx = 0) {
    if (!node?.classList) return;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced) return;
    const delay = staggerIdx > 0 ? Math.min(staggerIdx * WD_EARLIER_STAGGER_STEP_MS, WD_EARLIER_STAGGER_MAX_MS) : 0;
    if (delay > 0) node.style?.setProperty?.("--wd-earlier-delay", `${delay}ms`);
    else node.style?.removeProperty?.("--wd-earlier-delay");
    node.classList.add("is-earlier-entering");
    clearTimeout(node._earlierEnterTimer);
    if (node._earlierEnterOnEnd) {
      node.removeEventListener?.("animationend", node._earlierEnterOnEnd);
      node._earlierEnterOnEnd = null;
    }
    const done = (ev) => {
      if (ev && ev.target !== node) return;
      clearTimeout(node._earlierEnterTimer);
      node._earlierEnterTimer = 0;
      if (node._earlierEnterOnEnd) {
        node.removeEventListener?.("animationend", node._earlierEnterOnEnd);
        node._earlierEnterOnEnd = null;
      }
      node.classList?.remove?.("is-earlier-entering");
      node.style?.removeProperty?.("--wd-earlier-delay");
    };
    node._earlierEnterOnEnd = done;
    node.addEventListener?.("animationend", done);
    node._earlierEnterTimer = setTimeout(done, delay + WD_EARLIER_ENTER_MS + 80);
  }
  function markEarlierNodesEntering(nodes) {
    if (!nodes || !nodes.length) return;
    const list = nodes.length > WD_EARLIER_ANIM_CAP ? nodes.slice(-WD_EARLIER_ANIM_CAP) : nodes;
    for (let i = list.length - 1; i >= 0; i--) {
      markNodeEarlierEntering(list[i], list.length - 1 - i);
    }
  }
  function patchTlRailInPlace(curInner, nextInner, dirtyNodes = null) {
    if (!curInner || !nextInner) return false;
    if (nextInner.dataset?.lazyTurn) {
      curInner.dataset.lazyTurn = nextInner.dataset.lazyTurn;
      if (curInner.innerHTML !== "") curInner.innerHTML = "";
      return true;
    }
    if (curInner.dataset?.lazyTurn) delete curInner.dataset.lazyTurn;
    if (!curInner.children || !nextInner.children || typeof curInner.insertBefore !== "function") {
      if (curInner.innerHTML !== nextInner.innerHTML) {
        curInner.innerHTML = nextInner.innerHTML;
        dirtyNodes?.push(curInner);
      }
      return true;
    }
    const keyOf = (n) => n?.dataset?.stepId || n?.dataset?.groupId || "";
    const existingByKey = new Map();
    for (const ch of Array.from(curInner.children)) {
      const k = keyOf(ch);
      if (k) existingByKey.set(k, ch);
    }
    const nextNodes = Array.from(nextInner.children);
    const keepSet = new Set();
    let cursor = curInner.firstElementChild;
    for (const nextEl of nextNodes) {
      const k = keyOf(nextEl);
      const curEl = k ? existingByKey.get(k) : null;
      if (curEl) {
        keepSet.add(curEl);
        if (curEl !== cursor) curInner.insertBefore(curEl, cursor || null);
        else cursor = cursor.nextElementSibling;
        // Preserve open <details> (and in-flight collapse animations) without touching DOM.
        const curDet0 = curEl.querySelector?.("details.tl-step-det");
        const curOpen = !!curDet0?.open;
        const curClosing = !!curDet0?.classList?.contains?.("is-closing");
        if (curEl.outerHTML !== nextEl.outerHTML) {
          const wasGrpOpen = curEl.classList?.contains?.("is-group-open");
          curEl.className = nextEl.className;
          for (const a of ["data-open-sub-id", "role", "tabindex"]) { // a message to a sub-agent: opened from here
            const v = nextEl.getAttribute?.(a);
            if (v == null) curEl.removeAttribute?.(a);
            else if (curEl.getAttribute?.(a) !== v) curEl.setAttribute?.(a, v);
          }
          if (wasGrpOpen) curEl.classList.add("is-group-open");
          const curDet = curDet0;
          const nextDet = nextEl.querySelector?.("details.tl-step-det");
          if (curDet && nextDet) {
            const curSum = curDet.querySelector?.("summary.tl-step-sum");
            const nextSum = nextDet.querySelector?.("summary.tl-step-sum");
            if (curSum && nextSum && curSum.innerHTML !== nextSum.innerHTML) {
              const curLine = curSum.querySelector?.(".tl-line");
              const nextLine = nextSum.querySelector?.(".tl-line");
              const curVerb = curLine?.querySelector?.(".tl-verb");
              const nextVerb = nextLine?.querySelector?.(".tl-verb");
              const curTarget = curLine?.querySelector?.(".tl-target");
              const nextTarget = nextLine?.querySelector?.(".tl-target");
              const curNode = curSum.querySelector?.(".tl-node");
              const nextNode = nextSum.querySelector?.(".tl-node");
              const curBadge = curLine?.querySelector?.(".tl-badge");
              const nextBadge = nextLine?.querySelector?.(".tl-badge");
              const sameStepHeader = !!(
                curLine && nextLine &&
                curNode && nextNode && curNode.innerHTML === nextNode.innerHTML &&
                curVerb && nextVerb && curVerb.textContent === nextVerb.textContent &&
                !!curTarget === !!nextTarget && (!curTarget || curTarget.textContent === nextTarget.textContent) &&
                !!curBadge === !!nextBadge && (!curBadge || curBadge.outerHTML === nextBadge.outerHTML)
              );
              if (sameStepHeader) {
                const curDur = curLine.querySelector?.(".tl-dur");
                const nextDur = nextLine.querySelector?.(".tl-dur");
                const curChev = curLine.querySelector?.(".tl-chev");
                if (curDur && nextDur) {
                  const nStarted = nextDur.dataset?.startedAt || "";
                  if (!curDur.dataset?.startedAt || curDur.dataset.startedAt !== nStarted) {
                    if (nStarted) curDur.dataset.startedAt = nStarted;
                    else delete curDur.dataset.startedAt;
                    if (curDur.textContent !== nextDur.textContent) curDur.textContent = nextDur.textContent;
                  }
                } else if (nextDur && !curDur) {
                  curLine.insertBefore(nextDur, curChev || null);
                } else if (!nextDur && curDur) {
                  curDur.remove();
                }
                const curWh = curSum.querySelector?.(".tl-whisper");
                const nextWh = nextSum.querySelector?.(".tl-whisper");
                if (curWh && nextWh) {
                  if (curWh.textContent !== nextWh.textContent) curWh.textContent = nextWh.textContent;
                  curWh.hidden = !!nextWh.hidden;
                } else if (nextWh && !curWh) {
                  curSum.querySelector?.(".tl-main")?.appendChild?.(nextWh);
                } else if (!nextWh && curWh) {
                  curWh.remove();
                }
              } else {
                curSum.innerHTML = nextSum.innerHTML;
              }
            }
            const curBody = curDet.querySelector?.(".tl-detail");
            const nextBody = nextDet.querySelector?.(".tl-detail");
            if (curBody && nextBody && curBody.innerHTML !== nextBody.innerHTML) {
              curBody.innerHTML = nextBody.innerHTML;
              dirtyNodes?.push(curBody);
            }
            if ((curOpen || nextDet.open) && !curClosing && !curDet.open) {
              setDetailsOpenProgrammatic(curDet, true);
            }
          } else if (curEl.innerHTML !== nextEl.innerHTML) {
            cancelStepDetAnim(curDet);
            curEl.innerHTML = nextEl.innerHTML;
            dirtyNodes?.push(curEl);
          }
        }
      } else {
        curInner.insertBefore(nextEl, cursor || null);
        keepSet.add(nextEl);
        dirtyNodes?.push(nextEl);
      }
    }
    for (const ch of Array.from(curInner.children)) {
      if (!keepSet.has(ch)) {
        cancelStepDetAnim(ch.querySelector?.("details.tl-step-det"));
        ch.remove();
      }
    }
    return true;
  }
  function patchCapsuleInPlace(curCap, nextCap, animateNew, dirtyNodes = null) {
    if (!curCap || !nextCap || typeof curCap.querySelector !== "function") return false;
    if (curCap.dataset && nextCap.dataset) {
      if (nextCap.dataset.capsule !== undefined) curCap.dataset.capsule = nextCap.dataset.capsule;
      if (nextCap.dataset.segKey !== undefined) curCap.dataset.segKey = nextCap.dataset.segKey;
      if (nextCap.dataset.anchorKey !== undefined) curCap.dataset.anchorKey = nextCap.dataset.anchorKey;
    }
    const wasLive = curCap.classList.contains("is-live");
    const nextLive = nextCap.classList.contains("is-live");
    const nextWaiting = nextCap.classList.contains("is-waiting");
    const nextInterrupted = nextCap.classList.contains("is-interrupted");
    const nextExpanded = nextCap.classList.contains("is-expanded");
    curCap.classList.toggle("is-live", nextLive);
    curCap.classList.toggle("is-waiting", nextWaiting);
    curCap.classList.toggle("is-done", !nextLive);
    curCap.classList.toggle("is-interrupted", nextInterrupted);
    curCap.classList.toggle("is-expanded", nextExpanded);
    const curHead = curCap.querySelector(":scope > .tl-cap-head");
    const nextHead = nextCap.querySelector(":scope > .tl-cap-head");
    if (curHead && nextHead) {
      if (curHead.dataset && nextHead.dataset && nextHead.dataset.toggleCapsule !== undefined) {
        curHead.dataset.toggleCapsule = nextHead.dataset.toggleCapsule;
      }
      curHead.setAttribute("aria-expanded", nextExpanded ? "true" : "false");
      const nextHeadTitle = nextHead.getAttribute?.("title") || "";
      if (nextHeadTitle) curHead.setAttribute("title", nextHeadTitle);
      else curHead.removeAttribute?.("title");
      const curIco = curHead.querySelector(".tl-cap-ico");
      const nextIco = nextHead.querySelector(".tl-cap-ico");
      if (curIco && nextIco && curIco.innerHTML !== nextIco.innerHTML) curIco.innerHTML = nextIco.innerHTML;
      const curMain = curHead.querySelector(".tl-cap-main");
      const nextMain = nextHead.querySelector(".tl-cap-main");
      if (curMain && nextMain) {
        const curShim = curMain.querySelector(".shimmer-phrase");
        const nextShim = nextMain.querySelector(".shimmer-phrase");
        if (wasLive && nextLive && curShim && nextShim) {
          // Keep the exact .shimmer-phrase node alive so GPU shimmer never resets mid-stream.
          if (curShim.textContent !== nextShim.textContent) curShim.textContent = nextShim.textContent;
          const curSum = curMain.querySelector(".tl-cap-summary");
          const nextSum = nextMain.querySelector(".tl-cap-summary");
          if (nextSum && curSum) {
            if (curSum.className !== nextSum.className) curSum.className = nextSum.className;
            if (curSum.textContent !== nextSum.textContent) curSum.textContent = nextSum.textContent;
            const nextTitle = nextSum.getAttribute?.("title") || "";
            const curTitle = curSum.getAttribute?.("title") || "";
            if (curTitle !== nextTitle) {
              if (nextTitle) curSum.setAttribute("title", nextTitle);
              else curSum.removeAttribute?.("title");
            }
          } else if (nextSum && !curSum) {
            curMain.appendChild(nextSum);
          } else if (!nextSum && curSum) {
            curSum.remove();
          }
          const curWarn = curMain.querySelector(".tl-done-warn");
          const nextWarn = nextMain.querySelector(".tl-done-warn");
          if (nextWarn && curWarn) {
            if (curWarn.textContent !== nextWarn.textContent) curWarn.textContent = nextWarn.textContent;
          } else if (nextWarn && !curWarn) {
            curMain.appendChild(nextWarn);
          } else if (!nextWarn && curWarn) {
            curWarn.remove();
          }
        } else if (curMain.innerHTML !== nextMain.innerHTML) {
          curMain.innerHTML = nextMain.innerHTML;
        }
      }
      const curRight = curHead.querySelector(".tl-cap-right");
      const nextRight = nextHead.querySelector(".tl-cap-right");
      if (curRight && nextRight) {
        const curDur = curRight.querySelector(".tl-cap-dur");
        const nextDur = nextRight.querySelector(".tl-cap-dur");
        const curChev = curRight.querySelector(".tl-chev");
        if (nextDur && curDur) {
          if (nextDur.dataset?.durFor !== undefined && curDur.dataset) curDur.dataset.durFor = nextDur.dataset.durFor;
          const nStarted = nextDur.dataset?.startedAt || "";
          if (curDur.dataset?.startedAt && curDur.dataset.startedAt === nStarted) {
            // Timer is already ticking smoothly on curDur; avoid overwriting text on every poll.
          } else {
            if (nStarted) curDur.dataset.startedAt = nStarted;
            else delete curDur.dataset.startedAt;
            if (curDur.textContent !== nextDur.textContent) curDur.textContent = nextDur.textContent;
          }
        } else if (nextDur && !curDur && curChev) {
          curRight.insertBefore(nextDur, curChev);
        } else if (!nextDur && curDur && curChev) {
          curDur.remove();
        } else if (curRight.innerHTML !== nextRight.innerHTML) {
          curRight.innerHTML = nextRight.innerHTML;
        }
      }
    }
    const curVp = curCap.querySelector(":scope > .tl-ticker-shell .tl-ticker-viewport");
    const nextVp = nextCap.querySelector(":scope > .tl-ticker-shell .tl-ticker-viewport");
    if (curVp && nextVp && curVp.dataset && nextVp.dataset && nextVp.dataset.toggleCapsule !== undefined) {
      curVp.dataset.toggleCapsule = nextVp.dataset.toggleCapsule;
    }
    if (curVp && nextVp && nextLive) {
      const existingRows = new Map();
      for (const row of Array.from(curVp.children)) {
        const sid = row.dataset?.stepId || "";
        if (sid) existingRows.set(sid, row);
      }
      const nextRows = Array.from(nextVp.children);
      const keepRows = new Set();
      let rCur = curVp.firstElementChild;
      for (const nr of nextRows) {
        const sid = nr.dataset?.stepId || "";
        const er = sid ? existingRows.get(sid) : null;
        if (er) {
          keepRows.add(er);
          if (er !== rCur) curVp.insertBefore(er, rCur || null);
          else rCur = rCur.nextElementSibling;
          const ageCls = Array.from(nr.classList).find((c) => c.startsWith("age-")) || "age-0";
          er.classList.remove("age-0", "age-1", "age-2");
          er.classList.add(ageCls);
          if (er.innerHTML !== nr.innerHTML) er.innerHTML = nr.innerHTML;
        } else {
          nr.classList.remove("is-entering");
          curVp.insertBefore(nr, rCur || null);
          keepRows.add(nr);
          if (animateNew) markNodeEntering(nr);
        }
      }
      for (const row of Array.from(curVp.children)) {
        if (!keepRows.has(row)) row.remove();
      }
    }
    const curRailShell = curCap.querySelector(":scope > .tl-rail-shell");
    if (curRailShell) {
      curRailShell.inert = !nextExpanded;
      if (nextExpanded) curRailShell.removeAttribute?.("inert");
      else curRailShell.setAttribute?.("inert", "");
    }
    const curRail = curCap.querySelector(":scope > .tl-rail-shell .tl-rail-inner");
    const nextRail = nextCap.querySelector(":scope > .tl-rail-shell .tl-rail-inner");
    if (curRail && nextRail) {
      // A rail can keep its anchor while changing from inline steps to
      // a history block, or back after the block has loaded.
      for (const attr of ["data-lazy-turn", "data-lazy-work", "data-work-from", "data-work-to"]) {
        const value = nextRail.getAttribute(attr);
        if (value == null) curRail.removeAttribute(attr);
        else curRail.setAttribute(attr, value);
      }
      patchTlRailInPlace(curRail, nextRail, dirtyNodes);
    }
    return true;
  }
  function stampAssistantRawBlocks(node) {
    if (!node || !node.classList?.contains?.("assistant")) return;
    if (typeof node.innerHTML === "string") node._rawInnerHtml = node.innerHTML;
    if (!node.children) return;
    for (const ch of Array.from(node.children)) stampRawBlockTree(ch);
  }
  function patchAssistantContentInPlace(curEl, nextEl, dirtyNodes = null, animateNew = false) {
    if (!curEl || !nextEl) return false;
    const nextRaw = nextEl.innerHTML;
    if (curEl._rawInnerHtml !== undefined && curEl._rawInnerHtml === nextRaw) {
      return true;
    }
    const curKids = curEl.children ? Array.from(curEl.children) : null;
    const nextKids = nextEl.children ? Array.from(nextEl.children) : null;
    const hasOnlyElemChildren = (node, kids) => {
      if (!kids) return false;
      if (!node.childNodes) return true;
      for (const n of node.childNodes) {
        if (n.nodeType !== 1) return false;
      }
      return true;
    };
    const canBlockPatch = !!(
      curKids && nextKids &&
      curKids.length > 0 && nextKids.length > 0 &&
      typeof curEl.appendChild === "function" &&
      hasOnlyElemChildren(curEl, curKids) &&
      hasOnlyElemChildren(nextEl, nextKids) &&
      curKids.every((c) => typeof c.outerHTML === "string" && (c._rawOuterHtml !== undefined || c.outerHTML !== "")) &&
      nextKids.every((c) => typeof c.outerHTML === "string" && c.outerHTML !== "")
    );
    if (!canBlockPatch) {
      if (curEl.innerHTML !== nextRaw) {
        curEl.innerHTML = nextRaw;
        stampAssistantRawBlocks(curEl);
        dirtyNodes?.push(curEl);
      }
      return true;
    }
    patchAssistantBlocksFrom(curEl, 0, nextKids, dirtyNodes, !!animateNew);
    curEl._rawInnerHtml = nextRaw;
    return true;
  }
  function patchTurnInPlace(curTurn, nextTurn, animateNew, el = null, patchDirty = null) {
    if (!curTurn || !nextTurn || !curTurn.children || !nextTurn.children || typeof curTurn.insertBefore !== "function") return false;
    const dirtyNodes = patchDirty?.nodes || null;
    curTurn.dataset.turnStatus = nextTurn.dataset.turnStatus || "";
    const curByKey = new Map();
    const curByAnchor = new Map();
    const curChildren = Array.from(curTurn.children);
    for (const ch of curChildren) {
      const k = ch.dataset?.segKey || "";
      if (k && !curByKey.has(k)) curByKey.set(k, ch);
      const ak = ch.dataset?.anchorKey || "";
      if (ak && !curByAnchor.has(ak)) curByAnchor.set(ak, ch);
    }
    const nextChildren = Array.from(nextTurn.children);
    const nextAnchors = new Set();
    for (const nc of nextChildren) {
      const nak = nc.dataset?.anchorKey || "";
      if (nak) nextAnchors.add(nak);
    }
    const fallbackCapByNext = new Map();
    if (el?._animateEarlierPrepend) {
      for (const liveFlag of [true, false]) {
        const unmatchedCur = curChildren.filter((ch) =>
          ch.classList?.contains?.("tl-capsule")
          && ch.classList.contains("is-live") === liveFlag
          && !(ch.dataset?.anchorKey && nextAnchors.has(ch.dataset.anchorKey))
        );
        const unmatchedNext = nextChildren.filter((nc) =>
          (nc.dataset?.segKey || "").startsWith("cap:")
          && nc.classList?.contains?.("tl-capsule")
          && nc.classList.contains("is-live") === liveFlag
          && !(nc.dataset?.anchorKey && curByAnchor.has(nc.dataset.anchorKey))
        );
        const pairs = Math.min(unmatchedCur.length, unmatchedNext.length);
        for (let pi = 0; pi < pairs; pi++) {
          fallbackCapByNext.set(
            unmatchedNext[unmatchedNext.length - 1 - pi],
            unmatchedCur[unmatchedCur.length - 1 - pi]
          );
        }
      }
    }
    const kept = new Set();
    let cursor = curTurn.firstElementChild;
    for (const nextChild of nextChildren) {
      const k = nextChild.dataset?.segKey || "";
      const ak = nextChild.dataset?.anchorKey || "";
      let curChild = ak ? curByAnchor.get(ak) : null;
      if (curChild && kept.has(curChild)) curChild = null;
      if (!curChild && fallbackCapByNext.has(nextChild)) {
        const fb = fallbackCapByNext.get(nextChild);
        if (fb && !kept.has(fb)) {
          curChild = fb;
          el._mutatedPrependNodes?.add?.(fb);
        }
      }
      if (!curChild && k) {
        const byK = curByKey.get(k);
        const byKAnchor = byK?.dataset?.anchorKey || "";
        const allowReuseByKey = !el?._animateEarlierPrepend || !ak || !byKAnchor || byKAnchor === ak;
        if (byK && !kept.has(byK) && allowReuseByKey && (!byKAnchor || !nextAnchors.has(byKAnchor) || (ak && byKAnchor === ak))) {
          curChild = byK;
        }
      }
      if (curChild) {
        kept.add(curChild);
        // Keep anchored replies in place: reinsertion reloads their iframes. Skipped
        // siblings are either moved on their own turn (even if renumbered) or removed below.
        while (cursor && cursor !== curChild && !nextAnchors.has(cursor.dataset?.anchorKey)) {
          cursor = cursor.nextElementSibling;
        }
        if (curChild !== cursor) moveKeyedRow(curTurn, curChild, cursor);
        else cursor = cursor.nextElementSibling;
        const sameLine = !ak || curChild.dataset?.anchorKey === ak; // its files too, which the prompt key leaves out
        if (curChild.dataset && nextChild.dataset) {
          if (k) curChild.dataset.segKey = k;
          if (ak) curChild.dataset.anchorKey = ak;
          if (nextChild.dataset.compactKey !== undefined) curChild.dataset.compactKey = nextChild.dataset.compactKey;
        }
        if (k === "u") {
          const curPk = curChild.dataset?.promptKey || curChild.querySelector?.("[data-prompt-key]")?.dataset?.promptKey || "";
          const nextPk = nextChild.dataset?.promptKey || nextChild.querySelector?.("[data-prompt-key]")?.dataset?.promptKey || "";
          if (curPk && curPk === nextPk && sameLine) {
            const curFold = curChild.classList?.contains?.("is-task-fold") ? curChild : curChild.querySelector?.(".msg.user.is-task-fold");
            const nextFold = nextChild.classList?.contains?.("is-task-fold") ? nextChild : nextChild.querySelector?.(".msg.user.is-task-fold");
            if (curFold && nextFold) {
              const curExp = curFold.classList.contains("is-expanded");
              const nextExp = nextFold.classList.contains("is-expanded");
              if (curExp && !nextExp && el?._taskBriefManualState !== "expanded") {
                curFold.classList.remove("is-expanded");
                curFold.querySelector?.(".wd-task-fold-head")?.setAttribute?.("aria-expanded", "false");
                clearStartupCapAfterCollapse(el, curFold);
              } else if (!curExp && nextExp && patchDirty) {
                patchDirty.promptChanged = true;
              }
            } else if (patchDirty && el?._expandedPromptKeys?.has?.(curPk) && !curChild.classList?.contains?.("is-expanded")) {
              patchDirty.promptChanged = true;
            }
            continue;
          }
          if (curChild.outerHTML !== nextChild.outerHTML) {
            curChild.replaceWith(nextChild);
            kept.delete(curChild);
            kept.add(nextChild);
            dirtyNodes?.push(nextChild);
            if (patchDirty) patchDirty.promptChanged = true;
          }
        } else if (k.startsWith("cap:") && [curChild, nextChild].every((c) => c.classList?.contains?.("tl-capsule") && !c.classList.contains("is-solo"))) {
          if (el?._animateEarlierPrepend && curChild.classList.contains("is-expanded")) {
            const curFirstStep = curChild.querySelector?.(".tl-rail-inner")?.firstElementChild;
            const nextFirstStep = nextChild.querySelector?.(".tl-rail-inner")?.firstElementChild;
            const curFK = curFirstStep?.dataset?.stepId || curFirstStep?.dataset?.groupId || "";
            const nextFK = nextFirstStep?.dataset?.stepId || nextFirstStep?.dataset?.groupId || "";
            if (curFK !== nextFK) {
              el._mutatedPrependNodes?.add?.(curChild);
            }
          }
          patchCapsuleInPlace(curChild, nextChild, animateNew, dirtyNodes);
        } else if (k.startsWith("cmp:") && curChild.classList?.contains?.("compact-sep") && nextChild.classList?.contains?.("compact-sep")) {
          const curOpen = !!curChild.open;
          const curSum = curChild.querySelector?.("summary.compact-sep-sum");
          const nextSum = nextChild.querySelector?.("summary.compact-sep-sum");
          if (curSum && nextSum && curSum.innerHTML !== nextSum.innerHTML) curSum.innerHTML = nextSum.innerHTML;
          const curBody = curChild.querySelector?.(".compact-sep-body");
          const nextBody = nextChild.querySelector?.(".compact-sep-body");
          if (curBody && nextBody && curBody.innerHTML !== nextBody.innerHTML) {
            curBody.innerHTML = nextBody.innerHTML;
            dirtyNodes?.push(curBody);
          }
          if (curOpen) {
            setDetailsOpenProgrammatic(curChild, true);
          }
        } else if ((k.startsWith("rty:") || k.startsWith("err:")) && curChild.classList?.contains?.("tl-sys-note") && nextChild.classList?.contains?.("tl-sys-note")) {
          if (curChild.className !== nextChild.className) curChild.className = nextChild.className;
          const nextSysNote = nextChild.getAttribute?.("data-sys-note") || "";
          if (nextSysNote) curChild.setAttribute("data-sys-note", nextSysNote);
          else curChild.removeAttribute?.("data-sys-note");
          const nextErrState = nextChild.getAttribute?.("data-api-err-state") || "";
          if (nextErrState) curChild.setAttribute("data-api-err-state", nextErrState);
          else curChild.removeAttribute?.("data-api-err-state");
          const nextTitle = nextChild.getAttribute?.("title") || "";
          if ((curChild.getAttribute?.("title") || "") !== nextTitle) {
            if (nextTitle) curChild.setAttribute("title", nextTitle);
            else curChild.removeAttribute?.("title");
          }
          if (curChild.innerHTML !== nextChild.innerHTML) {
            curChild.innerHTML = nextChild.innerHTML;
          }
        } else if (k.startsWith("rep:") && curChild.classList?.contains?.("assistant") && nextChild.classList?.contains?.("assistant")) {
          curChild.classList.toggle("is-interim", nextChild.classList.contains("is-interim"));
          patchAssistantContentInPlace(curChild, nextChild, dirtyNodes, !!animateNew);
        } else if (k.startsWith("task:")) { // the same proposal stands as it is: its brief open, its picker in use (taskSig)
          if (curChild.dataset.sig !== nextChild.dataset.sig) {
            curChild.dataset.sig = nextChild.dataset.sig;
            curChild.className = nextChild.className; // answered, it is a line
            curChild.innerHTML = nextChild.innerHTML;
            dirtyNodes?.push(curChild);
          }
        } else if (curChild.className === nextChild.className) {
          if (curChild.innerHTML !== nextChild.innerHTML) {
            curChild.innerHTML = nextChild.innerHTML;
            dirtyNodes?.push(curChild);
          }
        } else {
          curChild.replaceWith(nextChild);
          kept.delete(curChild);
          kept.add(nextChild);
          if (nextChild.classList?.contains?.("assistant")) stampAssistantRawBlocks(nextChild);
          dirtyNodes?.push(nextChild);
        }
      } else {
        curTurn.insertBefore(nextChild, cursor || null);
        kept.add(nextChild);
        if (nextChild.classList?.contains?.("assistant")) stampAssistantRawBlocks(nextChild);
        dirtyNodes?.push(nextChild);
        if (k === "u" && patchDirty) patchDirty.promptChanged = true;
        if (patchDirty?.earlierNodes) patchDirty.earlierNodes.push(nextChild);
        if (animateNew) {
          if (nextChild.classList?.contains?.("assistant") && nextChild.children?.length >= 2) {
            markAssistantBubbleReveal(nextChild);
          } else {
            markNodeEntering(nextChild);
          }
        }
      }
    }
    for (const ch of Array.from(curTurn.children)) {
      if (!kept.has(ch)) ch.remove();
    }
    return true;
  }

  function alignForwardTurnOverlap(oldIds, turnIds, allowTargetOffset = false) {
    if (!oldIds?.length || !turnIds?.length) return null;
    if (allowTargetOffset) {
      const pos = turnIds.indexOf(oldIds[0]);
      if (pos >= 0 && pos + oldIds.length <= turnIds.length && oldIds.every((id, idx) => turnIds[pos + idx] === id)) {
        return { dropHead: 0, targetStart: pos };
      }
    } else if (turnIds.length >= oldIds.length && oldIds.every((id, idx) => turnIds[idx] === id)) {
      return { dropHead: 0, targetStart: 0 };
    }
    const firstNewIdxInOld = oldIds.indexOf(turnIds[0]);
    if (firstNewIdxInOld > 0) {
      const overlap = oldIds.length - firstNewIdxInOld;
      if (overlap <= turnIds.length && oldIds.slice(firstNewIdxInOld).every((id, k) => turnIds[k] === id)) {
        return { dropHead: firstNewIdxInOld, targetStart: 0 };
      }
    } else if (oldIds.length >= 2 && turnIds.length >= 2) {
      const secondInOld = oldIds.indexOf(turnIds[1]);
      if (secondInOld >= 1) {
        const drop = secondInOld - 1;
        const overlap = oldIds.length - drop;
        if (overlap >= 2 && overlap <= turnIds.length && oldIds.slice(secondInOld).every((id, k) => turnIds[1 + k] === id)) {
          return { dropHead: drop, targetStart: 0 };
        }
      }
    }
    return null;
  }
  function appendStreamTurns(el, blocksSlice, hydrateTargets) {
    if (!blocksSlice.length) return true;
    const appended = parseHtmlNodes(blocksSlice.join(""));
    if (appended && appended.length && typeof el.appendChild === "function") {
      for (const node of appended) {
        for (const a of node.querySelectorAll?.(".msg.assistant") || []) stampAssistantRawBlocks(a);
        el.appendChild(node);
        hydrateTargets?.push(node);
        const multiAsst = node.classList?.contains?.("turn") && node.children?.length
          ? Array.from(node.children).filter((c) => c.classList?.contains?.("assistant") && c.children?.length >= 2)
          : [];
        const segNodes = multiAsst.length ? Array.from(node.children).filter((c) => !c.classList?.contains?.("msg-acts")) : [];
        if (multiAsst.length && segNodes.length <= 3) {
          for (const seg of segNodes) {
            if (seg.classList?.contains?.("assistant") && seg.children?.length >= 2) {
              markAssistantBubbleReveal(seg);
            } else {
              markNodeEntering(seg);
            }
          }
        } else {
          markNodeEntering(node);
        }
      }
      return true;
    }
    el.insertAdjacentHTML("beforeend", blocksSlice.join(""));
    return false;
  }

  function buildThreadSigContext(el, groups, msgs, opts) {
    const { fullTask, cwd, home, tlState, foldEnabled, showThinking, liveCtx, awaitingFirstProgress, canAutoExpandBrief } = opts;
    if (tlState && !tlState._sigId) tlState._sigId = ++_tlStateSigSeq;
    const lang = typeof curLang === "function" ? curLang() : "";
    const extKey = el?.id === "x-thread" ? (extCur || "") : "";
    const renderCtxSig = [
      el?.id || "",
      extKey,
      lang,
      foldEnabled ? "1" : "0",
      showThinking ? "1" : "0",
      liveCtx?.isEnded ? "1" : "0",
      cwd || "",
      home || "",
      opts.outputMachine ?? "-",
      tlState?._sigId || 0,
      opts.msgActs ? "acts:" + localCalendarDayKey(Date.now()) : "", // sepTime's 今天/昨天 rolls over at midnight
      opts.forkActs ? "fork" : "",
      opts.splitActs ? "split" : "",
      (opts.subRows || []).map((s) => s.id + "=" + s.name).join(","), // a message to one of them names it
    ].join("\u001e");

    let lastRealUserIdx = -1;
    const hasWrapUpAsk = groups.some((g) => g?.wrap?.msg?.name === "wrap_up");
    if (hasWrapUpAsk && Array.isArray(msgs)) {
      for (let i = msgs.length - 1; i >= 0; i--) {
        const m = msgs[i];
        if (m && m.kind === "user") {
          lastRealUserIdx = i;
          break;
        }
      }
    }

    let openStepByTurn = null;
    const openStepIds = tlState?.openStepIds;
    if (openStepIds && openStepIds.size > 0) {
      for (const sid of openStepIds) {
        const m = SYNTH_STEP_ID_RE.exec(String(sid));
        if (m) {
          if (!openStepByTurn) openStepByTurn = new Map();
          let arr = openStepByTurn.get(m[1]);
          if (!arr) { arr = []; openStepByTurn.set(m[1], arr); }
          arr.push(sid);
        }
      }
    }

    let openGroupByTurn = null;
    let openGroupByStepId = null;
    const openGroupIds = tlState?.openGroupIds;
    if (openGroupIds && openGroupIds.size > 0) {
      for (const gid of openGroupIds) {
        const s = String(gid);
        if (!s.startsWith("grp:")) continue;
        const lastColon = s.lastIndexOf(":");
        if (lastColon <= 4) continue;
        const baseSid = s.slice(4, lastColon);
        if (!openGroupByStepId) openGroupByStepId = new Map();
        let bySid = openGroupByStepId.get(baseSid);
        if (!bySid) { bySid = []; openGroupByStepId.set(baseSid, bySid); }
        bySid.push(s);
        const m = SYNTH_STEP_ID_RE.exec(baseSid);
        if (m) {
          if (!openGroupByTurn) openGroupByTurn = new Map();
          let arr = openGroupByTurn.get(m[1]);
          if (!arr) { arr = []; openGroupByTurn.set(m[1], arr); }
          arr.push(s);
        }
      }
    }

    const expPrompts = el?._expandedPromptKeys;
    const expandedPromptByTurn = new Map();
    for (const key of expPrompts || []) expandedPromptByTurn.set(key.slice(0, key.lastIndexOf(":")), key);

    let firstUserTurnId = "";
    for (let i = 0; i < groups.length; i++) {
      if (groups[i]?.user) { firstUserTurnId = groups[i].id; break; }
    }
    const fullTaskSig = fullTask ? `${fullTask.length}:${tlHash32(fullTask)}` : "";
    // All a turn's signature reads besides the turn itself and, for the last, the live context: the same, a kept
    // turn's signature stands (buildTurnRenderSig).
    const setKey = (s) => (s?.size ? Array.from(s).join("\u001f") : "");
    const epoch = [renderCtxSig, tlState?.pickN || 0, setKey(openStepIds),
      setKey(openGroupIds), setKey(el?._openCompactKeys), setKey(expPrompts), el?._taskBriefManualState || "",
      canAutoExpandBrief ? 1 : 0, fullTaskSig, firstUserTurnId, lastRealUserIdx, opts.cards?.key || ""].join("\u001e");
    return {
      epoch,
      cards: opts.cards,
      renderCtxSig,
      tlState,
      liveCtx,
      awaitingFirstProgress: !!awaitingFirstProgress,
      canAutoExpandBrief: !!canAutoExpandBrief,
      fullTaskSig,
      firstUserTurnId,
      taskBriefManualState: el?._taskBriefManualState || "",
      openCompactKeys: el?._openCompactKeys || null,
      lastRealUserIdx,
      openStepIds: openStepIds && openStepIds.size > 0 ? openStepIds : null,
      openStepByTurn,
      openGroupByTurn,
      openGroupByStepId,
      expandedPromptByTurn,
    };
  }

  // A turn not the last keeps its signature while sigCtx.epoch stands; signed off a draw (later, by a backfill,
  // its sets maybe changed since sigCtx), unkept.
  function buildTurnRenderSig(turn, sigCtx, offDraw = false) {
    const memo = turn.isLastTurn || offDraw ? null : turnMemo(turn);
    if (memo && memo.epoch === sigCtx.epoch) return memo.sig;
    const {
      cards,
      renderCtxSig,
      tlState,
      liveCtx,
      awaitingFirstProgress,
      canAutoExpandBrief,
      fullTaskSig,
      firstUserTurnId,
      taskBriefManualState,
      openCompactKeys,
      lastRealUserIdx,
      openStepIds,
      openStepByTurn,
      openGroupByTurn,
      openGroupByStepId,
      expandedPromptByTurn,
    } = sigCtx;
    // The last turn's final reply forks only once the turn is over (liveTurnOpen, as canFork reads it): redraw it when that changes.
    const parts = [renderCtxSig, turnDataHash(turn), turn.isLastTurn ? (liveTurnOpen(liveCtx) ? "L1w" : "L1") : "L0"];
    let hasActiveSteps = false;
    let compactSeq = 0;
    let apiErrSeq = 0;
    const segs = turn.segments || [];
    for (let si = 0; si < segs.length; si++) {
      const seg = segs[si];
      if (seg.kind === "steps") {
        if (seg.status === "active") hasActiveSteps = true;
        const pick = tlRowPick(tlState, seg), capState = pick === undefined ? "" : pick ? "o" : "c";
        if (capState) parts.push(`s${si}:${capState}`);
      } else if (seg.kind === "compaction") {
        const ck = `${turn.id}:cmp:${compactSeq++}`;
        if (openCompactKeys?.has?.(ck)) parts.push(`cm:${ck}`);
      } else if (seg.kind === "api-error") {
        const ek = `${turn.id}:err:${apiErrSeq++}`;
        if (openCompactKeys?.has?.(ek)) parts.push(`em:${ek}`);
      }
    }
    if (turn.wrap?.msg?.name === "wrap_up") {
      parts.push(`wu:${turn.wrap.index < lastRealUserIdx ? "1" : "0"}${wrapClosed(turn.wrap.msg) ? "c" : ""}`);
    }
    if (cards) parts.push("cd:" + hashField((turn.isLastTurn ? cards.running + cards.asks : "") + (cards.tasks.get(turn) || "")));
    if (turn.isLastTurn) {
      parts.push(
        awaitingFirstProgress ? "B1" : "B0",
        liveCtx?.isLiveWorking ? "W1" : "W0",
        liveCtx?.isRetrying ? "R1" : "R0"
      );
      if (hasActiveSteps && liveCtx?.liveTail) parts.push(`lt:${liveCtx.liveTail}`);
    }
    if (turn.user) {
      if (turn.id === firstUserTurnId) {
        parts.push(canAutoExpandBrief ? "A1" : "A0", `mb:${taskBriefManualState}`, `ft:${fullTaskSig}`);
      }
      const expanded = expandedPromptByTurn.get(turn.id);
      if (expanded) parts.push("ep:" + expanded);
    }
    parts.push(turnMsgsFp(turn));
    if (openStepIds || openGroupByTurn || openGroupByStepId) {
      let stepHits = null;
      let groupHits = null;
      const addStep = (v) => { if (!stepHits) stepHits = new Set(); stepHits.add(v); };
      const addGroup = (v) => { if (!groupHits) groupHits = new Set(); groupHits.add(v); };
      const synSteps = openStepByTurn?.get(turn.id);
      if (synSteps) for (let i = 0; i < synSteps.length; i++) addStep(synSteps[i]);
      const synGroups = openGroupByTurn?.get(turn.id);
      if (synGroups) for (let i = 0; i < synGroups.length; i++) addGroup(synGroups[i]);
      const rawItems = turn.rawItems || [];
      for (let i = 0; i < rawItems.length; i++) {
        const sid = rawItems[i]?.msg?.step_id;
        if (!sid) continue;
        if (openStepIds?.has(sid)) addStep(sid);
        const gArr = openGroupByStepId?.get(sid);
        if (gArr) for (let j = 0; j < gArr.length; j++) addGroup(gArr[j]);
      }
      if (stepHits) parts.push("os:" + Array.from(stepHits).sort().join(","));
      if (groupHits) parts.push("og:" + Array.from(groupHits).sort().join(","));
    }
    const sig = parts.join("\u001d");
    if (memo) Object.assign(memo, { epoch: sigCtx.epoch, sig });
    return sig;
  }

  function renderTurnBlockWithFlags(turn, msgs, el, renderOpts) {
    renderOpts.hasRunningStep = false;
    renderOpts.hasTimedRunningStep = false;
    const html = renderTurnBlock(turn, msgs, el, renderOpts);
    const flags = (renderOpts.hasRunningStep ? 1 : 0) | (renderOpts.hasTimedRunningStep ? 2 : 0);
    return { html, flags };
  }

  // A worker's todos as extractWorkerTodos reads them (its latest plan message, else the server's plan), the plan
  // looked for only from the first message changed since the last draw (from) on: one found before that stands.
  function threadTodos(el, msgs, from) {
    const lang = typeof curLang === "function" ? curLang() : "", p = el._plan;
    const stop = from > 0 && p && p.at < from && p.lang === lang ? from : 0;
    for (let i = msgs.length - 1; i >= stop; i--) {
      const todos = parseWorkerTodoMsg(msgs[i]);
      if (todos) return (el._plan = { at: i, todos, lang }).todos;
    }
    if (!stop) el._plan = { at: -1, todos: null, lang };
    return el._plan.todos || (el._serverPlan ? parseWorkerTodoMsg(el._serverPlan) : null);
  }

  function syncThreadRunFlags(el, runFlags, startIdx, isEnded) {
    let anyRunning = false;
    let anyTimed = false;
    if (!isEnded && Array.isArray(runFlags)) {
      for (let i = startIdx; i < runFlags.length; i++) {
        const f = runFlags[i] || 0;
        if (f & 1) anyRunning = true;
        if (f & 2) anyTimed = true;
      }
    }
    el._hasRunningStep = anyRunning;
    el._hasTimedLiveDur = anyTimed;
    if (anyTimed) syncTlLiveTicker(el);
    else stopTlLiveTicker(el);
  }

  function drawThread(msgs, el = $("#thread"), empty = tx("detail.emptyThread", "还没有对话。发一条消息开始吧。"), drawOpts = null) {
    const reading = el._reading;
    if (reading) msgs = reading.messages;
    // Render the local first turn without changing the stream's patch offsets.
    if (el._opening && msgs[0] !== el._opening.msg) msgs = [el._opening.msg, ...msgs];
    const wasChunking = !!el._chunking;
    const wasBackfilling = !!el._backfilling;
    const prevChunkState = wasChunking ? el._chunkState : null;
    const cancelChunking = () => {
      clearTimeout(el._chunkTimer);
      el._chunkTimer = 0;
      el._chunking = false;
      el._backfilling = false;
      el._startBackfill = null;
      el._fillViewportTail = null;
      el._chunkState = null;
    };
    const hadSkelEl = !!el.querySelector?.(".thread-skel");
    const hadSkel = !!(drawOpts?.revealFromSkel && hadSkelEl);
    const skelOpacity = hadSkel ? captureWdSkelOpacity(el) : "";
    const hadStartup = !!(drawOpts?.revealFromSkel && el.id === "wd-thread" && !hadSkel && !el._blocks && !wasChunking && (el.querySelector?.(".wd-startup-note") || el.querySelector?.(".wd-startup-fallback")));
    const hadStartupInitialBrief = !!(hadStartup && el.querySelector?.('.msg.user.is-task-fold[data-initial-task="1"]'));
    const hadColdWait = !!(drawOpts?.revealFromSkel && el.id === "wd-thread" && (el._awaitingLoad || el.classList?.contains?.("is-switching-load")));
    let shouldReveal = hadSkel || hadStartup || hadColdWait;
    const wasStartupBriefOpen = !!el._startupBriefAutoExpanded;
    const skipSyncScroll = !!drawOpts?.skipSyncScroll;
    const rest = el._restore;
    const was = skipSyncScroll ? true : (rest ? !!rest.atBottom : (el._fresh || !el.childElementCount || wasChunking || (nearBottom(el) && !chatLanded(el))));
    if (msgs.length) el._fresh = false;
    // The card beside a personal chat follows its log, an empty one too: back from raw terminal text, its
    // rows once the chat's own messages are in, read again as they change.
    const sessCard = sessCardOf(el);
    if (sessCard) {
      setSessCardRaw(sessCard, false);
      renderSessOverview(sessCard, msgs);
      pokeSessOverview(sessCard);
      syncSessTurnCurSoon(sessCard); // once this draw is on screen
    }
    if (!msgs.length) {
      if (el.id === "thread") syncPlan(null);
      el._grp = null;
      cancelChunking();
      cancelThreadStreamPacer(el);
      el._streamSeenSegs = null;
      stopStreamBottomFollow(el);
      stopTlLiveTicker(el);
      if (el.id === "wd-thread") {
        syncWorkerTodoUI(null);
        const ctx = resolveWorkerContext();
        if (isKnownAgentWorker(ctx)) {
          renderStartupPlaceholder(el, ctx.supW?.task || "");
          return;
        }
      } else if (el.id === "thread" && current) {
        const curAgent = find(current);
        const curW = findWorkerForPane(current, curAgent);
        if (isKnownAgentPane(current, curAgent, curW)) {
          renderStartupPlaceholder(el, curW?.task || "");
          return;
        }
      }
      clearStartupFallback(el);
      cancelBriefAutoCollapse(el);
      el._startupBriefAutoExpanded = false;
      el._hasInitialTaskAtTop = false;
      el.innerHTML = `<div class="thread-empty">${empty}</div>`;
      el._sig = ""; el._dataSigAll = ""; el._rawMsgsSig = ""; el._tailRawSig = ""; el._tailCacheKey = ""; el._blocks = null; el._turnIds = null; el._turnDataSigs = null; el._turnRunFlags = null; el._turnContentKeys = null; el._lazyRuns = null; el._hasRunningStep = false; el._hasTimedLiveDur = false; el._isEnded = false;
      if (el.id === "wd-thread") {
        el._awaitingLoad = false;
        el.classList?.remove?.("is-switching-load");
        if (shouldReveal) triggerWdContentReveal(el, { fromSkel: hadSkel, skelOpacity });
      }
      return;
    }
    if (el.id === "wd-thread") {
      el._awaitingLoad = false;
      el.classList?.remove?.("is-switching-load");
    }
    if (!el._opening) clearStartupFallback(el);
    const wdCtx = el.id === "wd-thread" ? resolveWorkerContext() : null;
    const curPaneObj = el.id === "thread" && current ? find(current) : null;
    const selfChat = !!(curPaneObj && view === "pane" && !isShell() && !isCalicoOwned(curPaneObj));
    // A readable history or outside transcript has the same time and copy bar. Only a
    // source the Hub says can fork gets the branch action, bound to the log drawn.
    const outsideChat = el.id === "x-thread" && view === "ext";
    const msgActs = selfChat || outsideChat;
    const source = selfChat ? curPaneObj : outsideChat ? currentHistory() : null;
    const forkActs = !el._opening && !SIDE_PAGE && !!actsOf(source).fork && !!source.session;
    const splitActs = msgActs && typeof splitPaired === "function" && splitPaired();
    // Give prepended messages negative button numbers so old turns keep their HTML.
    // The live view sliding and a cached page rejoining it leave those numbers alone.
    el._copyBase = msgActs ? (reading?.base ?? -(el._older?.prepended || 0)) : 0;
    el._copyMsgs = msgActs ? msgs : null;
    el._forkSession = forkActs ? source.session : "";
    // Messages can arrive before the pane's actions say fork: the session seen so far, for renderHead to draw again once they do.
    el._forkWait = selfChat && !forkActs ? curPaneObj.session || "" : null;
    const fullTask = wdCtx
      ? (wdCtx.supW?.task || "")
      : (el.id === "thread" && current ? (findWorkerForPane(current, curPaneObj)?.task || "") : "");
    const outside = el.id === "x-thread" && view === "ext" ? outsideReplySession() : null;
    const closed = !curPaneObj && el.id === "thread" && view === "pane" ? fileContextSession() : null;
    const session = outside || curPaneObj || closed;
    el._threadMachine = session ? machineOfPane(session) : undefined;
    let outputMachine;
    if (closed || (selfChat && !isSystemPane(curPaneObj))) outputMachine = el._threadMachine;
    else if (outside) {
      const filter = buildCalicoSessionFilter();
      const owned = extCur.startsWith("h:") ? filter.isCalicoHist(outside) : filter.isCalicoExternal(outside);
      if (!owned) outputMachine = el._threadMachine;
    }
    el._replySession = outputMachine === undefined ? null : { page: outside ? extCur : current, row: session };
    const cwd = wdCtx ? wdCtx.cwd || "" : el.id === "x-thread" ? outside?.cwd || "" : paneThreadCwd(session);
    if (el._threadCwd !== cwd) Promise.resolve().then(() => linkBareFiles(el)); // drawn before its directory was known
    el._threadCwd = cwd;
    // Markdown resolves links against a file's parent. Chat has a directory, like the file opener.
    const basePath = cwd.startsWith("/") || cwd.startsWith("~/") ? cwd + "/_" : "";
    const workerMach = wdCtx
      ? (wdCtx.activePane?.machine ?? wdCtx.supW?.machine ?? wdCtx.past?.machine ?? "")
      : (curPaneObj?.machine || "");
    if (wdCtx) el._threadMachine = workerMach;
    const workerHome = (state.machines || []).find((m) => m.id === workerMach)?.home || "";
    const hasEarlier = earlierCursor(el) > 0;
    // The messages before from are the very ones the last draw grouped (el._grp): what they gave stands.
    const grp = el._grp, from = grp?.list === msgs ? grp.n : 0;
    if (el.id === "wd-thread") {
      syncWorkerTodoUI(threadTodos(el, msgs, from));
      let brief = el._firstBrief;
      const at = brief && brief.at >= 0 && brief.at < from ? brief.at : msgs.findIndex((x) => x?.kind === "user");
      if (!brief || brief.at !== at || (at >= from && brief.msg !== msgs[at]) || brief.fullTask !== fullTask || brief.hasEarlier !== hasEarlier) {
        brief = { at, msg: msgs[at], fullTask, hasEarlier, fold: false, preview: "" };
        if (brief.msg) {
          const fp = parseUserParts(brief.msg.text);
          const fEnv = parseWorkerPromptEnvelope(fp.bodyRaw || "", { fullTask });
          const isTrueInitialBrief = !hasEarlier || fEnv.isTaskBrief || (!!fullTask && isSameBriefText(fEnv.body || fp.bodyRaw || "", fullTask));
          brief.fold = !!(isTrueInitialBrief && (fEnv.body || fp.textHtml));
          brief.preview = isTrueInitialBrief
            ? (extractCleanIntent(fEnv.body || fp.bodyRaw || "") || firstCleanThreadLine(fEnv.body || fp.bodyRaw || "") || "")
            : "";
        }
      }
      el._firstBrief = brief;
      el._hasTaskBriefFold = brief.fold;
      el._taskBriefPreview = brief.preview;
      if (activeWorkerKey) syncWdSummaryBar();
    }
    const live = resolveThreadLiveContext(el), liveCtx = reading ? endedLiveCtx() : live;
    el._lastLiveWorking = !!live.isLiveWorking;
    el._lastLiveWaiting = !!live.isWaiting;
    el._lastLiveBlocked = !!live.isBlocked;
    el._lastLiveRetrying = !!live.isRetrying;
    el._lastLiveFailed = !!live.isFailed;
    el._isEnded = !!liveCtx.isEnded;
    const groups = groupThreadFor(el, grp, msgs, { ...liveCtx, hasEarlier, fullTask, workSteps: el._workSteps, copyBase: el._copyBase }, from);
    const cards = selfChat ? turnCards(el, groups, msgs, liveCtx) : null;
    if (el.id === "thread") {
      // The composer belongs to the current turn, even while a past turn is on screen.
      syncPlan(reading && selfChat ? readingPlan(el, live) : cards, true);
    }
    const hasProgress = hasTurnRealProgress(groups);
    el._hasInitialTaskAtTop = !!(groups[0]?.user?.isFirstUser);
    if (el.id === "wd-thread") el._renderedWorkerKey = activeWorkerKey || "";
    if (hadStartupInitialBrief && !hasProgress && el._hasInitialTaskAtTop) {
      shouldReveal = hadSkel;
    }
    if (hasProgress || hasEarlier) el._hadRealProgress = true;
    const awaitingFirstProgress = !selfChat && !hasEarlier && !hasProgress && !el._hadRealProgress && !!(
      groups[0] && (groups[0].status === "active" || (el.id === "wd-thread" && isBootingAgentWorker(wdCtx)))
    );
    const canAutoExpandBrief = !!(awaitingFirstProgress && shouldAutoExpandStartupBrief(el, wdCtx));
    el._startupBriefAutoExpanded = !!(canAutoExpandBrief && groups[0]?.user?.isFirstUser);
    const tlState = ensureTlState(el);
    el._tlTurns = groups;
    if (el.id === "thread") syncRunLine();
    shareTlPicks(tlState, groups, el._grp.keep);
    const foldEnabled = prefs.fold();
    // A page jump must draw its target synchronously even as a reply is being typed.
    if (!el._skipAutoStick && el._streamMeta?.basePath === basePath) {
      if (tryFeedThreadStreamPacer(el, groups, msgs, liveCtx, { was, skipSyncScroll, shouldReveal, drawOpts, prevChunkState })) return;
      if (!skipSyncScroll && !shouldReveal && holdDrawForStreamPacer(el, groups, liveCtx)) return;
    }
    if (el._streamPacer) {
      cancelThreadStreamPacer(el);
      el._sig = "";
      el._dataSigAll = "";
      if (el._turnDataSigs?.length) el._turnDataSigs[el._turnDataSigs.length - 1] = "";
      if (prevChunkState?.turnDataSigs?.length) prevChunkState.turnDataSigs[prevChunkState.turnDataSigs.length - 1] = "";
    }
    const lazyRuns = new Map();
    el._lazyRuns = lazyRuns;
    bindLazyToolRuns(el);

    const renderOpts = { fullTask, cwd, basePath, outputMachine, home: workerHome, tlState, foldEnabled, showThinking: prefs.thinking(), liveCtx, isEnded: !!liveCtx.isEnded, awaitingFirstProgress, canAutoExpandBrief, selfChat, runLine: el.id === "thread", msgActs, splitActs, forkActs, cards, hasRunningStep: false, hasTimedRunningStep: false,
      subRows: sessCardOf(el)?.ov?.subagents || null }; // the sub-agents its card lists: a message to one names it
    const sigCtx = buildThreadSigContext(el, groups, msgs, renderOpts);
    if (prevChunkState && !el._animateEarlierPrepend && (!rest || rest.atBottom) && typeof document.createElement === "function") {
      const cs = prevChunkState;
      const mountedOldIds = cs.turnIds.slice(cs.curStart);
      const mountedOldSigs = cs.turnDataSigs.slice(cs.curStart);
      const mountedOldBlocks = cs.blocks.slice(cs.curStart);
      const mountedOldRunFlags = cs.turnRunFlags ? cs.turnRunFlags.slice(cs.curStart) : null;
      const mountedOldContentKeys = cs.turnContentKeys ? cs.turnContentKeys.slice(cs.curStart) : null;
      const curTurnNodes = getThreadTurnNodes(el);
      const domMatchesTail = !!(
        mountedOldIds.length > 0 &&
        curTurnNodes.length === mountedOldIds.length &&
        curTurnNodes[mountedOldIds.length - 1] === cs.lastNode
      );
      const nextTurnIds = groups.map((g) => g.id);
      const tailAlign = domMatchesTail ? alignForwardTurnOverlap(mountedOldIds, nextTurnIds, true) : null;
      if (tailAlign) {
        const dropHead = tailAlign.dropHead;
        const newCurStart = tailAlign.targetStart;
        const overlap = mountedOldIds.length - dropHead;
        const nextBlocks = new Array(groups.length);
        const nextDataSigs = new Array(groups.length);
        const nextRunFlags = new Array(groups.length);
        const nextContentKeys = new Array(groups.length);
        for (let gi = 0; gi < newCurStart; gi++) nextContentKeys[gi] = turnContentKey(groups[gi]);
        for (let gi = newCurStart; gi < groups.length; gi++) {
          nextDataSigs[gi] = buildTurnRenderSig(groups[gi], sigCtx);
        }
        for (let d = 0; d < dropHead; d++) curTurnNodes[d].remove?.();
        let didIncrementalAppend = false;
        let hydrateTargets = [];
        let promptsDirty = false;
        const patchDirty = { nodes: hydrateTargets, promptChanged: false };
        for (let k = 0; k < overlap; k++) {
          const oldTailIdx = dropHead + k;
          const newIdx = newCurStart + k;
          const idChanged = mountedOldIds[oldTailIdx] !== nextTurnIds[newIdx];
          const canReuse = !idChanged
            && mountedOldSigs[oldTailIdx] === nextDataSigs[newIdx]
            && mountedOldBlocks[oldTailIdx] !== undefined
            && mountedOldRunFlags && mountedOldRunFlags[oldTailIdx] !== undefined;
          if (canReuse) {
            nextBlocks[newIdx] = mountedOldBlocks[oldTailIdx];
            nextRunFlags[newIdx] = mountedOldRunFlags[oldTailIdx];
            nextContentKeys[newIdx] = (mountedOldContentKeys && mountedOldContentKeys[oldTailIdx] !== undefined)
              ? mountedOldContentKeys[oldTailIdx]
              : turnContentKey(groups[newIdx]);
            continue;
          }
          const rendered = renderTurnBlockWithFlags(groups[newIdx], msgs, el, renderOpts);
          nextBlocks[newIdx] = rendered.html;
          nextRunFlags[newIdx] = rendered.flags;
          nextContentKeys[newIdx] = turnContentKey(groups[newIdx]);
          const nextNode = parseHtmlNodes(nextBlocks[newIdx])?.[0];
          const curNode = curTurnNodes[oldTailIdx];
          if (nextNode && curNode) {
            if (idChanged && curNode.dataset) curNode.dataset.turnId = nextTurnIds[newIdx] || "";
            const animateTurn = !idChanged || k > 0;
            if (animateTurn) didIncrementalAppend = true;
            if (!patchTurnInPlace(curNode, nextNode, animateTurn, el, patchDirty)) {
              curNode.replaceWith(nextNode);
              for (const a of nextNode.querySelectorAll?.(".msg.assistant") || []) stampAssistantRawBlocks(a);
              hydrateTargets.push(nextNode);
              promptsDirty = true;
            }
          }
        }
        if (patchDirty.promptChanged) promptsDirty = true;
        if (groups.length > newCurStart + overlap) {
          for (let gi = newCurStart + overlap; gi < groups.length; gi++) {
            const rendered = renderTurnBlockWithFlags(groups[gi], msgs, el, renderOpts);
            nextBlocks[gi] = rendered.html;
            nextRunFlags[gi] = rendered.flags;
            nextContentKeys[gi] = turnContentKey(groups[gi]);
          }
          didIncrementalAppend = true;
          if (!appendStreamTurns(el, nextBlocks.slice(newCurStart + overlap), hydrateTargets)) hydrateTargets = null;
          promptsDirty = true;
        }
        cs.curStart = newCurStart;
        cs.groups = groups;
        cs.msgs = msgs;
        cs.blocks = nextBlocks;
        cs.turnIds = nextTurnIds;
        cs.turnDataSigs = nextDataSigs;
        cs.turnRunFlags = nextRunFlags;
        cs.turnContentKeys = nextContentKeys;
        cs.renderOpts = renderOpts;
        cs.sigCtx = sigCtx;
        cs.lastNode = el.lastElementChild;
        if (drawOpts?.cacheKey) { cs.cacheKey = drawOpts.cacheKey; el._tailCacheKey = drawOpts.cacheKey; }
        if (drawOpts?.rawSig) { cs.rawSig = drawOpts.rawSig; el._tailRawSig = drawOpts.rawSig; }
        syncThreadRunFlags(el, nextRunFlags, newCurStart, !!liveCtx.isEnded);
        recordThreadStreamMeta(el, groups, basePath);
        const didBirthPace = !skipSyncScroll && tryBirthThreadStreamPacer(el, groups, liveCtx, {
          was,
          skipSyncScroll,
          noBirthPace: !!drawOpts?.noBirthPace,
          chunkState: cs,
          hydrateTargets,
        });
        if (!skipSyncScroll) {
          if (promptsDirty) syncExpandedPrompts(el);
          if (hydrateTargets === null) hydrateRichContent(el);
          else if (hydrateTargets.length) hydrateRichNodes(el, hydrateTargets);
          else reconcileThreadScrollPinFor(el);
          if (!el._skipAutoStick && was) stick(el, was, { smooth: didIncrementalAppend && !shouldReveal, streaming: (didIncrementalAppend || didBirthPace) && !!liveCtx.isLiveWorking });
        }
        if (cs.curStart <= 0) {
          clearTimeout(el._chunkTimer);
          el._chunkTimer = 0;
          cs.finishAll();
        } else if (!drawOpts?.deferBackfill && !cs.backfillStarted) {
          el._startBackfill?.();
        }
        return;
      }
    }
    cancelChunking();
    const wantTailGroups = typeof drawOpts?.tailGroups === "number" && drawOpts.tailGroups > 0 ? drawOpts.tailGroups : 0;
    const useTailWindow = !!(wantTailGroups && !wasBackfilling && !el._sig && !el._animateEarlierPrepend && groups.length > wantTailGroups && (!rest || rest.atBottom) && typeof el.insertAdjacentHTML === "function");
    const useProgressive = useTailWindow || !!(drawOpts?.progressive && !wasChunking && !el._animateEarlierPrepend && groups.length > 60 && (!rest || rest.atBottom) && typeof el.insertAdjacentHTML === "function");
    if (useProgressive) {
      el._chunking = true;
      const blocks = new Array(groups.length);
      const turnIds = groups.map((g) => g.id);
      const turnDataSigs = new Array(groups.length);
      const turnRunFlags = new Array(groups.length);
      const turnContentKeys = groups.map((g) => turnContentKey(g));
      const tailCount = Math.min(groups.length, useTailWindow ? wantTailGroups : 12);
      const tailStart = Math.max(0, groups.length - tailCount);
      for (let gi = tailStart; gi < groups.length; gi++) {
        const rendered = renderTurnBlockWithFlags(groups[gi], msgs, el, renderOpts);
        blocks[gi] = rendered.html;
        turnDataSigs[gi] = buildTurnRenderSig(groups[gi], sigCtx);
        turnRunFlags[gi] = rendered.flags;
      }
      el.innerHTML = blocks.slice(tailStart).join("");
      const lastTailTurn = el.lastElementChild;
      if (lastTailTurn?.classList?.contains?.("turn")) {
        for (const a of lastTailTurn.querySelectorAll?.(".msg.assistant") || []) stampAssistantRawBlocks(a);
      }
      syncThreadRunFlags(el, turnRunFlags, tailStart, !!liveCtx.isEnded);
      if (drawOpts?.cacheKey) el._tailCacheKey = drawOpts.cacheKey;
      if (drawOpts?.rawSig) el._tailRawSig = drawOpts.rawSig;
      const cs = {
        curStart: tailStart,
        backfillStarted: false,
        groups,
        msgs,
        blocks,
        turnIds,
        turnDataSigs,
        turnRunFlags,
        turnContentKeys,
        renderOpts,
        sigCtx,
        cacheKey: drawOpts?.cacheKey || "",
        rawSig: drawOpts?.rawSig || "",
        lastNode: el.lastElementChild,
        finishAll: null,
      };
      const finishAll = (opts = null) => {
        el._chunking = false;
        el._backfilling = false;
        el._startBackfill = null;
        el._fillViewportTail = null;
        el._chunkState = null;
        const tailStreamDirty = !!el._streamPacer?.active || cs.turnDataSigs[cs.turnDataSigs.length - 1] === "";
        el._sig = el._dataSigAll = tailStreamDirty ? "" : "t";
        el._blocks = cs.blocks;
        el._turnIds = cs.turnIds;
        el._turnDataSigs = cs.turnDataSigs;
        el._turnRunFlags = cs.turnRunFlags;
        el._turnContentKeys = cs.turnContentKeys;
        el._last = el.lastElementChild;
        if (!opts?.skipEarlierRowSync) {
          const nextEarlierState = desiredEarlierRowState(el);
          if (nextEarlierState !== "none") {
            syncEarlierRowPreservingScroll(el, nextEarlierState);
          }
        }
        if (cs.cacheKey) el._renderedCacheKey = cs.cacheKey;
        if (cs.rawSig) el._rawMsgsSig = cs.rawSig;
        syncExpandedPrompts(el);
        hydrateRichContent(el);
        scheduleAutoLoadEarlier(el);
      };
      cs.finishAll = finishAll;
      el._chunkState = cs;
      const wdStep = el.id === "wd-thread" ? 2 : 10;
      const fillViewportTail = () => {
        if (cs.curStart <= 0 || !el._chunking || el._chunkState !== cs) return false;
        if (drawOpts?.isAlive && !drawOpts.isAlive()) {
          cancelChunking();
          return false;
        }
        const scEl = scroller(el);
        if (!scEl || scEl.clientHeight <= 0) return false;
        let prepended = false;
        let guard = 0;
        const maxGuard = wdStep < 10 ? 24 : 8;
        while (cs.curStart > 0 && scEl.scrollHeight <= scEl.clientHeight + 24 && guard++ < maxGuard) {
          const nextStart = Math.max(0, cs.curStart - wdStep);
          for (let gi = nextStart; gi < cs.curStart; gi++) {
            const rendered = renderTurnBlockWithFlags(cs.groups[gi], cs.msgs, el, cs.renderOpts);
            cs.blocks[gi] = rendered.html;
            cs.turnDataSigs[gi] = buildTurnRenderSig(cs.groups[gi], cs.sigCtx, true);
            cs.turnRunFlags[gi] = rendered.flags;
          }
          el.insertAdjacentHTML("afterbegin", cs.blocks.slice(nextStart, cs.curStart).join(""));
          cs.curStart = nextStart;
          prepended = true;
        }
        if (cs.curStart <= 0) {
          finishAll();
          return true;
        }
        return prepended;
      };
      el._fillViewportTail = fillViewportTail;
      if (!skipSyncScroll) {
        syncExpandedPrompts(el);
        hydrateRichContent(el, { skipScrollPin: true });
        const didFill = fillViewportTail();
        if (didFill && el._chunking) {
          syncExpandedPrompts(el);
          hydrateRichContent(el, { skipScrollPin: true });
        }
        stick(el, true);
      }
      if (shouldReveal) triggerWdContentReveal(el, { fromSkel: hadSkel, skelOpacity });
      recordThreadStreamMeta(el, groups, basePath);
      if (!el._chunking) return;
      const prependNext = () => {
        el._chunkTimer = 0;
        if (el._chunkState !== cs || (drawOpts?.isAlive && !drawOpts.isAlive())) { cancelChunking(); return; }
        if (el._wdTouchActive) {
          el._chunkTimer = setTimeout(prependNext, 120);
          return;
        }
        el._backfilling = true;
        const nextStart = Math.max(0, cs.curStart - wdStep);
        for (let gi = nextStart; gi < cs.curStart; gi++) {
          const rendered = renderTurnBlockWithFlags(cs.groups[gi], cs.msgs, el, cs.renderOpts);
          cs.blocks[gi] = rendered.html;
          cs.turnDataSigs[gi] = buildTurnRenderSig(cs.groups[gi], cs.sigCtx, true);
          cs.turnRunFlags[gi] = rendered.flags;
        }
        const chunkHtml = cs.blocks.slice(nextStart, cs.curStart).join("");
        const scEl = scroller(el);
        const distBot = scEl ? (scEl.scrollHeight - scEl.scrollTop - scEl.clientHeight) : 0;
        const atBottom = !scEl || (el._trackedAtBottom !== false && distBot <= 2);
        const prevSH = scEl ? scEl.scrollHeight : 0;
        const prevST = scEl ? scEl.scrollTop : 0;
        const prependAnchors = !atBottom && scEl ? capturePrependAnchors(el, scEl) : null;
        const nearTop = !atBottom && scEl && prevST <= Math.max(160, (scEl.clientHeight || 0) * 0.5);
        const prevOA = scEl?.style ? scEl.style.overflowAnchor : "";
        if (scEl?.style) scEl.style.overflowAnchor = "none";
        let prependedNodes = null;
        if (nearTop) {
          prependedNodes = parseHtmlNodes(chunkHtml);
          if (prependedNodes && typeof el.insertBefore === "function") {
            const firstRow = findEarlierRow(el);
            const ref = firstRow ? firstRow.nextElementSibling : el.firstElementChild;
            for (const n of prependedNodes) el.insertBefore(n, ref || null);
          } else {
            prependedNodes = null;
            el.insertAdjacentHTML("afterbegin", chunkHtml);
          }
        } else {
          el.insertAdjacentHTML("afterbegin", chunkHtml);
        }
        let syncedEarlierAtomically = false;
        if (nextStart <= 0) {
          const nextEarlierState = desiredEarlierRowState(el);
          if (nextEarlierState !== "none") {
            syncEarlierRow(el, nextEarlierState);
            syncedEarlierAtomically = true;
          }
        }
        if (scEl) {
          markProgrammaticScroll(80);
          if (atBottom) {
            scEl.scrollTop = scEl.scrollHeight;
          } else {
            let compensated = false;
            if (prependAnchors && prependAnchors.length) {
              const resolved = resolvePrependAnchor(el, scEl, prependAnchors);
              if (resolved && typeof resolved.node.getBoundingClientRect === "function" && typeof scEl.getBoundingClientRect === "function") {
                const nextRelTop = resolved.node.getBoundingClientRect().top - scEl.getBoundingClientRect().top;
                const delta = nextRelTop - resolved.anchor.relTop;
                if (Math.abs(delta) > 0.5) scEl.scrollTop = Math.max(0, prevST + delta);
                compensated = true;
              }
            }
            if (!compensated) {
              const dh = scEl.scrollHeight - prevSH;
              if (Math.abs(dh) > 0.5) scEl.scrollTop = prevST + dh;
            }
          }
          if (scEl.style) scEl.style.overflowAnchor = prevOA;
        }
        if (prependedNodes && !msgActs) {
          markEarlierNodesEntering(prependedNodes);
        }
        cs.curStart = nextStart;
        if (cs.curStart > 0) {
          el._chunkTimer = setTimeout(prependNext, el.id === "wd-thread" ? 20 : 32);
        } else {
          finishAll({ skipEarlierRowSync: syncedEarlierAtomically });
        }
      };
      const startBackfill = () => {
        if (cs.backfillStarted || !el._chunking || el._chunkState !== cs) return;
        cs.backfillStarted = true;
        if (drawOpts?.isAlive && !drawOpts.isAlive()) { cancelChunking(); return; }
        el._backfilling = true;
        el._chunkTimer = setTimeout(prependNext, 16);
      };
      el._startBackfill = startBackfill;
      if (!drawOpts?.deferBackfill) {
        cs.backfillStarted = true;
        el._backfilling = true;
        el._chunkTimer = setTimeout(prependNext, shouldReveal ? (el._revealBackfillDelay || 280) : 32);
      }
      return;
    }

    const turnIds = groups.map((g) => g.id);
    const turnDataSigs = groups.map((g) => buildTurnRenderSig(g, sigCtx));
    const old = el._blocks;
    const oldIds = el._turnIds;
    const oldDataSigs = el._turnDataSigs;
    const oldRunFlags = el._turnRunFlags;
    const oldKeys = el._turnContentKeys;
    const turnNodes = getThreadTurnNodes(el);
    // An upward page can retire the far end. Keep the common turns mounted
    // so the ordinary prepend patch preserves selection, open steps and focus.
    if (reading && el._animateEarlierPrepend && oldIds && turnNodes.length === oldIds.length) {
      const keep = oldIds.indexOf(turnIds.at(-1)) + 1;
      if (keep && keep < oldIds.length) {
        for (const node of turnNodes.splice(keep)) node.remove();
        for (const list of [old, oldIds, oldDataSigs, oldKeys, oldRunFlags]) if (list) list.length = keep;
        el._last = turnNodes.at(-1);
      }
    }
    const domMatchesOld = !!(
      old && oldIds && oldDataSigs &&
      turnNodes.length === old.length &&
      (old.length === 0 || turnNodes[old.length - 1] === el._last)
    );
    if (
      !el._animateEarlierPrepend &&
      el._sig &&
      el._dataSigAll &&
      oldDataSigs?.length === turnDataSigs.length && turnDataSigs.every((s, i) => s === oldDataSigs[i]) &&
      old?.length === turnIds.length &&
      oldIds?.length === turnIds.length &&
      oldRunFlags?.length === turnIds.length &&
      (!el.children || domMatchesOld)
    ) {
      syncThreadRunFlags(el, oldRunFlags, 0, !!liveCtx.isEnded);
      if (drawOpts?.rawSig) { el._rawMsgsSig = drawOpts.rawSig; el._tailRawSig = drawOpts.rawSig; }
      if (drawOpts?.cacheKey) el._tailCacheKey = drawOpts.cacheKey;
      if (!el._deferEarlierRowSync) syncEarlierRowPreservingScroll(el, desiredEarlierRowState(el), { skipSyncScroll });
      // a cached draw learns its cursor only now
      if (rest && !rest.atBottom && sessCard && !skipSyncScroll && !el._skipAutoStick) restoreChatPlace(sessCard, rest);
      scheduleAutoLoadEarlier(el);
      return;
    }
    const forceRepaintAll = !el._sig && !!el._dataSigAll;
    const tailPacerDirty = !el._sig && !el._dataSigAll;
    const blocks = new Array(groups.length);
    const turnRunFlags = new Array(groups.length);
    const renderAt = (gi) => {
      if (blocks[gi] !== undefined) return blocks[gi];
      const rendered = renderTurnBlockWithFlags(groups[gi], msgs, el, renderOpts);
      blocks[gi] = rendered.html;
      turnRunFlags[gi] = rendered.flags;
      return blocks[gi];
    };
    const reuseOldAt = (gi, oldIdx) => {
      blocks[gi] = old[oldIdx];
      turnRunFlags[gi] = oldRunFlags[oldIdx];
    };
    const canReuseOldAt = (gi, oldIdx) => !!(
      !forceRepaintAll &&
      old && oldDataSigs && oldRunFlags &&
      old[oldIdx] !== undefined &&
      oldRunFlags[oldIdx] !== undefined &&
      oldDataSigs[oldIdx] === turnDataSigs[gi] &&
      !(tailPacerDirty && oldIdx === old.length - 1)
    );
    if (drawOpts?.rawSig) { el._rawMsgsSig = drawOpts.rawSig; el._tailRawSig = drawOpts.rawSig; }
    if (drawOpts?.cacheKey) el._tailCacheKey = drawOpts.cacheKey;
    const fwdAlign = (!el._animateEarlierPrepend && domMatchesOld) ? alignForwardTurnOverlap(oldIds, turnIds, false) : null;
    const canPatchInPlace = !!fwdAlign;
    let turnContentKeys = null;
    let didIncrementalAppend = false;
    let didPrependPatch = false;
    let hydrateTargets = null; // null => full container hydrateRichContent(el)
    let promptsDirty = true;
    if (canPatchInPlace && typeof document.createElement === "function") {
      turnContentKeys = new Array(groups.length);
      const dropHead = fwdAlign.dropHead;
      const overlap = old.length - dropHead;
      if (dropHead > 0 && !was && !el._pendingReconnectAnchor) {
        const s = scroller(el);
        if (s && s.clientHeight > 0) {
          el._pendingReconnectAnchor = { anchors: capturePrependAnchors(el, s), prevST: s.scrollTop, prevSH: s.scrollHeight };
        }
      }
      for (let d = 0; d < dropHead; d++) turnNodes[d].remove?.();
      hydrateTargets = [];
      promptsDirty = false;
      const patchDirty = { nodes: hydrateTargets, promptChanged: false };
      for (let k = 0; k < overlap; k++) {
        const oldIdx = dropHead + k;
        const idChanged = oldIds[oldIdx] !== turnIds[k];
        if (!idChanged && canReuseOldAt(k, oldIdx)) {
          reuseOldAt(k, oldIdx);
          turnContentKeys[k] = (oldKeys && oldKeys[oldIdx] !== undefined) ? oldKeys[oldIdx] : turnContentKey(groups[k]);
          continue;
        }
        renderAt(k);
        turnContentKeys[k] = turnContentKey(groups[k]);
        const nextNodes = parseHtmlNodes(blocks[k]);
        const nextNode = nextNodes?.[0];
        if (nextNode && turnNodes[oldIdx]) {
          if (idChanged && turnNodes[oldIdx].dataset) turnNodes[oldIdx].dataset.turnId = turnIds[k] || "";
          const animateTurn = !idChanged || k > 0;
          if (animateTurn) didIncrementalAppend = true;
          if (!patchTurnInPlace(turnNodes[oldIdx], nextNode, animateTurn, el, patchDirty)) {
            turnNodes[oldIdx].replaceWith(nextNode);
            for (const a of nextNode.querySelectorAll?.(".msg.assistant") || []) stampAssistantRawBlocks(a);
            hydrateTargets.push(nextNode);
            promptsDirty = true;
          }
        }
      }
      if (patchDirty.promptChanged) promptsDirty = true;
      if (groups.length > overlap) {
        for (let gi = overlap; gi < groups.length; gi++) {
          renderAt(gi);
          turnContentKeys[gi] = turnContentKey(groups[gi]);
        }
        didIncrementalAppend = true;
        if (!appendStreamTurns(el, blocks.slice(overlap), hydrateTargets)) hydrateTargets = null;
        promptsDirty = true;
      }
      if (!el._deferEarlierRowSync) syncEarlierRowPreservingScroll(el, desiredEarlierRowState(el), { skipSyncScroll });
    } else if (domMatchesOld && oldKeys && old.length > 0 && groups.length >= old.length && typeof el.insertBefore === "function") {
      turnContentKeys = groups.map((g) => turnContentKey(g));
      let suffixMatched = 0;
      let oi = oldKeys.length - 1;
      let ni = turnContentKeys.length - 1;
      while (oi >= 0 && ni >= 0 && oldKeys[oi] === turnContentKeys[ni]) {
        suffixMatched++;
        oi--;
        ni--;
      }
      let tailPatched = false;
      if (suffixMatched === 0 && el._animateEarlierPrepend && oldKeys.length >= 2 && turnContentKeys.length > oldKeys.length) {
        oi = oldKeys.length - 2;
        ni = turnContentKeys.length - 2;
        while (oi >= 0 && ni >= 0 && oldKeys[oi] === turnContentKeys[ni]) {
          suffixMatched++;
          oi--;
          ni--;
        }
        if (suffixMatched > 0) tailPatched = true;
      }
      const oldPrefixLen = oldKeys.length - suffixMatched - (tailPatched ? 1 : 0);
      const newPrefixLen = turnContentKeys.length - suffixMatched - (tailPatched ? 1 : 0);
      if (suffixMatched > 0 && newPrefixLen > oldPrefixLen && oldPrefixLen <= 1) {
        for (let gi = 0; gi < newPrefixLen; gi++) renderAt(gi);
        const newPrefixNodes = parseHtmlNodes(blocks.slice(0, newPrefixLen).join(""));
        if (newPrefixNodes && newPrefixNodes.length) {
          didPrependPatch = true;
          const refNode = turnNodes[oldPrefixLen] || null;
          if (oldPrefixLen === 1 && turnNodes[0]) {
            if (el._animateEarlierPrepend) {
              el._mutatedPrependNodes?.add?.(turnNodes[0]);
              if (oldIds?.[0]) el._mutatedPrependTurnIds?.add?.(oldIds[0]);
              if (turnNodes[0].dataset?.turnId) el._mutatedPrependTurnIds?.add?.(turnNodes[0].dataset.turnId);
              const mergedTurnId = turnIds[newPrefixLen - 1];
              if (mergedTurnId) el._mutatedPrependTurnIds?.add?.(mergedTurnId);
            }
            turnNodes[0].remove?.();
          }
          for (const node of newPrefixNodes) {
            el.insertBefore(node, refNode);
          }
          if (msgActs && el._animateEarlierPrepend) hydrateTargets = newPrefixNodes.slice();
          const patchEarlierTurn = (cur, html) => {
            const next = parseHtmlNodes(html)?.[0];
            if (!cur || !next) return;
            if (cur.dataset && next.dataset) cur.dataset.turnId = next.dataset.turnId || "";
            if (patchTurnInPlace(cur, next, false, el)) hydrateTargets?.push(cur);
            else {
              cur.replaceWith(next);
              hydrateTargets?.push(next);
            }
          };
          for (let s = 0; s < suffixMatched; s++) {
            const oldIdx = oldPrefixLen + s;
            const newIdx = newPrefixLen + s;
            const curNode = turnNodes[oldIdx];
            if (oldIds[oldIdx] === turnIds[newIdx] && canReuseOldAt(newIdx, oldIdx)) {
              reuseOldAt(newIdx, oldIdx);
              continue;
            }
            renderAt(newIdx);
            if (!curNode || old[oldIdx] === blocks[newIdx]) continue;
            patchEarlierTurn(curNode, blocks[newIdx]);
          }
          if (tailPatched) {
            patchEarlierTurn(turnNodes[oldKeys.length - 1], renderAt(groups.length - 1));
          }
          if (!el._deferEarlierRowSync) syncEarlierRowPreservingScroll(el, desiredEarlierRowState(el), { skipSyncScroll });
          if (el._animateEarlierPrepend && !msgActs) {
            markEarlierNodesEntering(newPrefixNodes);
          }
        }
      } else if (el._animateEarlierPrepend && oldKeys.length === 1 && turnNodes[0]) {
        for (let gi = 0; gi < groups.length; gi++) renderAt(gi);
        const lastNext = parseHtmlNodes(blocks[blocks.length - 1])?.[0];
        const curTurn = turnNodes[0];
        const curKids = curTurn.children ? Array.from(curTurn.children) : [];
        const nextKids = lastNext?.children ? Array.from(lastNext.children) : [];
        let canReuseSingle = !!(lastNext && curKids.length && nextKids.length);
        if (canReuseSingle && blocks.length > 1) {
          const curAnchors = new Set();
          for (const ch of curKids) if (ch.dataset?.anchorKey) curAnchors.add(ch.dataset.anchorKey);
          const hasSharedAnchor = curAnchors.size > 0 && nextKids.some((ch) => ch.dataset?.anchorKey && curAnchors.has(ch.dataset.anchorKey));
          const hasSharedLiveCap = curKids.some((ch) => ch.classList?.contains?.("tl-capsule") && ch.classList.contains("is-live"))
            && nextKids.some((ch) => ch.classList?.contains?.("tl-capsule") && ch.classList.contains("is-live"));
          canReuseSingle = hasSharedAnchor || hasSharedLiveCap;
        }
        if (canReuseSingle) {
          el._mutatedPrependNodes?.add?.(curTurn);
          if (oldIds?.[0]) el._mutatedPrependTurnIds?.add?.(oldIds[0]);
          if (curTurn.dataset?.turnId) el._mutatedPrependTurnIds?.add?.(curTurn.dataset.turnId);
          if (lastNext?.dataset?.turnId) el._mutatedPrependTurnIds?.add?.(lastNext.dataset.turnId);
          const prefixNodes = blocks.length > 1 ? parseHtmlNodes(blocks.slice(0, blocks.length - 1).join("")) : null;
          if (curTurn.dataset && lastNext.dataset) curTurn.dataset.turnId = lastNext.dataset.turnId || "";
          const earlierNodes = [];
          if (patchTurnInPlace(curTurn, lastNext, false, el, { earlierNodes })) {
            didPrependPatch = true;
            if (prefixNodes && prefixNodes.length) {
              for (const node of prefixNodes) {
                el.insertBefore(node, curTurn);
              }
            }
            if (!msgActs) markEarlierNodesEntering([...(prefixNodes || []), ...earlierNodes]);
            if (!el._deferEarlierRowSync) syncEarlierRowPreservingScroll(el, desiredEarlierRowState(el), { skipSyncScroll });
          }
        }
      }
    }
    if (!canPatchInPlace && !didPrependPatch) {
      if (!turnContentKeys) turnContentKeys = groups.map((g) => turnContentKey(g));
      if (el._animateEarlierPrepend && oldKeys?.length && turnNodes[0]) {
        const oldFirstIdxInNew = turnContentKeys.length - oldKeys.length;
        if (oldFirstIdxInNew < 0 || oldKeys[0] !== turnContentKeys[oldFirstIdxInNew]) {
          el._mutatedPrependNodes?.add?.(turnNodes[0]);
          if (oldIds?.[0]) el._mutatedPrependTurnIds?.add?.(oldIds[0]);
          if (turnNodes[0].dataset?.turnId) el._mutatedPrependTurnIds?.add?.(turnNodes[0].dataset.turnId);
          if (oldFirstIdxInNew >= 0 && turnIds[oldFirstIdxInNew]) el._mutatedPrependTurnIds?.add?.(turnIds[oldFirstIdxInNew]);
        }
      }
      if (old && turnNodes.length === old.length && (old.length === 0 || turnNodes[old.length - 1] === el._last)) {
        let k = 0;
        while (k < old.length && k < groups.length && oldIds?.[k] === turnIds[k] && canReuseOldAt(k, k)) {
          reuseOldAt(k, k);
          k++;
        }
        for (let i = k; i < groups.length; i++) renderAt(i);
        while (k < old.length && k < blocks.length && old[k] === blocks[k]) k++;
        for (let i = turnNodes.length - 1; i >= k; i--) turnNodes[i].remove?.();
        el.insertAdjacentHTML("beforeend", blocks.slice(k).join(""));
        if (!el._deferEarlierRowSync) syncEarlierRowPreservingScroll(el, desiredEarlierRowState(el), { skipSyncScroll });
      } else {
        for (let i = 0; i < groups.length; i++) renderAt(i);
        const curRow = findEarlierRow(el);
        const earlierState = el._deferEarlierRowSync
          ? (curRow ? (curRow.classList?.contains?.("is-loading") ? "loading" : curRow.classList?.contains?.("is-leaving") ? "leaving" : "idle") : desiredEarlierRowState(el))
          : desiredEarlierRowState(el);
        const earlierHtml = earlierState !== "none" ? earlierRowHTML(earlierState) : "";
        el.innerHTML = earlierHtml + blocks.join("");
      }
      const isEarlyFirstStep = !hasEarlier
        && groups.length === 1
        && !!groups[0]?.user?.isFirstUser
        && groups[0].replies.length === 0
        && groups[0].segments.length === 1
        && groups[0].segments[0].kind === "steps"
        && groups[0].segments[0].steps.length <= 3;
      if (wasStartupBriefOpen && !awaitingFirstProgress && !skipSyncScroll && isEarlyFirstStep && el._taskBriefManualState == null) {
        scheduleStartupBriefAutoCollapse(el);
      }
      const lastTurn = el.lastElementChild;
      if (lastTurn?.classList?.contains?.("turn")) {
        for (const a of lastTurn.querySelectorAll?.(".msg.assistant") || []) stampAssistantRawBlocks(a);
      }
    }
    syncThreadRunFlags(el, turnRunFlags, 0, !!liveCtx.isEnded);
    el._sig = el._dataSigAll = "t"; // drawn as its turns' signatures say (el._turnDataSigs); cleared, signed anew
    el._blocks = blocks;
    el._turnIds = turnIds;
    el._turnDataSigs = turnDataSigs;
    el._turnRunFlags = turnRunFlags;
    el._turnContentKeys = turnContentKeys;
    el._last = el.lastElementChild;
    recordThreadStreamMeta(el, groups, basePath);
    const didBirthPace = !skipSyncScroll && !didPrependPatch && !hadSkelEl && !hadColdWait && tryBirthThreadStreamPacer(el, groups, liveCtx, {
      was,
      skipSyncScroll,
      didPrependPatch,
      noBirthPace: !!drawOpts?.noBirthPace,
      hydrateTargets,
    });
    const reconnectAnchor = el._pendingReconnectAnchor;
    el._pendingReconnectAnchor = null;
    if (skipSyncScroll) return;
    if (promptsDirty) syncExpandedPrompts(el);
    if (hydrateTargets === null) {
      hydrateRichContent(el);
    } else if (hydrateTargets.length) {
      hydrateRichNodes(el, hydrateTargets);
    } else {
      reconcileThreadScrollPinFor(el);
    }
    if (!el._skipAutoStick) {
      if (rest && !rest.atBottom) {
        if (sessCard) restoreChatPlace(sessCard, rest);
        else {
          restoreSimpleScroll(scroller(el), rest);
          if (msgs.length && !el.querySelector(".thread-skel")) el._restore = null;
        }
      } else if (was) {
        stick(el, was, { smooth: didIncrementalAppend && !shouldReveal, streaming: (didIncrementalAppend || didBirthPace) && !!liveCtx.isLiveWorking });
      } else if (reconnectAnchor && reconnectAnchor.anchors?.length) {
        const s = scroller(el);
        if (s) {
          const resolved = resolvePrependAnchor(el, s, reconnectAnchor.anchors);
          let compensatedByAnchor = false;
          if (resolved && typeof resolved.node.getBoundingClientRect === "function" && typeof s.getBoundingClientRect === "function") {
            const nextRelTop = resolved.node.getBoundingClientRect().top - s.getBoundingClientRect().top;
            const delta = nextRelTop - resolved.anchor.relTop;
            compensatedByAnchor = true;
            if (Math.abs(delta) > 0.5) {
              const prevOA = s.style ? s.style.overflowAnchor : "";
              if (s.style) s.style.overflowAnchor = "none";
              markProgrammaticScroll(120);
              s.scrollTop = Math.max(0, reconnectAnchor.prevST + delta);
              if (s.style) s.style.overflowAnchor = prevOA;
            }
          }
          armThreadAnchorPin(el, {
            anchors: reconnectAnchor.anchors,
            lastWrittenST: s.scrollTop,
            baseSH: s.scrollHeight,
            baseST: s.scrollTop,
            allowSHFallback: !compensatedByAnchor,
            commitTurnCount: getThreadTurnNodes(el).length,
          });
        }
      } else if (el._scrollPin?.mode === "anchor") {
        reconcileThreadScrollPin(el);
      }
    }
    if (shouldReveal) triggerWdContentReveal(el, { fromSkel: hadSkel, skelOpacity });
    scheduleAutoLoadEarlier(el);
  }

