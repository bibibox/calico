  function threadEntryPlainText(e) {
    let t = String(e?.text || "");
    if (e?.role === "user") {
      const split = splitUserAttachmentBlock(t);
      t = split.paths.length ? (split.body.trim() || tx("calico.attachMsg", "附件消息")) : split.body;
    }
    return t;
  }
  function receiptSummaryText(text) {
    return plainLine(threadEntryPlainText({ role: "user", text: String(text || "") }));
  }
  function stripThreadMarkdownLine(raw) {
    return String(raw || "")
      // The head of a callout and a bare quote mark hold no text.
      .replace(/^\s*(?:>\s*)?(?:\[!(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*|$)/i, "")
      .replace(/^\s*(?:[#>*•\-]+|\d+[.)])\s+/, "")
      .replace(/\\([!"#$%&'()*+,\-.\/:;<=>?@\[\\\]^_`{|}~])/g, "$1")
      .replace(/(\*\*|__|~~)/g, "")
      .replace(/`+/g, "")
      .replace(/(^|[\s（(【\[「『])\*([^\s*][^*]*?[^\s*]|[^\s*])\*(?=$|[\s，。！？、：；.,!?)）】\]」』])/g, "$1$2")
      .replace(/\s+/g, " ")
      .trim();
  }
  function cleanThreadLines(text) {
    const rawText = String(text || "");
    const cleaned = stripFencedBlocks(rawText, " ")
      .replace(/\[image:[^\]]+\]/g, " ")
      .replace(/\[([^\]\n]+)\]\([^)\n]+\)/g, "$1");
    const lines = [];
    for (const raw of cleaned.split("\n")) {
      const line = stripThreadMarkdownLine(raw);
      if (line) lines.push(line);
    }
    return lines;
  }
  function firstCleanThreadLine(text) {
    const lines = cleanThreadLines(text);
    if (lines.length) return lines[0];
    const rawText = String(text || "");
    if (/\[image:[^\]]+\]/.test(rawText)) return tx("calico.imageMsg", "图片消息");
    if (/^[ \t]{0,3}(?:`{3,}|~{3,})/m.test(rawText)) return tx("calico.codeSnippet", "代码片段");
    return stripThreadMarkdownLine(plainLine(rawText));
  }
  function inPlaceReplySummaryText(e) {
    const raw = threadEntryPlainText(e);
    if (!raw) return "";
    const lines = cleanThreadLines(raw);
    let text = "";
    if (lines.length) {
      text = lines[0];
      if (lines.length > 1 && text.length < 24) {
        text = `${text} ${lines[1]}`.replace(/\s+/g, " ").trim();
      }
    } else {
      text = firstCleanThreadLine(raw);
    }
    return text.trim();
  }
  const THREAD_TITLE_MAX_UNITS = 2800;
  const THREAD_TITLE_SHORT_CLAUSE_UNITS = 400; // <= 4 CJK chars (~6-7 ASCII chars)
  const THREAD_FULLWIDTH_RE = /[\u1100-\u115f\u2e80-\u303e\u3041-\u33ff\u3400-\u4dbf\u4e00-\u9fff\ua960-\ua97c\uac00-\ud7a3\uf900-\ufaff\ufe10-\ufe19\ufe30-\ufe6b\uff01-\uff60\uffe0-\uffe6]/;
  const THREAD_ACK_ZH_RE = /^(?:(?:已)?收到|收到了|收到啦|好(?:的|呀|啊|滴|嘞|哒|呢|吧)?|行(?:的|啊|吧)?|可以(?:的|呀|啊)?|明白(?:了|啦)?|了解(?:了)?|知道(?:了)?|懂了|清楚了|没问题|没毛病|妥(?:妥的)?|稳(?:的)?|确认|已确认|同意|赞同|嗯+|哦+|噢+|啊+|哈哈+|嘿嘿|太好了|太棒了|太赞了|赞|棒|谢谢|感谢|多谢|辛苦(?:了)?|麻烦(?:了)?|抱歉|不好意思|你好|您好|嗨|哈喽|早(?:安|上好)?|中午好|下午好|晚上好|大家好)$/;
  const THREAD_ACK_EN_RE = /^(?:ok(?:ay|ey|k+)?|kk+|ack(?:ed)?|noted|got\s+it|gotcha|copy(?:\s+that)?|roger(?:\s+that)?|understood|sure(?:\s+thing)?|yes+|yep+|yeah+|yup+|alright|all\s+right|sounds\s+good|sgtm|lgtm|will\s+do|on\s+it|agreed|thanks(?:\s+a\s+lot)?|thank\s+you|many\s+thanks|thx|ty|cheers|hi(?:\s+there)?|hello(?:\s+there)?|hey(?:\s+there)?|yo|good\s+(?:morning|afternoon|evening)|morning|great|awesome|nice|cool|perfect|sweet|sorry|oops)$/i;
  const THREAD_CONTRAST_START_RE = /^(?:但是|但|不过|只是|就是|除非|前提|but\b|however\b|though\b|although\b|except\b|unless\b)/i;
  const THREAD_ACK_DELIM_RE = /(?:[！!。？?~～…，、：:；;—–]+|\.(?=\s|$|[\u2e80-\u9fff])|,(?=\s|$|[\u2e80-\u9fff])|\s+-\s+)/g;
  const THREAD_ABBREV_RE = /(?:^|[\s(（])(?:e\.g|i\.e|vs|mr|mrs|ms|dr|etc|no|fig|vol|st|[a-z]|\d+)$/i;

  function threadTitleCharUnits(ch) {
    return THREAD_FULLWIDTH_RE.test(ch) ? 100 : 58;
  }
  function threadTitleVisualUnits(s) {
    let u = 0;
    for (const ch of String(s || "")) u += threadTitleCharUnits(ch);
    return u;
  }
  function clipThreadTitle(s, maxUnits = THREAD_TITLE_MAX_UNITS) {
    const str = String(s || "").trim();
    if (!str) return "";
    let u = 0;
    let cutIdx = -1;
    let idx = 0;
    for (const ch of str) {
      const cu = threadTitleCharUnits(ch);
      if (u + cu > maxUnits) {
        cutIdx = idx;
        break;
      }
      u += cu;
      idx += ch.length;
    }
    if (cutIdx < 0) return str;
    let clipped = str.slice(0, cutIdx);
    const nextCh = str.slice(cutIdx, cutIdx + 1);
    if (/[A-Za-z0-9]/.test(nextCh) && /[A-Za-z0-9]$/.test(clipped)) {
      const ws = clipped.lastIndexOf(" ");
      if (ws > 0 && ws >= clipped.length - 12 && threadTitleVisualUnits(clipped.slice(0, ws)) >= 1200) {
        clipped = clipped.slice(0, ws);
      }
    }
    clipped = clipped.replace(/[\s,，、：:；;·•\-—–(（\[【「『]+$/, "").trim();
    return (clipped || str.slice(0, cutIdx).trim()) + "…";
  }
  function isThreadAckPhrase(raw) {
    const core = String(raw || "")
      .replace(/^[\s"'“”‘’「」『』()（）\[\]【】~～!！?？。.,，、:：;；…—–\-👍👌🙏✨🎉✅🤝]+/, "")
      .replace(/[\s"'“”‘’「」『』()（）\[\]【】~～!！?？。.,，、:：;；…—–\-👍👌🙏✨🎉✅🤝]+$/, "")
      .trim();
    if (!core) return false;
    return THREAD_ACK_ZH_RE.test(core) || THREAD_ACK_EN_RE.test(core);
  }
  function stripLeadingThreadAck(line) {
    let cur = String(line || "").trim();
    for (let pass = 0; pass < 3; pass++) {
      THREAD_ACK_DELIM_RE.lastIndex = 0;
      const m = THREAD_ACK_DELIM_RE.exec(cur);
      if (!m) break;
      const head = cur.slice(0, m.index).trim();
      const delim = m[0];
      const rest = cur.slice(m.index + delim.length)
        .replace(/^[\s👍👌🙏✨🎉✅🤝！!。？?~～…，、：:；;—–]+/, "")
        .trim();
      if (!rest) break;
      if (!isThreadAckPhrase(head)) break;
      const isSoftPause = /^[,，、:：;；—–\-\s]+$/.test(delim);
      if (isSoftPause && THREAD_CONTRAST_START_RE.test(rest)) break;
      cur = rest;
    }
    return cur;
  }
  function extractThreadTitleClause(text) {
    const str = String(text || "").trim();
    if (!str) return "";
    const ends = [];
    for (let i = 0; i < str.length; i++) {
      const ch = str[i];
      if (ch === "？" || ch === "?" || ch === "。" || ch === "！" || ch === "!" || ch === "\n") {
        ends.push(i);
      } else if (ch === ".") {
        const next = str[i + 1] || "";
        if (!next || /\s/.test(next)) {
          const before = str.slice(0, i);
          if (before && !THREAD_ABBREV_RE.test(before) && !/\.$/.test(before)) {
            ends.push(i);
          }
        }
      }
    }
    for (const endIdx of ends) {
      const cand = str.slice(0, endIdx).trim();
      if (!cand) continue;
      if (threadTitleVisualUnits(cand) > THREAD_TITLE_SHORT_CLAUSE_UNITS) {
        return cand;
      }
    }
    return str.replace(/[？?。！!.]+$/, "").trim() || str;
  }
  const WORKER_TOPIC_PREFIX_RE = /^([a-z][a-z0-9]*(?:[-_][a-z0-9]+)+|[a-z]+\d+[a-z0-9]*)\s*(?:（([^）\n]+)）|\(([^)\n]+)\))(.*)$/;
  function threadTitleFromText(text, fallback = tx("drawer.threadTitle", "话题线")) {
    const lines = cleanThreadLines(text);
    let clean = "";
    if (lines.length) {
      let lineIdx = 0;
      while (lineIdx < lines.length - 1 && isThreadAckPhrase(stripLeadingThreadAck(lines[lineIdx]))) {
        lineIdx++;
      }
      clean = stripLeadingThreadAck(lines[lineIdx]);
      if (lineIdx + 1 < lines.length && threadTitleVisualUnits(clean) <= THREAD_TITLE_SHORT_CLAUSE_UNITS) {
        const sep = /[！。？，、：；]$/.test(clean) ? "" : " ";
        clean = `${clean}${sep}${lines[lineIdx + 1]}`;
      }
    } else {
      clean = firstCleanThreadLine(text);
    }
    if (!clean) return fallback;
    const m = clean.match(WORKER_TOPIC_PREFIX_RE);
    if (m) {
      const workerName = m[1];
      const fullTopic = (m[2] || "").trim();
      const halfTopic = (m[3] || "").trim();
      const topic = fullTopic || halfTopic;
      const isAsciiOnlyHalfTag = !!halfTopic && !/[\u4e00-\u9fff]/.test(halfTopic) &&
        (((workerName.match(/[-_]/g) || []).length < 2 && !/\d/.test(workerName)) || halfTopic.length < 4);
      if (topic && !isAsciiOnlyHalfTag) {
        const rawRest = (m[4] || "").trim();
        const leadingEnd = /^[？?。！!]/.test(rawRest);
        const restTrim = leadingEnd ? "" : rawRest.replace(/^[\s:：\-—–·•,，、]+/, "");
        const restFirst = restTrim ? (restTrim.split(/[？?。！!\n]/)[0] || "").trim() : "";
        const combined = restFirst ? `${topic} · ${restFirst}` : topic;
        return clipThreadTitle(combined);
      }
    }
    const first = extractThreadTitleClause(clean) || clean;
    return clipThreadTitle(first);
  }
  function normalizeThreadCompareText(s) {
    return String(s || "").toLowerCase().replace(/[\s\p{P}\p{S}]+/gu, "");
  }
  function threadBigramDice(a, b) {
    if (a.length < 2 || b.length < 2) return a === b ? 1 : 0;
    const counts = new Map();
    for (let i = 0; i < a.length - 1; i++) {
      const g = a.slice(i, i + 2);
      counts.set(g, (counts.get(g) || 0) + 1);
    }
    let overlap = 0;
    for (let i = 0; i < b.length - 1; i++) {
      const g = b.slice(i, i + 2);
      const c = counts.get(g) || 0;
      if (c > 0) {
        overlap++;
        counts.set(g, c - 1);
      }
    }
    return (2 * overlap) / (a.length - 1 + b.length - 1);
  }
  function isThreadPreviewRedundant(body, title, fullTitle) {
    const normBody = normalizeThreadCompareText(body);
    if (!normBody) return true;
    const normNoAck = normalizeThreadCompareText(stripLeadingThreadAck(body));
    const bodyVariants = normNoAck && normNoAck !== normBody ? [normBody, normNoAck] : [normBody];
    const titleCandidates = [];
    for (const t of [title, fullTitle]) {
      const nt = normalizeThreadCompareText(t);
      if (nt && !titleCandidates.includes(nt)) titleCandidates.push(nt);
    }
    for (const nt of titleCandidates) {
      for (const nb of bodyVariants) {
        if (nb === nt) return true;
        if (nt.includes(nb) && (nb.length >= nt.length * 0.6 || nt.length - nb.length <= 4)) return true;
        if (nb.includes(nt) && (nb.length - nt.length <= 4 && nt.length / nb.length >= 0.72)) return true;
        if (Math.min(nb.length, nt.length) >= 6 && threadBigramDice(nb, nt) >= 0.85) return true;
      }
    }
    return false;
  }
  function entryConfirmOptions(e) {
    const raw = Array.isArray(e?.options) ? e.options
      : Array.isArray(e?.opts) ? e.opts
      : Array.isArray(e?.buttons) ? e.buttons
      : null;
    if (!raw) return [];
    return raw.filter((o) => {
      if (typeof o === "string") return !!o.trim();
      if (o && typeof o === "object") return !!(String(o.label || o.text || o.value || "").trim());
      return false;
    });
  }
  function topicsConflict(a, b) {
    const ka = normalizeTopicKey(a), kb = normalizeTopicKey(b);
    return !!(ka && kb && ka !== kb);
  }
  function effectiveEntryTopic(e, entries = chatEntries()) {
    if (!e) return "";
    const direct = normalizeTopicKey(e.topic);
    if (direct) return direct;
    const info = computeReplyThreads(entries);
    return info.allThreads.get(info.allMsgToRoot.get(entryKey(e)))?.topicKey || "";
  }
  function userReplyResolvesEntry(userEntry, targetEntry, entries = chatEntries(), byId = null) {
    if (!userEntry || userEntry.role !== "user" || !userEntry.re?.entry) return false;
    const tid = typeof targetEntry === "string" ? targetEntry : (targetEntry?.id || "");
    if (!tid) return false;
    const reId = userEntry.re.entry;
    if (reId === tid) return true;
    if (!inEntryReplyChain(reId, tid, entries)) return false;
    const tObj = typeof targetEntry === "object" && targetEntry
      ? targetEntry
      : (byId?.get(tid) || (entries || []).find((x) => x?.id === tid) || null);
    const tTopic = effectiveEntryTopic(tObj, entries);
    const uTopic = effectiveEntryTopic(userEntry, entries);
    if (topicsConflict(tTopic, uTopic)) return false;
    return true;
  }
  const _entriesFpWeak = new WeakMap();
  function fnvHashStr(h, s) {
    if (!s) return h;
    for (let i = 0, n = s.length; i < n; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
    return h;
  }
  function cleanTopicText(raw) {
    if (typeof raw !== "string") return "";
    let s = raw.replace(/[\r\n\t]+/g, " ").replace(/[\u0000-\u001F\u007F-\u009F]/g, "");
    s = s.replace(/\s+/g, " ").trim();
    if (!s) return "";
    const chars = Array.from(s);
    if (chars.length > 64) s = chars.slice(0, 64).join("").trim();
    return s;
  }
  function normalizeTopicKey(raw) {
    const s = cleanTopicText(raw);
    return s ? s.toLowerCase() : "";
  }
  function entriesFingerprint(entries) {
    const arr = entries || [];
    const n = arr.length;
    if (!n) return "0";
    const first = arr[0], last = arr[n - 1];
    const fk = entryKey(first), lk = entryKey(last);
    const lt = last?.text || "", lre = last?.re?.entry || "", ltp = last?.topic || "", ftp = first?.topic || "", lgr = last?.grounding?.mode || "";
    const cached = _entriesFpWeak.get(arr);
    if (cached && cached.n === n && cached.fk === fk && cached.lk === lk && cached.lt === lt && cached.lre === lre && cached.ltp === ltp && cached.ftp === ftp && cached.lgr === lgr) {
      return cached.fp;
    }
    let h = 2166136261;
    for (let i = 0; i < n; i++) {
      const e = arr[i];
      if (!e) { h = Math.imul(h ^ 1, 16777619); continue; }
      h = fnvHashStr(h, e.id || e._localId || "");
      h = fnvHashStr(h, e.role || "");
      h = fnvHashStr(h, e.at || "");
      h = fnvHashStr(h, e.ref || "");
      h = fnvHashStr(h, e.tone || "");
      if (e.topic) h = fnvHashStr(h, "\x1ftp:" + e.topic);
      if (e.re) {
        h = fnvHashStr(h, e.re.entry || "");
        h = fnvHashStr(h, e.re.worker || "");
        h = fnvHashStr(h, e.re.from || "");
        h = fnvHashStr(h, e.re.kind || "");
        h = fnvHashStr(h, e.re.who || "");
      }
      if (e.worker) h = fnvHashStr(h, e.worker);
      if (e.from) h = fnvHashStr(h, e.from);
      if (e.action && typeof e.action === "object") {
        h = fnvHashStr(h, e.action.worker || e.action.ref || e.action.target || e.action.name || "");
      }
      if (e.check) h = Math.imul(h ^ 37, 16777619);
      if (e.pending) h = Math.imul(h ^ 41, 16777619);
      if (e.in_place) h = Math.imul(h ^ 47, 16777619);
      if (e.hidden) h = Math.imul(h ^ 79, 16777619);
      if (e.picked || e.resolved || e.dismissed) h = Math.imul(h ^ 43, 16777619);
      if (e.claps) h = Math.imul(h ^ (((Number(e.claps) || 0) * 2654435761) >>> 0), 16777619);
      if (e.downvoted) h = Math.imul(h ^ 61, 16777619);
      if (e.silent_ack) h = Math.imul(h ^ 67, 16777619);
      if (e.grounding && typeof e.grounding === "object") {
        h = fnvHashStr(h, `\x1fgr:${e.grounding.mode || ""}:${e.grounding.worker || ""}:${Array.isArray(e.grounding.evidence) ? e.grounding.evidence.length : 0}`);
      }
      if (Array.isArray(e.reactions) && e.reactions.length) {
        h = Math.imul(h ^ 71, 16777619);
        for (let ri = 0; ri < e.reactions.length; ri++) {
          const rx = e.reactions[ri];
          if (!rx || typeof rx !== "object") continue;
          h = fnvHashStr(h, `${rx.kind || ""}:${rx.by || ""}:${rx.count || 0}:${rx.note || ""}`);
        }
      }
      if (e.pick) {
        h = fnvHashStr(h, e.pick.state || "");
        h = fnvHashStr(h, e.pick.text || "");
        h = fnvHashStr(h, e.pick.at || "");
        if (e.pick.in_place) h = Math.imul(h ^ 59, 16777619);
      }
      if (Array.isArray(e.files) && e.files.length) {
        h = fnvHashStr(h, e.files.join("\x1f"));
      }
      if (Array.isArray(e.options)) h = Math.imul(h ^ (e.options.length + 53), 16777619);
      if (Array.isArray(e.switch_options)) h = Math.imul(h ^ (e.switch_options.length + 71), 16777619);
      if (e.approval_action) h = fnvHashStr(h, e.approval_action);
      if (e.text) {
        const s = e.text, len = s.length;
        h = Math.imul(h ^ len, 16777619);
        if (len <= 256) {
          h = fnvHashStr(h, s);
        } else {
          for (let j = 0; j < 64; j++) h = Math.imul(h ^ s.charCodeAt(j), 16777619);
          for (let j = len - 64; j < len; j++) h = Math.imul(h ^ s.charCodeAt(j), 16777619);
          const step = Math.max(1, (len - 128) >> 5);
          for (let j = 64; j < len - 64; j += step) h = Math.imul(h ^ s.charCodeAt(j), 16777619);
        }
      }
    }
    const fp = `${n}:${fk}:${lk}:${h >>> 0}`;
    _entriesFpWeak.set(arr, { n, fk, lk, lt, lre, ltp, ftp, lgr, fp });
    return fp;
  }
  let _wsFpCache = { wRef: null, wLen: -1, aRef: null, aLen: -1, hRef: null, hLen: -1, fp: "" };
  function workerStateFingerprint() {
    const workers = sup.workers || [], agents = state.agents || [], hs = hist || [];
    if (_wsFpCache.wRef === workers && _wsFpCache.wLen === workers.length &&
      _wsFpCache.aRef === agents && _wsFpCache.aLen === agents.length &&
      _wsFpCache.hRef === hs && _wsFpCache.hLen === hs.length) {
      return _wsFpCache.fp;
    }
    let h = 2166136261;
    for (let i = 0; i < workers.length; i++) {
      const w = workers[i];
      if (!w) continue;
      h = fnvHashStr(h, w.id || "");
      h = fnvHashStr(h, w.name || "");
      h = fnvHashStr(h, w.label || "");
      h = fnvHashStr(h, w.topic || "");
      h = fnvHashStr(h, w.origin_entry || "");
      h = fnvHashStr(h, w.status || "");
      h = fnvHashStr(h, w.display_status || "");
      h = fnvHashStr(h, (w.blocked_kind || "") + (w.error_kind || ""));
      h = fnvHashStr(h, w.last_error || "");
      h = Math.imul(h ^ (Number(w.retry_count) || 0), 16777619);
      h = fnvHashStr(h, w.pane_id || "");
      h = fnvHashStr(h, w.thread || "");
      h = fnvHashStr(h, w.created_at || "");
      h = fnvHashStr(h, w.report_at || "");
      h = Math.imul(h ^ ((w.ended ? 1 : 2) | (w.ask_silenced ? 4 : 0)), 16777619);
    }
    for (let i = 0; i < agents.length; i++) {
      const a = agents[i];
      if (!a) continue;
      h = fnvHashStr(h, a.name || "");
      h = fnvHashStr(h, a.label || "");
      h = fnvHashStr(h, a.status || "");
      h = fnvHashStr(h, a.display_status || "");
      h = fnvHashStr(h, (a.blocked_kind || "") + (a.error_kind || ""));
      h = fnvHashStr(h, a.last_error || "");
      h = Math.imul(h ^ (Number(a.retry_count) || 0), 16777619);
      h = fnvHashStr(h, a.pane_id || "");
      h = fnvHashStr(h, a.kind || "");
      h = fnvHashStr(h, a.topic || "");
      h = Math.imul(h ^ (a.ask_silenced ? 5 : 3), 16777619);
    }
    for (let i = 0; i < hs.length; i++) {
      const x = hs[i];
      if (!x) continue;
      h = fnvHashStr(h, x.id || "");
      h = fnvHashStr(h, x.name || "");
      h = fnvHashStr(h, x.ended || "");
    }
    const fp = `${workers.length}:${agents.length}:${hs.length}:${h >>> 0}`;
    _wsFpCache = { wRef: workers, wLen: workers.length, aRef: agents, aLen: agents.length, hRef: hs, hLen: hs.length, fp };
    return fp;
  }
  let _stWfpCache = { wRef: null, wLen: -1, aRef: null, aLen: -1, hRef: null, hLen: -1, fp: "" };
  function superThreadWorkerFingerprint() {
    const workers = sup.workers || [], agents = state.agents || [], hs = hist || [];
    const topics = topicRenderKey();
    if (_stWfpCache.wRef === workers && _stWfpCache.wLen === workers.length &&
      _stWfpCache.aRef === agents && _stWfpCache.aLen === agents.length &&
      _stWfpCache.hRef === hs && _stWfpCache.hLen === hs.length) {
      return topics + "|" + _stWfpCache.fp;
    }
    let h = 2166136261;
    for (let i = 0; i < workers.length; i++) {
      const w = workers[i];
      if (!w) continue;
      const stW = workerStatus(w);
      const endedErr = !!(w.ended && (w.status === "error" || w.status === "failed"));
      const endedStopped = !!(w.ended && !endedErr && isWorkerAborted(w));
      const flags = (workerBusy(w) ? 1 : 0) | (!w.ended && stW === "blocked" ? 2 : 0) | (w.ended ? 4 : 0) | (!w.ended && stW === "error" ? 8 : 0) | (!w.ended && stW === "retrying" ? 16 : 0) | (endedErr ? 32 : 0) | (endedStopped ? 64 : 0);
      h = fnvHashStr(h, w.name || "");
      h = fnvHashStr(h, w.label || "");
      h = fnvHashStr(h, w.pane_id || "");
      h = fnvHashStr(h, (w.blocked_kind || "") + (w.error_kind || ""));
      h = Math.imul(h ^ flags, 16777619);
    }
    for (let i = 0; i < agents.length; i++) {
      const a = agents[i];
      if (!a) continue;
      h = fnvHashStr(h, a.name || "");
      h = fnvHashStr(h, a.label || "");
      h = fnvHashStr(h, a.pane_id || "");
      h = fnvHashStr(h, (a.blocked_kind || "") + (a.error_kind || ""));
      h = Math.imul(h ^ (a.status === "blocked" ? (a.ask_silenced ? 5 : 3) : 1), 16777619);
    }
    const lastH = hs.length ? `${hs[0]?.id || hs[hs.length - 1]?.id || ""}:${hs[0]?.reason || ""}` : "";
    h = fnvHashStr(h, lastH);
    const fp = `${workers.length}:${agents.length}:${hs.length}:${h >>> 0}`;
    _stWfpCache = { wRef: workers, wLen: workers.length, aRef: agents, aLen: agents.length, hRef: hs, hLen: hs.length, fp };
    return topics + "|" + fp;
  }
  function cleanTextForWorkerMatch(raw, role) {
    const text = role === "user" ? splitUserAttachmentBlock(raw).body : raw;
    return stripFencedBlocks(String(text || ""), " ").replace(/\]\([^)\n]+\)/g, "]").replace(/https?:\/\/\S+/gi, " ");
  }
  function isPeerRef(raw) {
    return typeof raw === "string" && (raw.startsWith("peer:") || raw.startsWith("peer-req:"));
  }
  // Adapt the server's membership IDs to the messages loaded by each caller.
  // A local send and a standalone message can open the focus drawer immediately.
  var _topicInfoCache, _topicRenderKeyCache;
  function hashTopicValue(st, v) {
    if (v === null) {
      st.h1 = Math.imul(st.h1 ^ 1, 16777619);
      st.h2 = Math.imul(st.h2 ^ 0x9e3779ba, 2246822519);
      return;
    }
    if (v === undefined) {
      st.h1 = Math.imul(st.h1 ^ 2, 16777619);
      st.h2 = Math.imul(st.h2 ^ 0x9e3779bb, 2246822519);
      return;
    }
    const t = typeof v;
    if (t === "string") {
      const len = v.length;
      let h1 = Math.imul(Math.imul(st.h1 ^ 3, 16777619) ^ len, 16777619);
      let h2 = Math.imul(st.h2 ^ (len + 0x9e3779b9), 2246822519);
      for (let i = 0; i < len; i++) {
        const c = v.charCodeAt(i);
        h1 = Math.imul(h1 ^ c, 16777619);
        h2 = Math.imul(h2 ^ c, 2246822519);
      }
      st.h1 = h1; st.h2 = h2;
      return;
    }
    if (t === "number") {
      if ((v | 0) === v) {
        st.h1 = Math.imul(Math.imul(st.h1 ^ 4, 16777619) ^ v, 16777619);
        st.h2 = Math.imul(st.h2 ^ (v + 0x9e3779b9), 2246822519);
      } else {
        const s = String(v);
        let h1 = Math.imul(Math.imul(st.h1 ^ 4, 16777619) ^ s.length, 16777619);
        let h2 = st.h2;
        for (let i = 0; i < s.length; i++) {
          const c = s.charCodeAt(i);
          h1 = Math.imul(h1 ^ c, 16777619);
          h2 = Math.imul(h2 ^ c, 2246822519);
        }
        st.h1 = h1; st.h2 = h2;
      }
      return;
    }
    if (t === "boolean") {
      const b = v ? 5 : 6;
      st.h1 = Math.imul(st.h1 ^ b, 16777619);
      st.h2 = Math.imul(st.h2 ^ (b + 0x9e3779b9), 2246822519);
      return;
    }
    if (Array.isArray(v)) {
      const len = v.length;
      st.h1 = Math.imul(Math.imul(st.h1 ^ 7, 16777619) ^ len, 16777619);
      st.h2 = Math.imul(st.h2 ^ (len + 0x9e3779b9), 2246822519);
      for (let i = 0; i < len; i++) hashTopicValue(st, v[i]);
      return;
    }
    if (t === "object") {
      st.h1 = Math.imul(st.h1 ^ 8, 16777619);
      let count = 0;
      for (const k in v) {
        const val = v[k];
        if (val === undefined) continue;
        count++;
        const klen = k.length;
        let h1 = Math.imul(Math.imul(st.h1 ^ 9, 16777619) ^ klen, 16777619);
        let h2 = Math.imul(st.h2 ^ (klen + 0x9e3779b9), 2246822519);
        for (let i = 0; i < klen; i++) {
          const c = k.charCodeAt(i);
          h1 = Math.imul(h1 ^ c, 16777619);
          h2 = Math.imul(h2 ^ c, 2246822519);
        }
        st.h1 = h1; st.h2 = h2;
        hashTopicValue(st, val);
      }
      st.h1 = Math.imul(st.h1 ^ count, 16777619);
      st.h2 = Math.imul(st.h2 ^ (count + 0x9e3779b9), 2246822519);
    }
  }
  function topicRenderKey() {
    const topics = sup?.topics, threads = sup?.threads;
    const detail = activeThreadTopic();
    const cached = _topicRenderKeyCache;
    if (cached && cached.topics === topics && cached.threads === threads && cached.detail === detail) return cached.key;
    const st = { h1: 2166136261, h2: 0x811c9dc5 ^ 0x5bd1e995 };
    hashTopicValue(st, topics);
    hashTopicValue(st, threads);
    hashTopicValue(st, detail);
    const key = `${Array.isArray(topics) ? topics.length : 0}:${Array.isArray(threads) ? threads.length : 0}:${detail?.root_id || ""}:${st.h1 >>> 0}:${st.h2 >>> 0}`;
    _topicRenderKeyCache = { topics, threads, detail, key };
    return key;
  }
  function topicThread(topic, byId) {
    const rootId = topic.root_id;
    const latest = byId.get(topic.latest_id) || {
      id: topic.latest_id, role: topic.latest_role, at: topic.latest_at, text: topic.preview || "",
    };
    const root = byId.get(rootId) || null;
    const ids = topic.entry_ids || [rootId, topic.latest_id];
    const list = [];
    for (const id of new Set(ids)) {
      const entry = byId.get(id);
      if (entry) list.push(entry);
    }
    const title = topic.title || topic.topic || tx("drawer.threadTitle", "话题线");
    return {
      rootId, root, latest, list, entryIDs: ids,
      missingRoot: !root && !topic.has_older && (topic.missing_root || (topic.has_older == null && topic.total_count > 1))
        ? { ...topic.missing_root, id: rootId } : null,
      paged: topic.has_older != null,
      hasOlder: !!topic.has_older,
      hasNewer: !!topic.has_newer,
      topic: topic.topic || "",
      topicKey: normalizeTopicKey(topic.topic),
      _pinKey: !topic.topic && topic.pinned ? normalizePinnedTopicKey(title) : "",
      title,
      fullTitle: topic.full_title || title,
      preview: topic.preview ? threadWhoLabel({ role: topic.preview_role || latest.role }) + "：" + topic.preview : "",
      totalCount: topic.total_count,
      totalUnknown: !!topic.totalUnknown,
      localOnly: !!topic.localOnly,
      replyCount: topic.reply_count ?? Math.max(0, topic.total_count - 1),
      branchCount: topic.branch_count || 0,
      hasInPlace: !!topic.has_in_place,
      closed: !!topic.closed,
      routerBusy: !!topic.router_busy,
      routerBusySince: topic.router_busy_since || "",
      workerLinks: topic.worker_links || {},
      workerLinksTrimmed: !!topic.worker_links_trimmed,
      workers: topic.workers || [],
    };
  }
  function computeReplyThreads(allEntries) {
    const entries = allEntries || [];
    const topics = sup?.topics, threads = sup?.threads;
    const detail = activeThreadTopic(), lang = curLang(), idRev = identityProfile.rev;
    const cached = _topicInfoCache;
    if (cached?.entries === entries && cached.topics === topics && cached.threads === threads && cached.detail === detail && cached.lang === lang && cached.idRev === idRev) {
      return cached.info;
    }
    const byId = new Map(), allThreads = new Map(), allMsgToRoot = new Map();
    const grouped = new Map(), msgToRoot = new Map(), parents = new Map(), workerReportOf = new Map();
    for (const e of entries) {
      const id = entryKey(e);
      if (id) byId.set(id, e);
    }
    const add = (t) => {
      if (!t?.root_id) return;
      const th = topicThread(t, byId);
      allThreads.set(th.rootId, th);
      allMsgToRoot.set(th.rootId, th.rootId);
      const showCapsule = th.totalCount >= 3 || (th.totalCount >= 2 && (th.hasInPlace || th.topic));
      if (showCapsule) grouped.set(th.rootId, th);
      for (const id of th.entryIDs) {
        if (!id) continue;
        allMsgToRoot.set(id, th.rootId);
        if (showCapsule) msgToRoot.set(id, th.rootId);
      }
      for (const [id, parent] of Object.entries(t.parent_ids || {})) parents.set(id, parent);
      for (const [id, worker] of Object.entries(t.worker_reports || {})) workerReportOf.set(id, worker);
    };
    for (const t of threads || []) add(t);
    for (const t of topics || []) add(t);
    // A drawer page may overlap the tail snapshot or have an older root.
    if (detail) {
      const existing = allThreads.get(detail.root_id)
        || (detail.entry_ids?.reduce((found, id) => found || allThreads.get(allMsgToRoot.get(id)), null))
        || (detail.topic ? [...allThreads.values()].find((th) => th.topicKey && th.topicKey === normalizeTopicKey(detail.topic)) : null);
      const isSyntheticEmptyDetail = !!(detail.root_id && !/^e\d+$/.test(detail.root_id) && !(detail.entry_ids?.length));
      if (detail.has_older != null && !(isSyntheticEmptyDetail && existing && /^e\d+$/.test(existing.rootId || ""))) {
        add(detail);
        const paged = allThreads.get(detail.root_id);
        if (paged && existing) {
          if (existing.rootId && existing.rootId !== detail.root_id) {
            allThreads.delete(existing.rootId);
            grouped.delete(existing.rootId);
            allMsgToRoot.set(existing.rootId, detail.root_id);
            if (grouped.has(detail.root_id)) msgToRoot.set(existing.rootId, detail.root_id);
            for (const eid of existing.entryIDs || []) {
              if (!eid) continue;
              allMsgToRoot.set(eid, detail.root_id);
              if (grouped.has(detail.root_id)) msgToRoot.set(eid, detail.root_id);
            }
          }
          if (existing.routerBusy) paged.routerBusy = true;
          if (existing.routerBusySince && (!paged.routerBusySince || existing.routerBusySince < paged.routerBusySince)) {
            paged.routerBusySince = existing.routerBusySince;
          }
          if (existing.workerLinks && typeof existing.workerLinks === "object") {
            paged.workerLinks = { ...(paged.workerLinks || {}), ...existing.workerLinks };
          }
          if (Array.isArray(existing.workers) && existing.workers.length) {
            paged.workers = Array.from(new Set([...(paged.workers || []), ...existing.workers]));
          }
          paged.workerLinksTrimmed = false;
        }
      } else if (existing) {
        if (isSyntheticEmptyDetail && detail.root_id && existing.rootId) {
          allMsgToRoot.set(detail.root_id, existing.rootId);
        }
        if (detail.worker_links && typeof detail.worker_links === "object") {
          existing.workerLinks = { ...detail.worker_links, ...(existing.workerLinks || {}) };
        }
        if (Array.isArray(detail.workers) && detail.workers.length) {
          existing.workers = Array.from(new Set([...detail.workers, ...(existing.workers || [])]));
        }
        existing.workerLinksTrimmed = false;
      } else if (!allMsgToRoot.has(detail.root_id) && !detail.entry_ids?.some((id) => allMsgToRoot.has(id))) {
        add(detail);
      }
    }
    for (const [id, entry] of byId) {
      if (entry.role !== "user" && entry.role !== "calico") continue;
      if (allMsgToRoot.has(id)) continue;
      const target = entry._localId && entry.re?.entry;
      let th = target ? allThreads.get(allMsgToRoot.get(target)) : null;
      if (!th && entry._localId && entry.topic) {
        const tk = normalizeTopicKey(entry.topic);
        if (tk) th = [...allThreads.values()].find((cand) => cand.topicKey && cand.topicKey === tk) || null;
      }
      if (th && !th.hasNewer && !topicsConflict(entry.topic, th.topic)) {
        th.list.push(entry);
        th.hasInPlace ||= !!entry.in_place;
        th.totalCount++;
        th.replyCount++;
        allMsgToRoot.set(id, th.rootId);
        if (target) parents.set(id, target);
        continue;
      }
      const raw = threadEntryPlainText(entry);
      const title = cleanTopicText(entry.topic) || threadTitleFromText(raw);
      add({ root_id: id, latest_id: id, total_count: 1, title, topic: entry.topic, localOnly: true });
    }
    const info = { byId, allThreads, allMsgToRoot, threads: grouped, msgToRoot, workerReportOf,
      parentOf: (e) => parents.get(entryKey(e)) || "" };
    _topicInfoCache = { entries, topics, threads, detail, lang, idRev, info };
    return info;
  }
