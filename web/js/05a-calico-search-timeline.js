  // ───────────────────────────── Calico search timeline, hygiene & rendering
  const SEARCH_TASK_COLLAPSED_N = 3;
  const SEARCH_TOPIC_COLLAPSED_N = 3;
  const SEARCH_OVERVIEW_MINE_N = 5;
  const SEARCH_REPLY_SNIPPET_MAX = 120;
  const SEARCH_UPLOAD_PATH_RE = /(?:~|[a-z]:\\|\/)[^\s"'`<>\]\)]*?[\\/]\.calico[\\/](?:uploads|images)[\\/][^\s"'`<>\]\)]+/gi;
  const SEARCH_REPLY_LOCAL_PATH_RE = /(^|[\s(（\[【:：'"`])((?:~\/|[a-z]:\\|\/(?:users|home|data\d*|tmp|var|opt|etc|mnt|volumes|private|root)\/)[^\s"'`<>()（）\]】，。！？、；;]+)/gi;
  const SEARCH_UPLOAD_HASH_RE = /^[0-9a-f]{6}-(.+)$/i;
  const SEARCH_IMAGE_TOKEN_RE = /\[image:([^\]]+)\]/gi;
  const SEARCH_REPLY_CALLOUT_RE = /^\s*(?:>\s*)?\[!(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*/i;
  const SEARCH_CALLOUT_INLINE_RE = /(^|\s)(?:>\s*)?\[!(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?=\s|$)/gi;
  const SEARCH_REPLY_HTML_TAG_RE = /<\/?(?:details|summary|br|hr|font|span|div|b|i|em|strong|code|sub|sup|p|a)(?:\s[^>]*)?>/gi;
  const SEARCH_REPLY_MD_IMG_RE = /!\[[^\]]*\]\([^)\n]+\)/g;
  const SEARCH_REPLY_FENCE_OPEN_RE = /^( {0,3})(`{3,}|~{3,})(.*)$/;
  const SEARCH_REPLY_METRICS_BULLET_RE = /^\s*(?:[-*+•]\s+)/;
  const SEARCH_REPLY_METRICS_SEP_RE = /^[\s|:\-—–]+$/;
  const SEARCH_REPLY_METRICS_COLON_RE = /^([^:：]+)[：:]\s*(.+)$/;
  const SEARCH_REPLY_STEP_LEAD_RE = /^\s*\[(?:x|X|~|!|\s)\]\s*/;
  const SEARCH_REPLY_TASK_LEAD_RE = /^\s*(?:[-*+•]\s+)?\[(?:x|X|\s)\]\s+/;
  const SEARCH_REPLY_LIST_LEAD_RE = /^\s*(?:[#>*•\-+]+|\d+[.)])\s+/;
  const SEARCH_REPLY_HR_RE = /^\s*(?:[-*_]\s*){3,}$/;
  const SEARCH_REPLY_TABLE_SEP_RE = /^\s*\|?(?:\s*:?-{1,}:?\s*\|)+\s*:?-{1,}:?\s*\|?\s*$/;
  const SEARCH_REPLY_ESC_PUNCT_RE = /\\([!"#$%&'()*+,\-.\/:;<=>?@\[\\\]^_`{|}~])/g;
  const SEARCH_REPLY_ITALIC_STAR_RE = /(^|[\s(（\[【「『])\*([^\s*][^*]*?[^\s*]|[^\s*])\*(?=$|[\s，。！？、：；.,!?)）\]】」』])/g;
  const SEARCH_EXT_ROUTING_TAG_RE = /^(?:\[|【)\s*(?:群只读反馈|受控回群(?:指引)?|(?:好?狗友|好友[^\s\]】]{1,4})来信|模式[:：]\s*(?:无在线订阅\s*Agent[，,]?\s*降级为)?只读调研建议|(?:(?:calico\s+|friend\s+calico\s+)?pal|peer)\s+mail|(?:(?:feishu|lark)\s+)?(?:read[- ]?only\s+)?group\s+(?:read[- ]?only\s+)?feedback|(?:feishu|lark)\s+read[- ]?only\s+feedback|read[- ]?only\s+feedback|controlled\s+group\s+reply|mode[:：]\s*read[- ]?only\s+advise)(?:\s*[\]】]|[\s·:：\-—–|/….,][^\r\n\]】]*[\]】])$/i;
  const SEARCH_AUTO_META_INNER_RE = /(?:^(?:经|由|来自)[^】\]]{0,48}(?:触发|转发|同步|推送|转入|静默标记|自动标记|唤醒)|(?:静默|自动|定时|外部|标记|反应|表情|webhook|flag|reaction|bot|bridge|relay|cron|schedule)\s*(?:标记)?\s*(?:触发|转发|同步|推送|转入|唤醒)|^(?:自动触发|定时触发|外部触发|静默触发|自动转发|自动同步|消息转发|跨群转发|来源[：:]|渠道[：:]|触发[：:])|^(?:auto[- ]?(?:triggered?|forwarded?|synced?|relayed?)|triggered?\s+(?:via|by|from)|forwarded?\s+(?:via|by|from)|silent(?:ly)?\s+(?:flagged|triggered?)|via\s+(?:feishu|lark|slack|webhook|flag|bridge|relay)\b))/i;

  function cleanSearchAttachFilename(rawPath) {
    let s = String(rawPath || "").trim();
    if (!s) return "";
    const qIdx = s.search(/[?#]/);
    if (qIdx > 0) s = s.slice(0, qIdx);
    s = s.replace(/[\\/]+$/, "");
    const base = s.split(/[\\/]/).pop()?.trim() || "";
    if (!base) return "";
    const m = base.match(SEARCH_UPLOAD_HASH_RE);
    return (m && m[1]?.trim()) ? m[1].trim() : base;
  }

  function scrubSearchPathsAndEmoji(raw) {
    let s = String(raw || "");
    if (!s) return "";
    const pickCut = s.indexOf("\n\n[The human picked");
    if (pickCut >= 0) s = s.slice(0, pickCut);
    if (s.includes("📎")) s = s.replace(/\s*📎\s*/g, " ");
    if (s.toLowerCase().includes(".calico")) {
      s = s.replace(SEARCH_UPLOAD_PATH_RE, (m) => cleanSearchAttachFilename(m));
    }
    return s;
  }

  function stripSearchMetaPrefixes(raw, allowEmpty = false) {
    const orig = String(raw || "").trim();
    let cur = orig;
    for (let pass = 0; pass < 3 && cur; pass++) {
      const open = cur[0];
      const close = open === "【" ? "】" : open === "[" ? "]" : "";
      if (!close) break;
      const end = cur.indexOf(close, 1);
      if (end <= 1) break;
      const blockEnd = end + 1;
      if (close === "]" && cur[blockEnd] === "(") break;
      const block = cur.slice(0, blockEnd);
      const inner = cur.slice(1, end).trim();
      if (/[\r\n]/.test(inner)) break;
      if (!SEARCH_EXT_ROUTING_TAG_RE.test(block) && !SEARCH_AUTO_META_INNER_RE.test(inner)) break;
      const rest = cur.slice(blockEnd).replace(/^[\s:：\-—–·|]+/, "");
      if (!rest) return allowEmpty ? "" : orig;
      cur = rest;
    }
    return cur;
  }

  function formatSearchAttachLabel(names) {
    const uniq = [];
    const seen = new Set();
    for (const raw of names || []) {
      const name = cleanSearchAttachFilename(raw);
      if (!name || seen.has(name)) continue;
      seen.add(name);
      uniq.push(name);
    }
    if (!uniq.length) return tx("calico.attachMsg", "附件消息");
    return tx("search.attachName", "附件：{name}", { name: uniq.join("、") });
  }

  function cleanSearchHitSnippet(raw) {
    let s = scrubSearchPathsAndEmoji(raw);
    if (s.includes("[!")) s = s.replace(SEARCH_CALLOUT_INLINE_RE, "$1");
    if (s.toLowerCase().includes("[image:")) {
      const imgs = [];
      s = s.replace(SEARCH_IMAGE_TOKEN_RE, (_, p) => {
        if (p) imgs.push(p);
        return " ";
      });
      if (!s.trim() && imgs.length) return formatSearchAttachLabel(imgs);
    }
    return s.replace(/\s+/g, " ").trim();
  }

  function formatUserTimelineSnippet(eOrText) {
    const compact = (s) => String(s || "").replace(/\s+/g, " ").trim();
    const clip = (s) => (s.length > 140 ? s.slice(0, 140).trimEnd() + "…" : s);
    if (typeof eOrText === "string") {
      let s = scrubSearchPathsAndEmoji(eOrText);
      const imgs = [];
      if (s.toLowerCase().includes("[image:")) {
        s = s.replace(SEARCH_IMAGE_TOKEN_RE, (_, p) => {
          if (p) imgs.push(p);
          return " ";
        });
      }
      s = compact(s);
      s = stripSearchMetaPrefixes(s, imgs.length > 0);
      const attOnly = s.match(/^附件[：:]\s*(.+)$/);
      if (attOnly && attOnly[1]) {
        const parts = attOnly[1].split(/[、,]+/).map((p) => p.trim()).filter(Boolean);
        return clip(formatSearchAttachLabel(parts));
      }
      if (!s) {
        if (imgs.length) return clip(formatSearchAttachLabel(imgs));
        return /^\[image:[^\]]+\]$/i.test(eOrText.trim()) ? tx("calico.imageMsg", "图片消息") : "";
      }
      return clip(s);
    }
    const e = eOrText || {};
    let raw = scrubSearchPathsAndEmoji(e.text || "");
    const paths = [];
    let bodyRaw = raw;
    if (typeof splitUserAttachmentBlock === "function") {
      const split = splitUserAttachmentBlock(raw);
      bodyRaw = split.body;
      if (split.paths.length) paths.push(...split.paths);
    }
    let hadImageTok = false;
    if (bodyRaw.toLowerCase().includes("[image:")) {
      hadImageTok = true;
      bodyRaw = bodyRaw.replace(SEARCH_IMAGE_TOKEN_RE, (_, p) => {
        if (p) paths.push(p);
        return " ";
      });
    }
    if (!paths.length && Array.isArray(e.files) && e.files.length) paths.push(...e.files);
    let body = bodyRaw.trim()
      ? (typeof inPlaceReplySummaryText === "function"
        ? inPlaceReplySummaryText({ ...e, text: bodyRaw })
        : compact(bodyRaw))
      : "";
    body = compact(scrubSearchPathsAndEmoji(body));
    body = stripSearchMetaPrefixes(body, paths.length > 0);
    if (body) return clip(paths.length ? `${body} ${formatSearchAttachLabel(paths)}` : body);
    if (paths.length) return clip(formatSearchAttachLabel(paths));
    if (hadImageTok) return tx("calico.imageMsg", "图片消息");
    return clip(compact(raw));
  }

  function scrubSearchReplyPaths(raw) {
    let s = scrubSearchPathsAndEmoji(raw);
    if (!s) return "";
    return s.replace(SEARCH_REPLY_LOCAL_PATH_RE, (m, pre, p) => {
      const name = cleanSearchAttachFilename(p);
      return pre + (name || "");
    });
  }

  function splitUnescapedSearchPipes(raw) {
    const out = [];
    let cur = "";
    const s = String(raw || "");
    for (let i = 0; i < s.length; i++) {
      if (s[i] === "\\" && i + 1 < s.length && s[i + 1] === "|") {
        cur += "|";
        i++;
      } else if (s[i] === "|") {
        out.push(cur.trim());
        cur = "";
      } else {
        cur += s[i];
      }
    }
    out.push(cur.trim());
    return out;
  }

  function cleanSearchReplyInline(raw) {
    let s = String(raw || "")
      .replace(SEARCH_REPLY_HTML_TAG_RE, " ")
      .replace(SEARCH_REPLY_MD_IMG_RE, " ")
      .replace(SEARCH_IMAGE_TOKEN_RE, " ")
      .replace(/\[([^\]\n]+)\]\([^)\n]+\)/g, "$1")
      .replace(/\*\*|__|~~|`/g, "")
      .replace(SEARCH_REPLY_ITALIC_STAR_RE, "$1$2")
      .replace(SEARCH_REPLY_ESC_PUNCT_RE, "$1");
    return scrubSearchReplyPaths(s).replace(/\s+/g, " ").trim();
  }

  function formatSearchReplyMetricsLines(bodyLines) {
    const items = [];
    for (const rawLine of bodyLines || []) {
      const line = String(rawLine || "").trim().replace(SEARCH_REPLY_METRICS_BULLET_RE, "");
      if (!line || SEARCH_REPLY_METRICS_SEP_RE.test(line)) continue;
      let label = "", val = "";
      if (line.includes("|")) {
        const inner = line.replace(/^\|/, "").replace(/\|$/, "");
        const parts = splitUnescapedSearchPipes(inner);
        if (parts.length < 2) continue;
        label = cleanSearchReplyInline(parts[0]).replace(/[:：]+$/, "").trim();
        val = cleanSearchReplyInline(parts[1]);
      } else {
        const cm = line.match(SEARCH_REPLY_METRICS_COLON_RE);
        if (!cm) continue;
        label = cleanSearchReplyInline(cm[1]).replace(/[:：]+$/, "").trim();
        val = cleanSearchReplyInline(cm[2]);
      }
      if (label && val) items.push(`${label} ${val}`);
      if (items.length >= 4) break;
    }
    return items.join(" · ");
  }

  function formatSearchReplyStepsLines(bodyLines) {
    const items = [];
    for (const rawLine of bodyLines || []) {
      const line = String(rawLine || "").trim();
      if (!line || SEARCH_REPLY_HR_RE.test(line)) continue;
      const stripped = line.replace(SEARCH_REPLY_STEP_LEAD_RE, "");
      const cells = splitUnescapedSearchPipes(stripped).map((p) => cleanSearchReplyInline(p)).filter(Boolean);
      if (cells.length) items.push(cells.join(" "));
      if (items.length >= 3) break;
    }
    return items.join(" · ");
  }

  function formatTimelineReplySnippet(eOrText) {
    const isObj = eOrText && typeof eOrText === "object";
    let raw = String(isObj ? (eOrText.text || "") : (eOrText || "")).replace(/\r\n?/g, "\n");
    const pickCut = raw.indexOf("\n\n[The human picked");
    if (pickCut >= 0) raw = raw.slice(0, pickCut);
    const lines = raw.trim().split("\n");
    const proseParts = [];
    const codeFallback = [];
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const fm = line.match(SEARCH_REPLY_FENCE_OPEN_RE);
      if (fm) {
        const fenceCh = fm[2][0];
        const fenceLen = fm[2].length;
        const info = fm[3].trim();
        if (!(fenceCh === "`" && info.includes("`"))) {
          const closeRe = new RegExp(`^ {0,3}${fenceCh}{${fenceLen},}[ \\t]*$`);
          const body = [];
          let j = i + 1;
          while (j < lines.length && !closeRe.test(lines[j])) {
            body.push(lines[j]);
            j++;
          }
          i = j;
          const tag = (info.split(/\s+/)[0] || "").toLowerCase();
          if (tag === "metrics") {
            const s = formatSearchReplyMetricsLines(body);
            if (s) proseParts.push(s);
          } else if (tag === "steps") {
            const s = formatSearchReplyStepsLines(body);
            if (s) proseParts.push(s);
          } else if (tag === "svg" || tag === "mermaid" || tag === "html-card" || tag === "html") {
            // Skip raw markup/diagram code in 1-line summary.
          } else if (codeFallback.length < 2) {
            for (const bl of body) {
              const c = cleanSearchReplyInline(bl);
              if (c) {
                codeFallback.push(c);
                if (codeFallback.length >= 2) break;
              }
            }
          }
          continue;
        }
      }
      let trimmed = line.trim();
      if (!trimmed || SEARCH_REPLY_HR_RE.test(trimmed) || SEARCH_REPLY_TABLE_SEP_RE.test(trimmed)) continue;
      trimmed = trimmed.replace(SEARCH_REPLY_CALLOUT_RE, "");
      if (!proseParts.length) trimmed = stripSearchMetaPrefixes(trimmed, true);
      if (!trimmed) continue;
      if (trimmed.startsWith("|") || (trimmed.match(/\|/g) || []).length >= 2) {
        const inner = trimmed.replace(/^\|/, "").replace(/\|$/, "");
        const cells = splitUnescapedSearchPipes(inner).map((p) => cleanSearchReplyInline(p)).filter(Boolean);
        if (cells.length) proseParts.push(cells.join(" · "));
        continue;
      }
      trimmed = trimmed.replace(SEARCH_REPLY_TASK_LEAD_RE, "").replace(SEARCH_REPLY_LIST_LEAD_RE, "");
      let c = cleanSearchReplyInline(trimmed);
      if (c && !proseParts.length) c = stripSearchMetaPrefixes(c, true);
      if (c) proseParts.push(c);
    }
    const chosen = proseParts.length ? proseParts : codeFallback;
    let out = stripSearchMetaPrefixes(scrubSearchReplyPaths(chosen.join(" ")), true).replace(/\s+/g, " ").trim();
    if (!out && isObj && Array.isArray(eOrText.files) && eOrText.files.length) {
      out = formatSearchAttachLabel(eOrText.files);
    }
    if (!out) return "";
    return out.length > SEARCH_REPLY_SNIPPET_MAX ? out.slice(0, SEARCH_REPLY_SNIPPET_MAX).trimEnd() + "…" : out;
  }

  function normSearchThread(th) {
    const s = String(th || "").trim();
    return s || "chat:main";
  }

  function matchLocalCalicoReplyMap(entries) {
    const map = new Map();
    const raw = Array.isArray(entries) ? entries : [];
    if (!raw.length) return map;
    const ordered = [];
    const byId = new Map();
    for (let idx = 0; idx < raw.length; idx++) {
      const e = raw[idx];
      if (!e || !e.id) continue;
      if (typeof isPendingChatDelete === "function" && isPendingChatDelete(e.id)) continue;
      if (byId.has(e.id)) continue;
      byId.set(e.id, e);
      ordered.push({ e, ts: toValidTs(e.at), n: entryIdNum(e.id), idx });
    }
    ordered.sort((a, b) => {
      if (a.ts && b.ts && a.ts !== b.ts) return a.ts - b.ts;
      if (a.n && b.n && a.n !== b.n) return a.n - b.n;
      return a.idx - b.idx;
    });

    const directRe = new Map();
    const directOrigin = new Map();
    const calicoAt = new Map();
    for (let i = 0; i < ordered.length; i++) {
      const { e, ts } = ordered[i];
      if (e.role !== "calico") continue;
      if (e.tone === "peer-note" || e.tone === "quota-switch") continue;
      if (Array.isArray(e.switch_options) && e.switch_options.length) continue;
      const snip = formatTimelineReplySnippet(e);
      if (!snip) continue;
      const refId = String(e.in_reply_to || e.re?.entry || "").trim();
      const originId = !refId ? String(e.turn_origin || "").trim() : "";
      const seqBlocked = !!(
        refId || originId || String(e.ref || "").trim()
        || String(e.re?.worker || "").trim()
        || String(e.re?.who || "").trim() === "定时"
      );
      const info = {
        idx: i,
        e,
        ts,
        thread: normSearchThread(e.thread),
        topic: cleanTopicText(e.topic || ""),
        topicKey: normalizeTopicKey(cleanTopicText(e.topic || "")),
        snippet: snip,
        seqBlocked,
      };
      calicoAt.set(i, info);
      if (refId) directRe.set(refId, info);
      else if (originId) directOrigin.set(originId, info);
    }
    if (!calicoAt.size) return map;

    for (let i = 0; i < ordered.length; i++) {
      const { e: u, ts: uTs } = ordered[i];
      if (u.role !== "user") continue;
      const uThread = normSearchThread(u.thread);
      let uTopicRaw = cleanTopicText(u.topic || "");
      if (!uTopicRaw && u.in_place && u.re?.entry) {
        const parent = byId.get(u.re.entry);
        if (parent?.topic) uTopicRaw = cleanTopicText(parent.topic);
      }
      const uTopicKey = normalizeTopicKey(uTopicRaw);
      const validDirect = (cand) => !!(
        cand && cand.idx > i && cand.thread === uThread
        && (!uTs || !cand.ts || cand.ts >= uTs)
      );
      let chosen = null;
      const dRe = directRe.get(u.id);
      const dOr = directOrigin.get(u.id);
      if (validDirect(dRe)) {
        chosen = dRe;
      } else if (validDirect(dOr)) {
        chosen = dOr;
      } else if (!u.silent_ack) {
        for (let j = i + 1; j < ordered.length; j++) {
          const next = ordered[j].e;
          if (normSearchThread(next.thread) !== uThread) continue;
          if (next.role === "user") {
            if (u.in_place || !next.in_place) break;
            continue;
          }
          if (next.role !== "calico") continue;
          const cand = calicoAt.get(j);
          if (!cand || cand.seqBlocked) continue;
          if (uTs && cand.ts && cand.ts < uTs) continue;
          if (uTopicKey && cand.topicKey && uTopicKey !== cand.topicKey) continue;
          chosen = cand;
          break;
        }
      }
      if (chosen) map.set(u.id, { snippet: chosen.snippet, topic: chosen.topic });
    }
    return map;
  }

  function resolveLocalReplySnippetMap() {
    const known = typeof allKnownEntries === "function" ? allKnownEntries() : (Array.isArray(sup?.entries) ? sup.entries : []);
    return matchLocalCalicoReplyMap(known);
  }

  function collectLocalUserTimelineSeed() {
    const src = Array.isArray(sup?.entries) ? sup.entries : [];
    if (!src.length) return [];
    const known = typeof allKnownEntries === "function" ? allKnownEntries() : src;
    const byId = new Map();
    for (const k of known) {
      if (k?.id) byId.set(k.id, k);
    }
    const replyMap = matchLocalCalicoReplyMap(known);
    const out = [];
    const seen = new Set();
    for (let i = src.length - 1; i >= 0; i--) {
      const e = src[i];
      if (!e || !e.id || e.role !== "user" || seen.has(e.id)) continue;
      if (typeof isPendingChatDelete === "function" && isPendingChatDelete(e.id)) continue;
      seen.add(e.id);
      let targetId = "";
      if (e.in_place && e.re?.entry) {
        let tid = typeof resolveVisibleEntryId === "function" ? resolveVisibleEntryId(e.id, known) : e.re.entry;
        if (!tid || tid === e.id) tid = e.re.entry;
        if (tid && tid !== e.id) targetId = tid;
      }
      const matched = replyMap.get(e.id) || null;
      let topic = cleanTopicText(e.topic || "");
      if (!topic && targetId && byId.get(targetId)?.topic) {
        topic = cleanTopicText(byId.get(targetId).topic);
      }
      if (!topic && matched?.topic) {
        topic = matched.topic;
      }
      out.push({
        id: e.id,
        role: "user",
        at: e.at,
        snippet: formatUserTimelineSnippet(e),
        reply_snippet: matched?.snippet || "",
        topic,
        in_place: !!e.in_place,
        target_id: targetId,
        source_label: e.source_label || "",
      });
    }
    out.sort((a, b) => entryIdNum(b.id) - entryIdNum(a.id) || toValidTs(b.at) - toValidTs(a.at));
    return out;
  }

  function cleanSearchTopicTitle(raw) {
    const s = typeof cleanNotebookTitle === "function" ? cleanNotebookTitle(raw) : cleanTopicText(raw);
    return s || cleanTopicText(raw);
  }

  function collectLocalTopics() {
    const src = [...(Array.isArray(sup?.topics) ? sup.topics : []), ...(Array.isArray(sup?.threads) ? sup.threads : [])];
    const out = [];
    const seenRoot = new Set();
    for (const t of src) {
      const rootId = String(t?.root_id || "").trim();
      if (!rootId || seenRoot.has(rootId)) continue;
      const latestId = String(t.latest_id || rootId).trim();
      if (typeof isPendingChatDelete === "function" && isPendingChatDelete(latestId || rootId)) continue;
      const rawTopic = cleanTopicText(t.topic || "");
      const totalCount = Number(t.total_count) || 0;
      if (!rawTopic && totalCount < 2) continue;
      const title = cleanSearchTopicTitle(t.title || rawTopic);
      if (!title) continue;
      seenRoot.add(rootId);
      const fullTitle = cleanSearchTopicTitle(t.full_title || "") || title;
      const topic = rawTopic || title;
      const topicKey = normalizeTopicKey(topic);
      const entryIds = Array.isArray(t.entry_ids) ? t.entry_ids.map((x) => String(x || "").trim()).filter(Boolean) : [];
      out.push({
        key: rawTopic && topicKey ? "tp:" + topicKey : "tp:r:" + rootId,
        topic,
        topicKey,
        title,
        fullTitle,
        preview: cleanSearchHitSnippet(t.preview || ""),
        atMs: toValidTs(t.latest_at),
        rootId,
        latestId,
        focusId: String(t.focus_id || latestId || rootId).trim(),
        entryId: latestId || rootId,
        entryIds,
        totalCount,
        pinned: !!t.pinned,
        local: true,
      });
    }
    out.sort((a, b) => (b.atMs || 0) - (a.atMs || 0) || entryIdNum(b.latestId) - entryIdNum(a.latestId));
    return out;
  }

  function searchTopicsLocal(q) {
    const raw = String(q || "").trim().toLowerCase();
    if (!raw) return collectLocalTopics();
    const terms = [...new Set(raw.split(/\s+/).filter(Boolean))];
    if (!terms.length) return collectLocalTopics();
    const scored = [];
    for (const item of collectLocalTopics()) {
      const titleLow = `${item.title} ${item.fullTitle} ${item.topic}`.toLowerCase();
      const hayLow = item.preview ? `${titleLow} ${item.preview.toLowerCase()}` : titleLow;
      if (!terms.every((tm) => hayLow.includes(tm))) continue;
      const normTitle = item.title.toLowerCase();
      const normTopic = item.topic.toLowerCase();
      let rank = 3;
      if (normTitle === raw || normTopic === raw) rank = 0;
      else if (terms.every((tm) => titleLow.includes(tm))) {
        rank = normTitle.startsWith(terms[0]) || normTopic.startsWith(terms[0]) ? 1 : 2;
      }
      scored.push({ item, rank });
    }
    scored.sort((a, b) => a.rank - b.rank
      || Number(b.item.pinned) - Number(a.item.pinned)
      || (b.item.atMs || 0) - (a.item.atMs || 0)
      || entryIdNum(b.item.latestId) - entryIdNum(a.item.latestId));
    return scored.map((x) => x.item);
  }

  function mergeTopicSearchResults(q, localList, remoteData) {
    const out = Array.isArray(localList) ? localList.slice() : [];
    const seenKeys = new Set();
    const seenEntries = new Set();
    for (const item of out) {
      if (item.topicKey) seenKeys.add(item.topicKey);
      const tkTitle = normalizeTopicKey(item.title);
      if (tkTitle) seenKeys.add(tkTitle);
      if (item.rootId) seenEntries.add(item.rootId);
      if (item.latestId) seenEntries.add(item.latestId);
      for (const eid of item.entryIds || []) seenEntries.add(eid);
    }
    const remoteHits = Array.isArray(remoteData?.results) ? remoteData.results : [];
    for (const h of remoteHits) {
      const rt = h?.route || {};
      const rawTopic = cleanTopicText(rt.topic || "");
      if (!rawTopic) continue;
      const thread = String(rt.thread || h.thread || "").trim();
      if (thread && thread !== "chat:main") continue;
      const topicKey = normalizeTopicKey(rawTopic);
      if (!topicKey || seenKeys.has(topicKey)) continue;
      const rawEntry = String(rt.entry || "").trim();
      const safeEntry = /^e\d+$/.test(rawEntry) ? rawEntry : "";
      if (safeEntry && seenEntries.has(safeEntry)) continue;
      seenKeys.add(topicKey);
      if (safeEntry) seenEntries.add(safeEntry);
      const title = cleanSearchTopicTitle(h.title || rawTopic) || rawTopic;
      out.push({
        key: "tp:" + topicKey,
        topic: rawTopic,
        topicKey,
        title,
        fullTitle: title,
        preview: "",
        atMs: toValidTs(h.at),
        rootId: "",
        latestId: "",
        focusId: "",
        entryId: safeEntry,
        entryIds: safeEntry ? [safeEntry] : [],
        totalCount: 0,
        pinned: false,
        local: false,
      });
    }
    return out;
  }

  function buildSearchListParts(vm) {
    const {
      q, isTopicMode, isMineMode, isEmptyQuery, isOverview,
      timelineHits, timelineHasMore, mineOverviewHasMore, moreLoading,
      shownTopics, totalTopics, topicHasMore, topicsExpanded,
      activeHits, hitsHasMore, hitsNextCursor,
      shownTasks, totalTasks, workerHasMore, tasksExpanded,
      memResults, searchPending,
    } = vm;
    const flat = [];
    const parts = [];
    let optIdx = 0;

    if (timelineHits.length) {
      const mineMoreBtn = mineOverviewHasMore
        ? `<button type="button" class="ss-group-more" data-act="ss-switch-scope" data-scope="mine" aria-label="${esc(tx("search.viewAllMineAria", "查看全部我最近发过的"))}">${esc(tx("search.viewAll", "查看全部"))}</button>`
        : "";
      parts.push(`<div class="ss-group-head" role="presentation"><span>${esc(tx("search.groupMyRecent", "我最近发过的"))}</span>${mineMoreBtn}</div>`);
      timelineHits.forEach((h) => {
        const idx = optIdx++;
        flat.push({ kind: "hit", key: "h:" + (h.id || idx), hit: h });
        const at = +new Date(h.at) || 0;
        const whenStr = at ? formatCalendarTimeCompact(at) : "";
        const whenTip = at ? fullTime(at) : "";
        const topicLbl = h.topic ? cleanSearchTopicTitle(h.topic) : "";
        const topicHtml = topicLbl ? `<span class="ss-topic-tag" title="${esc(topicLbl)}">${esc(topicLbl)}</span>` : "";
        const summary = formatUserTimelineSnippet(String(h.snippet || ""));
        const replySummary = h.reply_snippet ? formatTimelineReplySnippet(String(h.reply_snippet)) : "";
        const replyAria = replySummary ? tx("search.replyPrefixAria", "{name} 回复：", { name: identityDisplayName() }) : "";
        const replyHtml = replySummary
          ? `<div class="ss-tl-reply"><span class="visually-hidden">${esc(replyAria)}</span><span class="ss-tl-reply-text">${esc(replySummary)}</span></div>`
          : "";
        const targetAttr = h.target_id ? ` data-target-id="${esc(h.target_id)}"` : "";
        parts.push(`<button type="button" class="ss-item is-timeline" id="ss-opt-${idx}" role="option" aria-selected="false" data-ss-idx="${idx}" data-hit-id="${esc(h.id)}"${targetAttr}>
          <div class="ss-tl-row"><span class="ss-tl-text">${esc(summary)}</span>${topicHtml}<span class="ss-when"${whenTip ? ` title="${esc(whenTip)}"` : ""}>${esc(whenStr)}</span></div>${replyHtml}
        </button>`);
      });
      if (!isOverview && (timelineHasMore || moreLoading)) {
        const moreLbl = moreLoading ? tx("search.loadingOlder", "正在加载…") : tx("search.loadOlder", "加载更早");
        parts.push(`<button type="button" class="ss-load-more" data-act="ss-load-more"${moreLoading ? ` disabled aria-busy="true"` : ""}>${esc(moreLbl)}</button>`);
      }
    }

    if (shownTopics.length) {
      let topicMoreBtn = "";
      if (isOverview && totalTopics > SEARCH_TOPIC_COLLAPSED_N) {
        topicMoreBtn = `<button type="button" class="ss-group-more" data-act="ss-switch-scope" data-scope="topic" aria-label="${esc(tx("search.viewAllTopicsAria", "查看全部最近话题"))}">${esc(tx("search.viewAll", "查看全部"))}</button>`;
      } else if (!isTopicMode && !isOverview && totalTopics > SEARCH_TOPIC_COLLAPSED_N) {
        const topicExpandLabel = topicHasMore
          ? tx("search.topicsExpandShown", "展开 {n} 个", { n: totalTopics })
          : tx("search.tasksExpandAll", "展开全部 {n} 个", { n: totalTopics });
        topicMoreBtn = `<button type="button" class="ss-group-more" data-act="ss-topics-toggle" aria-expanded="${topicsExpanded}">${esc(topicsExpanded ? tx("search.tasksCollapse", "收起") : topicExpandLabel)}</button>`;
      }
      const topicGroupTitle = isOverview ? tx("search.groupRecentTopics", "最近话题") : tx("search.groupTopics", "话题");
      parts.push(`<div class="ss-group-head${timelineHits.length ? " has-sep" : ""}" role="presentation"><span>${esc(topicGroupTitle)}</span>${topicMoreBtn}</div>`);
      shownTopics.forEach((tp, ti) => {
        const idx = optIdx++;
        flat.push({ kind: "topic", key: tp.key, topic: tp });
        const titleHtml = q ? highlightTermsHTML(tp.title, q) : esc(tp.title);
        const whenStr = tp.atMs ? ((isTopicMode || isOverview) ? formatCalendarTimeCompact(tp.atMs) : sepTime(tp.atMs)) : "";
        const whenTip = tp.atMs ? fullTime(tp.atMs) : "";
        const cntHtml = tp.totalCount > 0 ? `<span class="ss-state-txt">${esc(tx("search.topicMsgCount", "{n} 条", { n: tp.totalCount }))}</span>` : "";
        const pinHtml = tp.pinned ? `<span class="ss-topic-pin" aria-hidden="true">${ICON_TOPIC_PIN_FILLED}</span>` : "";
        const snipHtml = tp.preview ? `<div class="ss-snip">${q ? highlightTermsHTML(tp.preview, q) : esc(tp.preview)}</div>` : "";
        parts.push(`<button type="button" class="ss-item${isOverview ? " is-topic-compact" : ""}" id="ss-opt-${idx}" role="option" aria-selected="false" data-ss-idx="${idx}" data-topic-idx="${ti}">
          <div class="ss-top"><span class="ss-topic-ico" aria-hidden="true"><svg viewBox="0 0 16 16"><path d="M2.5 3.5h11a1 1 0 0 1 1 1v6.2a1 1 0 0 1-1 1H6.3l-2.8 2.1v-2.1h-1a1 1 0 0 1-1-1V4.5a1 1 0 0 1 1-1Z"/></svg></span><span class="ss-who task">${titleHtml}</span>${pinHtml}${cntHtml}<span class="ss-when"${whenTip ? ` title="${esc(whenTip)}"` : ""}>${esc(whenStr)}</span></div>
          ${snipHtml}
        </button>`);
      });
    }

    if (activeHits.length) {
      if (shownTopics.length || shownTasks.length || memResults.length) {
        parts.push(`<div class="ss-group-head${shownTopics.length ? " has-sep" : ""}" role="presentation"><span>${esc(tx("search.groupChats", "对话"))}</span></div>`);
      }
      activeHits.forEach((h) => {
        const idx = optIdx++;
        flat.push({ kind: "hit", key: "h:" + (h.id || idx), hit: h });
        const who = h.role === "user" ? tx("common.you", "你") : h.role === "event" ? tx("search.event", "事件") : identityDisplayName();
        const at = +new Date(h.at) || 0;
        const srcLbl = cleanSourceBadgeLabel(h.source_label);
        const srcHtml = srcLbl ? `<span class="ss-src" title="${esc(srcLbl)}">${esc(srcLbl)}</span>` : "";
        const topicLbl = h.topic ? cleanSearchTopicTitle(h.topic) : "";
        const topicHtml = topicLbl ? `<span class="ss-topic-tag" title="${esc(topicLbl)}">${esc(topicLbl)}</span>` : "";
        const targetAttr = h.target_id ? ` data-target-id="${esc(h.target_id)}"` : "";
        const cleanSnip = cleanSearchHitSnippet(h.snippet);
        parts.push(`<button type="button" class="ss-item" id="ss-opt-${idx}" role="option" aria-selected="false" data-ss-idx="${idx}" data-hit-id="${esc(h.id)}"${targetAttr}>
          <div class="ss-top"><span class="ss-who ${h.role === "user" ? "user" : h.role === "event" ? "task" : "calico"}">${esc(who)}</span>${topicHtml}${srcHtml}<span class="ss-when"${at ? ` title="${esc(fullTime(at))}"` : ""}>${esc(at ? sepTime(at) : "")}</span></div>
          <div class="ss-snip">${highlightTermsHTML(cleanSnip, q)}</div>
        </button>`);
      });
      if (isMineMode && !searchPending && hitsHasMore && hitsNextCursor) {
        const moreLbl = moreLoading ? tx("search.loadingOlder", "正在加载…") : tx("search.loadOlder", "加载更早");
        parts.push(`<button type="button" class="ss-load-more" data-act="ss-load-more"${moreLoading ? ` disabled aria-busy="true"` : ""}>${esc(moreLbl)}</button>`);
      }
    }

    if (shownTasks.length) {
      const expandLabel = workerHasMore
        ? tx("search.tasksExpandShown", "展开 {n} 个", { n: totalTasks })
        : tx("search.tasksExpandAll", "展开全部 {n} 个", { n: totalTasks });
      const moreBtn = totalTasks > SEARCH_TASK_COLLAPSED_N
        ? `<button type="button" class="ss-group-more" data-act="ss-tasks-toggle" aria-expanded="${tasksExpanded}">${esc(tasksExpanded ? tx("search.tasksCollapse", "收起") : expandLabel)}</button>`
        : "";
      const groupTitle = isEmptyQuery ? tx("search.groupArchived", "已归档任务") : tx("search.groupTasks", "任务");
      parts.push(`<div class="ss-group-head${timelineHits.length || shownTopics.length || activeHits.length ? " has-sep" : ""}" role="presentation"><span>${esc(groupTitle)}</span>${moreBtn}</div>`);
      const parsedTaskQ = isEmptyQuery ? { statusFilter: "archived", textQuery: "" } : parseTaskStatusPrefix(q);
      const groupTasksByDay = isEmptyQuery || (!parsedTaskQ.textQuery && (parsedTaskQ.statusFilter === "archived" || parsedTaskQ.statusFilter === "ended"));
      let lastTaskDayKey = "";
      shownTasks.forEach((t, ti) => {
        const idx = optIdx++;
        flat.push({ kind: "task", key: "t:" + t.key, task: t });
        if (groupTasksByDay) {
          const dk = localCalendarDayKey(t.timeMs) || "unknown";
          if (dk !== lastTaskDayKey) {
            lastTaskDayKey = dk;
            const dLabel = formatSubtleDayLabel(t.timeMs) || tx("mem.bucketEarlier", "更早");
            parts.push(`<div class="ss-day-head" role="presentation" data-day="${esc(dk)}">${esc(dLabel)}</div>`);
          }
        }
        const isLiveTask = t.stateBucket === "active" || t.stateBucket === "blocked";
        let whenStr = "", whenTip = "";
        if (isLiveTask) {
          const stMs = toValidTs(t.startedMs) || toValidTs(t.timeMs);
          whenStr = stMs ? formatCompactElapsed(stMs) : "";
          whenTip = stMs ? tx("side.startedAtTip", "启动于 {time}", { time: fullTime(stMs) }) : "";
        } else {
          const ts = toValidTs(t.timeMs);
          whenStr = ts ? (groupTasksByDay ? formatHHMM24(ts) : formatCalendarTimeCompact(ts)) : "";
          whenTip = ts ? fullTime(ts) : "";
        }
        const snipHtml = t.briefSnippet ? `<div class="ss-snip">${highlightTermsHTML(t.briefSnippet, t.highlightQuery)}</div>` : "";
        const status = t.dotCls === "active" && t.effStatus;
        const dot = ["working", "starting", "running", "retrying", "waiting"].includes(status)
          ? "dot " + status : "ss-dot " + t.dotCls;
        const stateCls = t.isAttn ? " is-attn" : t.isArchivedWorker ? " is-archived" : "";
        parts.push(`<button type="button" class="ss-item" id="ss-opt-${idx}" role="option" aria-selected="false" data-ss-idx="${idx}" data-task-idx="${ti}">
          <div class="ss-top"><span class="${esc(dot)}" aria-hidden="true"></span><span class="ss-who task">${highlightTermsHTML(t.displayTitle, t.highlightQuery)}</span><span class="ss-state-txt${stateCls}">${esc(t.stateLabel)}</span><span class="ss-when"${whenTip ? ` title="${esc(whenTip)}"` : ""}>${esc(whenStr)}</span></div>
          ${snipHtml}
        </button>`);
      });
    }

    if (memResults.length) {
      parts.push(`<div class="ss-group-head${shownTopics.length || activeHits.length || shownTasks.length ? " has-sep" : ""}" role="presentation"><span>${esc(tx("search.groupMemory", "记忆"))}</span></div>`);
      memResults.forEach((m, mi) => {
        const idx = optIdx++;
        const route = m.route || {};
        const memPath = String(route.path || m.id || "").trim();
        flat.push({ kind: "memory", key: "m:" + (memPath || idx), memory: m });
        const titleStr = String(m.title || memPath || "").trim();
        const pathBadge = memPath && memPath !== titleStr ? `<span class="ss-src" title="${esc(memPath)}">${esc(memPath)}</span>` : "";
        const at = +new Date(m.at) || 0;
        const cleanMemSnip = m.snippet ? cleanSearchHitSnippet(m.snippet) : "";
        const snipHtml = cleanMemSnip ? `<div class="ss-snip">${highlightTermsHTML(cleanMemSnip, q)}</div>` : "";
        parts.push(`<button type="button" class="ss-item" id="ss-opt-${idx}" role="option" aria-selected="false" data-ss-idx="${idx}" data-mem-idx="${mi}">
          <div class="ss-top"><span class="ss-who task">${highlightTermsHTML(titleStr, q)}</span>${pathBadge}<span class="ss-when"${at ? ` title="${esc(fullTime(at))}"` : ""}>${esc(at ? sepTime(at) : "")}</span></div>
          ${snipHtml}
        </button>`);
      });
    }

    return { html: parts.join(""), flat };
  }

  function buildSearchEmptyView({ q, isTopicMode, isMineMode, workerHasMore }) {
    const hint = isTopicMode
      ? tx("search.hintTopicEmpty", "未找到匹配标题，可切换搜索全部对话正文")
      : isMineMode
        ? tx("search.hintMineEmpty", "未找到我发过的匹配消息，可切换搜索全部")
        : workerHasMore
          ? tx("search.hintWorkerMore", "还有任务命中，缩小关键词范围可查看")
          : tx("search.hintEmpty", "换个关键词或减少筛选词试试");
    const html = isTopicMode
      ? `<div class="ss-empty"><div class="ss-empty-msg">${esc(tx("search.emptyTopic", "没有找到包含「{q}」的历史话题", { q }))}</div><button type="button" class="ss-empty-act" data-act="ss-widen-all">${esc(tx("search.widenAll", "搜索全部对话与任务"))}</button></div>`
      : isMineMode
        ? `<div class="ss-empty"><div class="ss-empty-msg">${esc(tx("search.emptyMine", "没有找到我发过的包含「{q}」的消息", { q }))}</div><button type="button" class="ss-empty-act" data-act="ss-widen-all">${esc(tx("search.widenAll", "搜索全部对话与任务"))}</button></div>`
        : `<div class="ss-empty">${esc(tx("search.empty", "没有找到包含「{q}」的对话或任务", { q }))}</div>`;
    return { hint, html, meta: tx("search.countTotal", "{total} 条", { total: 0 }) };
  }

  function buildSearchHintText({ isTopicMode, isMineMode, isEmptyQuery, isOverview, hasTimelineHits, hasOverviewTopics, workerHasMore, partial, totalCount, shownCount }) {
    if (isTopicMode) {
      return isEmptyQuery
        ? tx("search.hintTopicBrowse", "输入关键词搜索全部历史话题 · 回车打开话题抽屉")
        : partial
          ? tx("search.hintMore", "共 {total} 条命中，当前展示 {shown} 条", { total: totalCount, shown: shownCount })
          : tx("search.hintTopicJump", "回车或点击打开话题抽屉");
    }
    if (isEmptyQuery && isMineMode) {
      return tx("search.hintMyRecent", "回车或点击定位到主对话 · 向下滚动加载更早");
    }
    if (isOverview) {
      return (hasTimelineHits || hasOverviewTopics)
        ? tx("search.hintOverview", "输入关键词搜全库 · 回车定位或打开")
        : tx("search.hintArchived", "输入关键词搜索对话或任务 · 回车打开只读归档");
    }
    if (isMineMode) {
      return partial
        ? tx("search.hintMore", "共 {total} 条命中，当前展示 {shown} 条", { total: totalCount, shown: shownCount })
        : tx("search.hintMineJump", "回车或点击定位到我发过的消息");
    }
    if (workerHasMore) return tx("search.hintWorkerMore", "还有任务命中，缩小关键词范围可查看");
    return partial
      ? tx("search.hintMore", "共 {total} 条命中，当前展示 {shown} 条", { total: totalCount, shown: shownCount })
      : tx("search.hintJump", "回车或点击打开任务或定位消息");
  }
