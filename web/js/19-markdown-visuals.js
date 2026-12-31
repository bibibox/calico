  const mdCache = new Map();
  const mdCacheImgKeys = new Set();
  const mdCacheMathKeys = new Set();
  const mdCacheCiteKeys = new Set();
  let _mdCiteSyncSig = "";
  let _citeKnownRef = null, _citeKnownLen = -1, _citeKnownMap = null;
  function workerLinkStatus(w, a) {
    if (w && w.ended) return (w.status === "error" || w.status === "failed") ? "error" : "ended";
    const st = w ? (workerStatus(w) || w.status || "") : (a ? (effectiveAgentStatus(a) || "") : "");
    if (st === "error" || st === "retrying" || st === "blocked" || st === "waiting" || st === "done") return st;
    if (st === "working" || st === "starting" || st === "running") return "working";
    return "idle";
  }
  // A run's status by its ID only: a newer run that took the name has another
  // ID, and a run no longer listed has ended.
  function workerRefStatus(id) {
    const w = (sup.workers || []).find((x) => x?.id && x.id.replace("_", "") === id);
    return w ? workerLinkStatus(w, null) : "ended";
  }
  function invalidateMdCacheForImage(p) {
    if (!p || !mdCacheImgKeys.size) return;
    const baseName = p.split("/").pop() || "";
    for (const k of [...mdCacheImgKeys]) {
      const rendered = mdCache.get(k);
      if (rendered === undefined) { mdCacheImgKeys.delete(k); continue; }
      if (k.includes(p) || (baseName && k.includes(baseName)) || rendered.includes(p)) {
        mdCache.delete(k);
        mdCacheImgKeys.delete(k);
        mdCacheMathKeys.delete(k);
        mdCacheCiteKeys.delete(k);
      }
    }
  }
  function parseMdCacheKey(cacheKey) {
    let s = cacheKey;
    let basePath = "";
    if (s.startsWith("\u0004")) {
      const end = s.indexOf("\u0005");
      if (end > 0) {
        basePath = s.slice(1, end);
        s = s.slice(end + 1);
      }
    }
    const output = /^\u0006(\d+)\u0007([^\u0007]*)\u0007/.exec(s);
    if (output) return { rawKey: s.slice(output[0].length), opts: { basePath, output: { at: +output[1], machine: output[2] } } };
    const baseOpts = basePath ? { basePath } : null;
    if (!s.startsWith("\u0002")) return { rawKey: s, opts: baseOpts };
    const rest = s.slice(1);
    const sep = rest.indexOf("\u0003");
    if (sep >= 0) {
      const exStr = rest.slice(0, sep);
      const excludePathImages = exStr ? new Set(exStr.split("\u001f").filter(Boolean)) : null;
      return { rawKey: rest.slice(sep + 1), opts: { ...(baseOpts || {}), includePathImages: true, excludePathImages } };
    }
    return { rawKey: rest, opts: { ...(baseOpts || {}), includePathImages: true } };
  }
  function currentMdCiteSig() {
    const pIds = [...activeCardPendingIdSet()].sort().join(",");
    const dis = dismissedLocal.size ? [...dismissedLocal].join(",") : "";
    const pk = pickedReplyOpts.size ? [...pickedReplyOpts.keys()].join(",") : "";
    const knownLen = typeof allKnownEntries === "function" ? (allKnownEntries()?.length || 0) : 0;
    return `${curLang()}|${knownLen}|${pIds}|${dis}|${pk}|${workerStateFingerprint()}`;
  }
  function syncMdCiteCache() {
    if (!mdCacheCiteKeys.size) return;
    const sig = currentMdCiteSig();
    if (sig === _mdCiteSyncSig) return;
    _mdCiteSyncSig = sig;
    for (const cacheKey of [...mdCacheCiteKeys]) {
      mdCache.delete(cacheKey);
      mdCacheImgKeys.delete(cacheKey);
      mdCacheMathKeys.delete(cacheKey);
      mdCacheCiteKeys.delete(cacheKey);
    }
  }
  function md(src, opts = null) {
    syncMdCiteCache();
    const rawKey = String(src || "");
    if (opts && opts.noCache) {
      return mdRender(rawKey, opts);
    }
    const includePathImages = !!(opts && opts.includePathImages);
    const basePath = opts && typeof opts.basePath === "string" ? opts.basePath.trim() : "";
    const exArr = includePathImages && opts?.excludePathImages?.size ? [...opts.excludePathImages].sort() : null;
    const basePrefix = basePath ? "\u0004" + basePath + "\u0005" : "";
    const key = basePrefix + (opts?.output
      ? "\u0006" + opts.output.at + "\u0007" + opts.output.machine + "\u0007" + rawKey
      : includePathImages
      ? (exArr ? "\u0002" + exArr.join("\u001f") + "\u0003" + rawKey : "\u0002" + rawKey)
      : rawKey);
    let out = mdCache.get(key);
    if (out === undefined) {
      out = mdRender(rawKey, opts);
      if (mdCache.size > 8000) {
        const oldest = mdCache.keys().next().value;
        mdCache.delete(oldest);
        mdCacheImgKeys.delete(oldest);
        mdCacheMathKeys.delete(oldest);
        mdCacheCiteKeys.delete(oldest);
      }
      mdCache.set(key, out);
      if (out.includes("md-thumb") || out.includes("md-img-btn")) mdCacheImgKeys.add(key);
      if (out.includes("md-math-pending")) mdCacheMathKeys.add(key);
      if (out.includes("cite-pill") || out.includes("worker-link")) {
        mdCacheCiteKeys.add(key);
        _mdCiteSyncSig = currentMdCiteSig();
      }
    }
    return out;
  }
  let mathHydrating = false;
  function hydratePendingMath(root) {
    const scope = root || (typeof document !== "undefined" ? document : null);
    if (!scope || typeof scope.querySelectorAll !== "function") return;
    const pending = [];
    if (scope.classList?.contains?.("md-math-pending") && (scope.dataset?.tex || scope.getAttribute?.("data-tex"))) {
      pending.push(scope);
    }
    for (const p of scope.querySelectorAll(".md-math-pending[data-tex]") || []) pending.push(p);
    if (!pending.length) return;
    const getK = () => (typeof katex !== "undefined" ? katex : (typeof globalThis !== "undefined" ? globalThis.katex : null));
    const applyAll = () => {
      const k = getK();
      if (!k || typeof k.renderToString !== "function") return;
      for (const cacheKey of [...mdCacheMathKeys]) {
        mdCacheMathKeys.delete(cacheKey);
        if (!mdCache.has(cacheKey)) continue;
        const { rawKey, opts } = parseMdCacheKey(cacheKey);
        const freshHtml = mdRender(rawKey, opts);
        mdCache.set(cacheKey, freshHtml);
        if (freshHtml.includes("md-thumb") || freshHtml.includes("md-img-btn")) mdCacheImgKeys.add(cacheKey);
      }
      const docNodes = (typeof document !== "undefined" && typeof document.querySelectorAll === "function")
        ? document.querySelectorAll(".md-math-pending[data-tex]")
        : pending;
      withCalicoStreamScrollAnchor($("#super-thread"), () => {
        for (const el of [...docNodes]) {
          if (el.isConnected === false) continue;
          const tex = el.dataset?.tex || "";
          if (!tex) continue;
          const rendered = renderMath(tex, el.dataset?.display === "1", el.dataset?.inlineWrap === "1");
          const parsed = parseSuperNode(rendered);
          if (parsed && el.parentNode) {
            if (typeof el.replaceWith === "function") el.replaceWith(parsed);
            else el.parentNode.replaceChild(parsed, el);
          }
        }
      });
      reconcileActiveThreadScrollPins();
    };
    const kNow = getK();
    if (kNow && typeof kNow.renderToString === "function") {
      applyAll();
      return;
    }
    if (mathHydrating) return;
    mathHydrating = true;
    ensureKaTeX().then((k) => {
      mathHydrating = false;
      if (k && typeof k.renderToString === "function") applyAll();
    }).catch(() => { mathHydrating = false; });
  }
  const URL_RE = /(?<![A-Za-z0-9_\/])https?:\/\/[^\x00-\x20<>\x7f-\uffff]+/g;
  const unesc = (s) => s.replace(/&(amp|lt|gt|quot|#39);/g, (m) => ({ "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": '"', "&#39;": "'" }[m]));
  function urlLabel(u) {
    const s = u.replace(/^https?:\/\//, "").replace(/\/$/, "");
    return s.length > 42 ? s.slice(0, 40) + "…" : s;
  }
  const ICON_EP_PR = '<svg class="ep-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="4.5" cy="3.75" r="1.75"/><circle cx="4.5" cy="12.25" r="1.75"/><circle cx="11.5" cy="12.25" r="1.75"/><path d="M4.5 5.5v5M11.5 10.5V6.25a2 2 0 0 0-2-2H8"/><path d="M9.5 2.75 8 4.25l1.5 1.5"/></svg>';
  const ICON_EP_ISSUE = '<svg class="ep-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><circle cx="8" cy="8" r="5.5"/><circle cx="8" cy="8" r="1.25" fill="currentColor" stroke="none"/></svg>';
  const ICON_EP_RELEASE = '<svg class="ep-ico" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.75 7.6V3.5a.75.75 0 0 1 .75-.75h4.1a.75.75 0 0 1 .53.22l5.15 5.15a1 1 0 0 1 0 1.41l-3.75 3.75a1 1 0 0 1-1.41 0L2.97 8.13a.75.75 0 0 1-.22-.53Z"/><circle cx="5.75" cy="5.75" r=".85" fill="currentColor" stroke="none"/></svg>';
  function parseGitEntityUrl(rawUrl) {
    let u;
    try { u = new URL(rawUrl); } catch { return null; }
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    const host = (u.hostname || "").toLowerCase();
    const isGitHub = host === "github.com" || host === "www.github.com";
    const isGitLab = host === "gitlab.com" || host === "www.gitlab.com" || host.startsWith("gitlab.");
    if (!isGitHub && !isGitLab) return null;
    const segs = u.pathname.replace(/^\/+|\/+$/g, "").split("/").filter(Boolean);
    const safeDecode = (s) => { try { return decodeURIComponent(s); } catch { return s; } };
    if (isGitHub) {
      if (segs.length < 4) return null;
      const [owner, repo, kindSeg, idSeg] = segs;
      if (!/^[\w.-]+$/.test(owner) || !/^[\w.-]+$/.test(repo)) return null;
      const prefix = `${owner}/${repo}`;
      if (kindSeg === "pull" && /^\d+$/.test(idSeg) && (segs.length === 4 || (segs.length === 5 && /^(?:files|commits|checks)$/.test(segs[4])))) {
        return { kind: "pr", prefix, sep: "#", ref: idSeg, icon: ICON_EP_PR, kindAria: tx("md.entityPr", "Pull Request") };
      }
      if (kindSeg === "issues" && /^\d+$/.test(idSeg) && segs.length === 4) {
        return { kind: "issue", prefix, sep: "#", ref: idSeg, icon: ICON_EP_ISSUE, kindAria: tx("md.entityIssue", "Issue") };
      }
      if (kindSeg === "releases" && idSeg === "tag" && segs.length === 5 && segs[4]) {
        const tag = safeDecode(segs[4]);
        if (!tag || /[<>"'\s]/.test(tag)) return null;
        return { kind: "release", prefix, sep: "@", ref: tag, icon: ICON_EP_RELEASE, kindAria: tx("md.entityRelease", "Release") };
      }
      return null;
    }
    const dashIdx = segs.indexOf("-");
    let repoSegs, rest;
    if (dashIdx >= 2 && dashIdx + 2 < segs.length) {
      repoSegs = segs.slice(0, dashIdx);
      rest = segs.slice(dashIdx + 1);
    } else {
      const kIdx = segs.findIndex((s, i) => i >= 2 && (s === "merge_requests" || s === "issues" || s === "releases"));
      if (kIdx < 2 || kIdx + 1 >= segs.length) return null;
      repoSegs = segs.slice(0, kIdx);
      rest = segs.slice(kIdx);
    }
    if (repoSegs.length < 2 || repoSegs.some((s) => !/^[\w.-]+$/.test(s))) return null;
    const prefix = repoSegs.length <= 2 ? repoSegs.join("/") : repoSegs.slice(-2).join("/");
    const [kindSeg, idSeg] = rest;
    if (kindSeg === "merge_requests" && /^\d+$/.test(idSeg) && (rest.length === 2 || (rest.length === 3 && /^(?:diffs|commits|pipelines)$/.test(rest[2])))) {
      return { kind: "mr", prefix, sep: "!", ref: idSeg, icon: ICON_EP_PR, kindAria: tx("md.entityMr", "Merge Request") };
    }
    if (kindSeg === "issues" && /^\d+$/.test(idSeg) && rest.length === 2) {
      return { kind: "issue", prefix, sep: "#", ref: idSeg, icon: ICON_EP_ISSUE, kindAria: tx("md.entityIssue", "Issue") };
    }
    if (kindSeg === "releases" && idSeg && rest.length === 2) {
      const tag = safeDecode(idSeg);
      if (!tag || /[<>"'\s]/.test(tag)) return null;
      return { kind: "release", prefix, sep: "@", ref: tag, icon: ICON_EP_RELEASE, kindAria: tx("md.entityRelease", "Release") };
    }
    return null;
  }
  function renderGitEntityPill(rawUrl, ent) {
    const eu = esc(rawUrl);
    const fullLabel = `${ent.prefix}${ent.sep}${ent.ref}`;
    return `<a class="url entity-pill is-${ent.kind}" href="${eu}" target="_blank" rel="noopener noreferrer" title="${eu}" aria-label="${esc(`${ent.kindAria} ${fullLabel}`)}">${ent.icon}<span class="ep-text"><span class="ep-repo">${esc(ent.prefix)}</span><span class="ep-ref">${esc(ent.sep + ent.ref)}</span></span></a>`;
  }
  const ICON_CITE_ARROW = `<svg class="cite-ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M11.2 11.2 4.8 4.8"/><path d="M9.6 4.8H4.8v4.8"/></svg>`;
  function findCiteTargetEntry(eid) {
    if (!eid || typeof allKnownEntries !== "function") return null;
    const entries = allKnownEntries();
    if (!Array.isArray(entries) || !entries.length) return null;
    if (_citeKnownRef !== entries || _citeKnownLen !== entries.length) {
      const m = new Map();
      for (let i = 0; i < entries.length; i++) {
        const x = entries[i];
        if (x?.id) m.set(x.id, x);
      }
      _citeKnownRef = entries;
      _citeKnownLen = entries.length;
      _citeKnownMap = m;
    }
    const hit = _citeKnownMap.get(eid) || null;
    if (hit && typeof isHiddenSuperEntry === "function" && isHiddenSuperEntry(hit) && typeof resolveVisibleEntryId === "function") {
      const visId = resolveVisibleEntryId(eid, entries);
      if (visId && visId !== eid) return _citeKnownMap.get(visId) || hit;
    }
    return hit;
  }
  function isCiteTargetOpenPending(target, eid) {
    if (!target || target.role !== "calico" || !eid) return false;
    if (!Array.isArray(target.options) || !target.options.some((o) => typeof o === "string" && o.trim())) return false;
    if (target.pick || dismissedLocal.has(eid) || pickedReplyOpts.has(eid) || sup.dismissed?.[eid]) return false;
    if (sup.hasPending) return activeCardPendingIdSet().has(eid);
    const entries = typeof allKnownEntries === "function" ? allKnownEntries() : null;
    return !(Array.isArray(entries) && entries.some((x) => x?.role === "user" && x.re?.entry === eid));
  }
  function citeEntrySummary(raw) {
    const s = String(raw || "")
      .replace(/```[\s\S]*?```/g, " ")
      .replace(/(?<!!)\[!(?:ok|warn|danger|info):([^\[\]\n]{1,48})\]/gi, (_, lbl) => lbl.trim())
      .replace(MD_MARK_RE, "$1")
      .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
      .replace(/[*`~#>]+|__/g, "")
      .replace(/\s+/g, " ")
      .trim();
    return s.length > 48 ? s.slice(0, 48).trimEnd() + "…" : s;
  }
  function buildCitePillMeta(labelRaw, eid) {
    const target = findCiteTargetEntry(eid);
    const isPending = isCiteTargetOpenPending(target, target?.id || eid);
    const when = target?.at ? sepTime(target.at) : "";
    const sum = target?.text ? citeEntrySummary(target.text) : "";
    const fallback = tx("calico.citeJumpFallback", "跳转到历史消息");
    const tip = target ? ([when, sum].filter(Boolean).join(" · ") || fallback) : fallback;
    const aria = isPending
      ? (when
        ? tx("calico.citeAriaPendingAt", "{label}（待拍板），跳转到 {when} 的消息", { label: labelRaw, when })
        : tx("calico.citeAriaPending", "{label}（待拍板），跳转到历史消息", { label: labelRaw }))
      : (when
        ? tx("calico.citeAriaAt", "{label}，跳转到 {when} 的消息", { label: labelRaw, when })
        : tx("calico.citeAria", "{label}，跳转到历史消息", { label: labelRaw }));
    return { tip, aria, isPending };
  }
  function renderInlineCitePill(labelRaw, eid) {
    const { tip, aria, isPending } = buildCitePillMeta(labelRaw, eid);
    const dot = isPending ? `<span class="cite-pending-dot" aria-hidden="true"></span>` : "";
    return `<a class="cite-pill" href="#${esc(eid)}" data-goto="${esc(eid)}" title="${esc(tip)}" aria-label="${esc(aria)}">${ICON_CITE_ARROW}<span class="cite-lbl">${esc(labelRaw)}</span>${dot}</a>`;
  }
  // `[label](#w59)` a worker run (its name as a status chip), `[title](#s456)`
  // a session, by hub ID (the click asks the hub where it is), `[title](#m753)`
  // a timer, or `[title](#/s/…)` as older messages have it (the hash route resolves it).
  const isRefTarget = (t) => /^#[swm]\d{1,15}$/.test(t) || (t.startsWith("#/s/") && SESSION_REF_TARGET_RE.test(t.slice(1)));
  function renderRefPill(labelRaw, target) {
    const id = target.slice(1);
    if (target.startsWith("#w")) {
      const tip = tx("worker.viewTaskTip", "查看任务：{name}", { name: labelRaw });
      return `<a class="worker-link has-code-link" href="${esc(target)}" data-ref="${esc(id)}" data-worker-status="${esc(workerRefStatus(id))}" title="${esc(tip)}"><code class="code-link">${esc(labelRaw)}</code></a>`;
    }
    if (target.startsWith("#m")) return renderTimerRefPill(labelRaw, id);
    const ref = target.startsWith("#/") ? "" : ` data-ref="${esc(id)}"`;
    return `<a class="cite-pill is-session" href="${esc(target)}"${ref} title="${esc(tx("calico.sessionCiteTip", "回到这个会话"))}"><span class="cite-lbl">@${esc(labelRaw)}</span></a>`;
  }
  // One line of plain text (a reminder row, a timer's text) with its `[title](#s456)` links as pills.
  function refPillsHtml(text) {
    return esc(text).replace(/(?<!!)\[([^\]\n]+)\]\((#[swm]\d{1,15}|#\/s\/[^()\s]+)\)/g, (full, labelEsc, target) => {
      const labelRaw = unesc(labelEsc).trim();
      return labelRaw && labelRaw.length <= 80 && isRefTarget(target) ? renderRefPill(labelRaw, target) : full;
    });
  }
  // A timer id the assistant names as 定时器 `m596` or 定时器 m596: only the word shows, the click focuses its row.
  const TIMER_REF_ID_RE = /^m\d+$/;
  const TIMER_REF_LEAD = String.raw`(定时器|定时任务|定时|(?<![A-Za-z0-9_])timer)[ \t]*[:：]?[ \t]*`;
  const TIMER_REF_LEAD_RE = new RegExp(TIMER_REF_LEAD + "$", "i");
  const TIMER_REF_BARE_RE = new RegExp(TIMER_REF_LEAD + String.raw`(m\d+)(?![A-Za-z0-9_])`, "gi");
  const ICON_TIMER_REF = `<svg class="cite-ico" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8.5" r="5.5"/><path d="M8 5.6v3l1.9 1.2"/></svg>`;
  function renderTimerRefPill(label, id) {
    return `<a class="cite-pill is-timer" href="#/auto?tab=timers" data-timer-ref="${esc(id)}" title="${esc(tx("calico.timerRefTip", "查看定时器"))}">${ICON_TIMER_REF}<span class="cite-lbl">${esc(label)}</span></a>`;
  }
  const linkifyUrlMatch = (m) => {
    const raw = unesc(m);
    const cut = raw.search(/[<>"`]/);
    let u = cut < 0 ? raw : raw.slice(0, cut);
    const rest = cut < 0 ? "" : raw.slice(cut);
    let tail = "";
    const count = (x, ch) => x.split(ch).length - 1;
    while (u.length) {
      if (/[.,;:!?'*~]$/.test(u) ||
          (u.endsWith(")") && count(u, "(") < count(u, ")")) ||
          (u.endsWith("]") && count(u, "[") < count(u, "]"))) {
        tail = u.slice(-1) + tail;
        u = u.slice(0, -1);
      } else break;
    }
    if (!/^https?:\/\/[^\/.\s]/.test(u)) return null;
    try {
      const parsed = new URL(u);
      if (isNonUrlLocalHost(parsed.hostname)) return null;
    } catch {
      return null;
    }
    const ent = parseGitEntityUrl(u);
    if (ent) {
      return {
        anchor: renderGitEntityPill(u, ent),
        suffix: esc(tail + rest),
      };
    }
    const eu = esc(u);
    return {
      anchor: `<a class="url" href="${eu}" target="_blank" rel="noopener noreferrer" title="${eu}">${esc(urlLabel(u))}</a>`,
      suffix: esc(tail + rest),
    };
  };
  // A file with its line. A bare relative path is ASCII alone: Chinese before it is prose (定位到web/app.js:3). So may it be
  // before "/" (在/home/u/a.go:3), or a folder's name (项目/src/a.go:3): only a usual root's is a path of its own there.
  const FILE_LINE_RE = new RegExp(String.raw`(?<![A-Za-z0-9_/.~:\\-])((?:(?:~\/|\.\/|(?<![\u4e00-\u9fff])\/|\/(?=(?:home|Users|root|data\d*|tmp|var|opt|etc|usr|mnt|srv|private|Volumes|workspace)\/))(?:${PATH_CH}+\/)*${PATH_CH}+|(?:[\w.\-+@%~]+\/)+[\w.\-+@%~]+)\.[A-Za-z][A-Za-z0-9]{0,9}(?:#L\d+(?:-L?\d+)?|:\d+(?:[-:]\d+)?))(?![A-Za-z0-9_\/])`, "g");
  const REL_FILE_RE = /(^|[\s(（：，、；>;])((?:\.\.?\/)(?:[\w.\-+@%~\u4e00-\u9fff]+\/)*[\w.\-+@%~\u4e00-\u9fff]+\.[A-Za-z][A-Za-z0-9]{0,9}(?:#L\d+(?:-L?\d+)?|#[\w.\-]+|:\d+(?:[-:]\d+)?)?)(?![\w\/])/g;
  const KNOWN_INLINE_EXT_RE = /\.(?:md|markdown|mdx|html?|csv|tsv|txt|pdf|json|ya?ml|toml|xml|js|mjs|cjs|ts|tsx|jsx|go|py|rs|java|kt|c|cc|cpp|h|hpp|sh|bash|zsh|sql|css|scss|ini|env|rb|php|swift|dart|vue|svelte|diff|patch|log|png|jpe?g|webp|gif|svg|avif|mp4|mov|webm|m4v)$/i;
  function parseFileLineRef(raw, basePath = "") {
    if (!raw || /[\s<>"'`*?;$&|()\\]/.test(raw)) return null;
    let src = raw;
    if (basePath && /^file:\/\//i.test(src)) {
      const rest = src.slice(7);
      if (/^localhost\//i.test(rest)) src = rest.slice(9);
      else if (rest.startsWith("/") || rest.startsWith("~/")) src = rest;
      else return null;
    }
    if (src.includes("://") || src.includes("//")) return null;
    const lm = src.match(/(?:#L(\d+(?:-L?\d+)?)|:(\d+(?:[-:]\d+)?))$/i);
    if (!lm) return null;
    const lineRaw = lm[1] || lm[2];
    const lineSuffix = lm[0];
    const base = src.slice(0, -lineSuffix.length);
    if (!base || base.startsWith("http:") || base.startsWith("https:") || isNonLinkLocalPath(base)) return null;
    if (basePath) {
      if (!base.includes("/")) return null;
      if (!/^(?:~\/|\/|\.\.?\/)?(?:[\w.\-+@%~\u4e00-\u9fff]+\/)*[\w.\-+@%~\u4e00-\u9fff]*[A-Za-z0-9_\u4e00-\u9fff][\w.\-+@%~\u4e00-\u9fff]*\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(base)) {
        return null;
      }
      const isAbs = base.startsWith("/") || base.startsWith("~/");
      const resolved = isAbs ? normalizeLocalPath(base, "") : normalizeLocalPath(base, basePath);
      if (!resolved) return null;
      return {
        path: resolved,
        rawPath: isAbs ? "" : base,
        displayPath: base,
        line: lineRaw,
        displayLine: lm[1] ? "#L" + lm[1] : ":" + lm[2],
      };
    }
    if (!/^(?:~\/|\/|\.\/)?(?:[\w.\-+@%~\u4e00-\u9fff]+\/)+[\w.\-+@%~\u4e00-\u9fff]*[A-Za-z0-9_\u4e00-\u9fff][\w.\-+@%~\u4e00-\u9fff]*\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(base)) {
      return null;
    }
    const body = base.replace(/^(?:~\/|\/|\.\/)/, "");
    const segs = body.split("/");
    if (segs.some((seg) => !seg || seg === "." || /^\.{2,}$/.test(seg))) return null;
    return { path: base, line: lineRaw, displayLine: lm[1] ? "#L" + lm[1] : ":" + lm[2] };
  }
  function renderFileLinePill(ref, reader) {
    const ep = esc(ref.path);
    const dispRaw = ref.displayPath || ref.path;
    const disp = esc(dispRaw);
    const rawAttr = ref.rawPath && ref.rawPath !== ref.path ? ` data-raw-path="${esc(ref.rawPath)}"` : "";
    const tip = tx("md.openFileLine", "打开文件 {path} 第 {line} 行", { path: ref.path, line: ref.line });
    const parts = compactFilePathParts(dispRaw);
    if (!parts.compact) {
      return `<a ${fileLinkAttrs(ref.path, ep, esc(tip), "has-code-link", reader)}${rawAttr} data-line="${esc(ref.line)}"><code class="code-link is-fref"><span class="fref-path">${disp}</span><span class="fref-line">${esc(ref.displayLine)}</span></code></a>`;
    }
    const dirTail = parts.dir ? `<span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">${esc(parts.dir)}</span>` : "";
    return `<a ${fileLinkAttrs(ref.path, ep, esc(tip), "has-code-link is-compact-path", reader)}${rawAttr} data-line="${esc(ref.line)}"><code class="code-link is-fref is-compact-path"><span class="fref-path"><span class="fpath-name">${esc(parts.name)}</span></span><span class="fref-line">${esc(ref.displayLine)}</span>${dirTail}</code></a>`;
  }
  function parseInlineCodePath(raw, basePath = "") {
    if (!raw || /[\s<>"'`*?;$&|()\\]/.test(raw)) return "";
    if (!basePath) {
      if (raw.includes("://") || raw.includes("//")) return "";
      const base = raw.replace(/(?:#L\d+(?:-L?\d+)?|:\d+(?:[-:]\d+)?)$/i, "");
      if (!/^(?:~\/(?:[\w.\-+@%~\u4e00-\u9fff]+\/)*|\/(?:[\w.\-+@%~\u4e00-\u9fff]+\/)+)[\w.\-+@%~\u4e00-\u9fff]*[A-Za-z0-9_\u4e00-\u9fff][\w.\-+@%~\u4e00-\u9fff]*\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(base)) {
        return "";
      }
      if (isNonLinkLocalPath(base)) return "";
      const segs = (base.startsWith("~/") ? base.slice(2) : base.slice(1)).split("/");
      if (segs.some((seg) => !seg || seg === "." || /^\.{2,}$/.test(seg))) return "";
      return base;
    }
    const parsed = parseLocalLinkTarget(raw, { allowRelative: true });
    if (!parsed) return "";
    const p = parsed.path;
    if (!p.includes("/") || isNonLinkLocalPath(p)) return "";
    if (p.startsWith("~/") || p.startsWith("/")) {
      if (!/^(?:~\/(?:[\w.\-+@%~\u4e00-\u9fff]+\/)*|\/(?:[\w.\-+@%~\u4e00-\u9fff]+\/)+)[\w.\-+@%~\u4e00-\u9fff]*[A-Za-z0-9_\u4e00-\u9fff][\w.\-+@%~\u4e00-\u9fff]*\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(p)) {
        return "";
      }
      const resolved = normalizeLocalPath(p, "");
      return resolved ? { path: resolved, rawPath: "" } : "";
    }
    if (p.startsWith("./") || p.startsWith("../")) {
      if (!/^(?:\.\.?\/)+(?:[\w.\-+@%~\u4e00-\u9fff]+\/)*[\w.\-+@%~\u4e00-\u9fff]*[A-Za-z0-9_\u4e00-\u9fff][\w.\-+@%~\u4e00-\u9fff]*\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(p)) {
        return "";
      }
      const resolved = normalizeLocalPath(p, basePath);
      return resolved ? { path: resolved, rawPath: p } : "";
    }
    if (!/^(?:[\w.\-+@%~\u4e00-\u9fff]+\/)+[\w.\-+@%~\u4e00-\u9fff]*[A-Za-z0-9_\u4e00-\u9fff][\w.\-+@%~\u4e00-\u9fff]*\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(p)) {
      return "";
    }
    if (!KNOWN_INLINE_EXT_RE.test(p)) return "";
    const resolved = normalizeLocalPath(p, basePath);
    return resolved ? { path: resolved, rawPath: p } : "";
  }
  // A file a reply names alone (`report.html`) links once its session's directory is seen to hold it: a HEAD, no
  // content, as the name comes into view. Each message asks for itself, once however often it is redrawn (streaming),
  // as a file may be written or gone by the next one. The link opens that very file, on the machine asked.
  const BARE_FILE_RE = /^[\w\u4e00-\u9fff][\w.\-+@%~\u4e00-\u9fff]*$/;
  let bareFileIO = null;
  function bareFileOf(code) {
    const name = code.textContent;
    if (!BARE_FILE_RE.test(name) || !KNOWN_INLINE_EXT_RE.test(name) || code.closest("a, pre")) return null;
    const { _threadCwd: cwd, _threadMachine: machine } = code.closest(".thread") || {}, msg = code.closest(".msg");
    const path = cwd && machine !== undefined ? normalizeLocalPath(name, cwd + "/_") : null;
    return path && { name, path, machine, key: machine + "\n" + path, asked: msg._bareFiles ||= new Map() };
  }
  function linkBareFiles(root) {
    if (typeof IntersectionObserver !== "function") return;
    bareFileIO ||= new IntersectionObserver((entries, io) => {
      for (const e of entries) if (e.isIntersecting) { io.unobserve(e.target); askBareFile(e.target); }
    });
    for (const code of root.querySelectorAll(".thread .msg.assistant code:not([class])")) {
      const f = bareFileOf(code), there = f?.asked.get(f.key);
      if (there === true) linkBareFile(code, f);
      else if (f && there !== false) bareFileIO.observe(code);
    }
  }
  async function askBareFile(code) {
    const f = bareFileOf(code);
    if (!f) return;
    // No answer (offline, its machine away) is no miss: the message asks again when next drawn anew.
    if (!f.asked.has(f.key)) f.asked.set(f.key, bareFileThere(f).then((there) => { f.asked.set(f.key, there); return there; }, () => { f.asked.delete(f.key); }));
    if (await f.asked.get(f.key) && code.isConnected) linkBareFile(code, f);
  }
  async function bareFileThere({ path, machine }) {
    const r = fileReadRoute(path, machine, EXACT_QS);
    const res = await authFetch(r.url, { method: "HEAD", headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {}, credentials: r.hub ? "omit" : "same-origin" }, !!r.hub);
    if (res.status >= 500) throw new Error();
    return res.ok;
  }
  function linkBareFile(code, { name, path, machine }) {
    const th = code.closest(".thread");
    code.outerHTML = renderInlineFilePathLink(path, esc(name), true, " data-output-open", name, { machine, fileOnly: true });
    reconcileThreadScrollPinFor(th);
  }
  function isPureHttpUrl(raw) {
    if (!/^https?:\/\/[^\x00-\x20<>"'`]+$/i.test(raw)) return false;
    try {
      const u = new URL(raw);
      if (u.protocol !== "http:" && u.protocol !== "https:") return false;
      const h = u.hostname;
      if (!h || h.startsWith(".") || h.endsWith(".") || isNonUrlLocalHost(h)) return false;
      return h === "localhost" || h.includes(".") || h.startsWith("[") || Boolean(u.port);
    } catch {
      return false;
    }
  }
  const CM_ESC_ENTITY_RE = /^(?:&amp;|&lt;|&gt;|&quot;|&#39;)/;
  const CM_ESC_PUNCT_RE = /^[!#$%()*+,\-.\/:;=?@\[\\\]^_`{|}~]/;
  const isEscapedAt = (s, idx) => {
    let bs = 0;
    for (let k = idx - 1; k >= 0 && s[k] === "\\"; k--) bs++;
    return (bs & 1) === 1;
  };
  const hasUnescapedToken = (s, token) => {
    for (let p = s.indexOf(token); p >= 0; p = s.indexOf(token, p + token.length)) {
      if (!isEscapedAt(s, p)) return true;
    }
    return false;
  };
  function looksLikeLatexMath(raw) {
    const s = String(raw || "").trim();
    if (!s || /https?:\/\//i.test(s)) return false;
    if (/\\(?:[A-Za-z]+|[,;:!{}|%#$&_])/.test(s)) return true;
    if (/[=^_+<>~±×÷≈≠≤≥∞∑∫√∂∇∈∉⊂⊆∪∩∀∃→←↔⇒⇔α-ωΑ-Ω]/.test(s)) return true;
    if (/(?:^|\s)-\s*[A-Za-z0-9(\\]|(?<![A-Za-z])[A-Za-z0-9)\]]\s*-\s*(?:\d+|[A-Za-z](?![A-Za-z])|[(\\]|[A-Za-z]\()/.test(s)) return true;
    if (/^(?:\d+(?:\.\d+)?|[A-Za-z])(?:\s*[\/\*]\s*(?:\d+(?:\.\d+)?|[A-Za-z]))+$/.test(s)) return true;
    if (/^(?:\d+[A-Za-z]['′]?|[A-Za-z]['′]?(?:\s*,\s*[A-Za-z]['′]?)*|[A-Za-z]\([^()\n]+\)|\|[^|\n]+\|)$/.test(s)) return true;
    return false;
  }
  function renderMath(tex, displayMode, inlineWrap = false) {
    const src = String(tex || "").trim();
    if (!src) return "";
    const k = typeof katex !== "undefined" ? katex : (typeof globalThis !== "undefined" ? globalThis.katex : null);
    if (k && typeof k.renderToString === "function") {
      try {
        const html = k.renderToString(src, {
          displayMode: !!displayMode,
          throwOnError: false,
          errorColor: "var(--attn)",
          strict: "ignore",
          trust: false,
          maxSize: 20,
          maxExpand: 1000,
        });
        if (displayMode) {
          return inlineWrap
            ? `<span class="md-math-block" role="region" aria-label="${esc(tx("md.mathAria", "数学公式"))}">${html}</span>`
            : `<div class="md-math-block" tabindex="0" role="region" aria-label="${esc(tx("md.mathAria", "数学公式"))}">${html}</div>`;
        }
        return `<span class="md-math">${html}</span>`;
      } catch {}
    }
    const escTex = esc(src);
    return displayMode
      ? (inlineWrap
        ? `<span class="md-math-block md-math-pending md-math-fallback" data-tex="${escTex}" data-display="1" data-inline-wrap="1" role="region" aria-label="${esc(tx("md.mathAria", "数学公式"))}"><code>${escTex}</code></span>`
        : `<div class="md-math-block md-math-pending md-math-fallback" data-tex="${escTex}" data-display="1" tabindex="0" role="region" aria-label="${esc(tx("md.mathAria", "数学公式"))}"><code>${escTex}</code></div>`)
      : `<span class="md-math md-math-pending md-math-fallback" data-tex="${escTex}" data-display="0"><code>${escTex}</code></span>`;
  }
  function extractMathBlocks(text, blocks) {
    const rawLines = text.split("\n");
    const outLines = [];
    for (let i = 0; i < rawLines.length; i++) {
      const line = rawLines[i];
      const trimmed = line.trim();
      if (trimmed.startsWith("$$")) {
        if (trimmed.length > 4 && trimmed.endsWith("$$") && !isEscapedAt(trimmed, trimmed.length - 2)) {
          const inner = trimmed.slice(2, -2);
          if (inner.trim() && !hasUnescapedToken(inner, "$$")) {
            blocks.push(renderMath(inner, true));
            outLines.push(`${line.match(/^[ \t]*/)[0]}\u0000${blocks.length - 1}\u0000`);
            continue;
          }
        }
        const afterOpen = trimmed.slice(2);
        if (!hasUnescapedToken(afterOpen, "$$")) {
          let matched = false;
          for (let j = i + 1; j < rawLines.length; j++) {
            const nextTrim = rawLines[j].trim();
            if (!nextTrim || /^\u0000\d+\u0000$/.test(nextTrim)) break;
            const rt = rawLines[j].trimEnd();
            if (rt.endsWith("$$") && !isEscapedAt(rt, rt.length - 2)) {
              const beforeClose = rt.slice(0, -2);
              if (!hasUnescapedToken(beforeClose, "$$")) {
                const expr = [afterOpen, ...rawLines.slice(i + 1, j), beforeClose].join("\n").trim();
                if (expr) {
                  blocks.push(renderMath(expr, true));
                  outLines.push(`${line.match(/^[ \t]*/)[0]}\u0000${blocks.length - 1}\u0000`);
                  i = j;
                  matched = true;
                }
              }
              break;
            }
            if (hasUnescapedToken(rawLines[j], "$$")) break;
          }
          if (matched) continue;
        }
      } else if (trimmed.startsWith("\\[")) {
        if (trimmed.length > 4 && trimmed.endsWith("\\]") && !isEscapedAt(trimmed, trimmed.length - 2)) {
          const inner = trimmed.slice(2, -2);
          if (!hasUnescapedToken(inner, "\\]") && looksLikeLatexMath(inner)) {
            blocks.push(renderMath(inner, true));
            outLines.push(`${line.match(/^[ \t]*/)[0]}\u0000${blocks.length - 1}\u0000`);
            continue;
          }
        }
        const afterOpen = trimmed.slice(2);
        if (!hasUnescapedToken(afterOpen, "\\]")) {
          let matched = false;
          for (let j = i + 1; j < rawLines.length; j++) {
            const nextTrim = rawLines[j].trim();
            if (!nextTrim || /^\u0000\d+\u0000$/.test(nextTrim)) break;
            const rt = rawLines[j].trimEnd();
            if (rt.endsWith("\\]") && !isEscapedAt(rt, rt.length - 2)) {
              const beforeClose = rt.slice(0, -2);
              if (!hasUnescapedToken(beforeClose, "\\]")) {
                const expr = [afterOpen, ...rawLines.slice(i + 1, j), beforeClose].join("\n").trim();
                if (looksLikeLatexMath(expr)) {
                  blocks.push(renderMath(expr, true));
                  outLines.push(`${line.match(/^[ \t]*/)[0]}\u0000${blocks.length - 1}\u0000`);
                  i = j;
                  matched = true;
                }
              }
              break;
            }
            if (hasUnescapedToken(rawLines[j], "\\]")) break;
          }
          if (matched) continue;
        }
      }
      outLines.push(line);
    }
    return outLines.join("\n");
  }
  const findLatexClose = (s, start, closeCh) => {
    for (let j = start; j < s.length; j++) {
      const ch = s[j];
      if (ch === "`") return -1;
      if (ch === "\\") {
        if (s[j + 1] === closeCh) return j;
        j++;
      }
    }
    return -1;
  };
  const findDoubleDollarClose = (s, start) => {
    for (let j = start; j < s.length - 1; j++) {
      if (s[j] === "`") return -1;
      if (s[j] === "\\") { j++; continue; }
      if (s[j] === "$" && s[j + 1] === "$") return j;
    }
    return -1;
  };
  const findDollarClose = (s, start) => {
    let braces = 0;
    for (let j = start; j < s.length; j++) {
      const ch = s[j];
      if (ch === "`") return -1;
      if (ch === "\\") { j++; continue; }
      if (ch === "{") { braces++; continue; }
      if (ch === "}") { if (--braces < 0) return -1; continue; }
      if (ch === "$") {
        if (j === start || braces !== 0) return -1;
        if (s[j + 1] === "$") return -1;
        if (/\s/.test(s[j - 1])) return -1;
        if (j + 1 < s.length && /[A-Za-z0-9_${]/.test(s[j + 1])) return -1;
        return j;
      }
    }
    return -1;
  };
  // ───────────────────────────── rich visuals (lazy offline Mermaid + sandboxed HTML cards)
  const RV_MERMAID_SCRIPT = "vendor/mermaid/mermaid.min.js";
  const ICON_RV_CODE = '<svg viewBox="0 0 24 24" aria-hidden="true"><polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/></svg>';
  const ICON_RV_VISUAL = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2 12s3.5-6.5 10-6.5S22 12 22 12s-3.5 6.5-10 6.5S2 12 2 12z"/><circle cx="12" cy="12" r="2.5"/></svg>';
  const ICON_RV_EXPAND = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M15 4h5v5M9 20H4v-5M20 4l-6 6M4 20l6-6"/></svg>';
  const ICON_RV_DRAWER = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M15 4v16"/></svg>';
  const ICON_RV_NEWWIN = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 5h5v5M19 5l-9 9M17 13v4a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2h4"/></svg>';
  const ICON_RV_PAUSE = '<svg class="ico-pause" viewBox="0 0 24 24" aria-hidden="true"><rect x="6.5" y="5" width="3.5" height="14" rx="1"/><rect x="14" y="5" width="3.5" height="14" rx="1"/></svg>';
  const ICON_RV_PLAY = '<svg class="ico-play" viewBox="0 0 24 24" aria-hidden="true" hidden><polygon points="7,5 19,12 7,19" fill="currentColor" stroke="none"/></svg>';
  function richVisualHash(str) {
    const s = String(str || "");
    let h1 = 0x811c9dc5 >>> 0;
    let h2 = (0x9e3779b1 ^ s.length) >>> 0;
    for (let i = 0; i < s.length; i++) {
      const c = s.charCodeAt(i);
      h1 = Math.imul(h1 ^ c, 16777619) >>> 0;
      h2 = Math.imul(h2 ^ ((c + i) & 0xffff), 2246822519) >>> 0;
    }
    return h1.toString(16).padStart(8, "0") + h2.toString(16).padStart(8, "0");
  }
  function measureMdIndent(str, startCol = 0) {
    let w = startCol;
    for (let i = 0; i < str.length; i++) {
      w += str[i] === "\t" ? (4 - (w % 4)) : 1;
    }
    return w - startCol;
  }
  function stripMdIndent(line, cols) {
    if (cols <= 0) return line;
    let w = 0, idx = 0;
    while (idx < line.length && w < cols) {
      const ch = line[idx];
      if (ch === " ") { w += 1; idx++; }
      else if (ch === "\t") { w += (4 - (w % 4)); idx++; }
      else break;
    }
    return line.slice(idx);
  }
  function listItemContentIndent(line) {
    const m = line.match(/^([ \t]*)([-*+•]|\d+[.)])([ \t]+)(.*)$/);
    if (!m) return -1;
    const base = measureMdIndent(m[1]);
    const markerEnd = base + m[2].length;
    const afterCols = measureMdIndent(m[3], markerEnd);
    if (!m[4].trim() || afterCols >= 5) return markerEnd + 1;
    return markerEnd + afterCols;
  }
  function isMarkdownFenceInfo(info) {
    const tag = String(info || "").trim().split(/[\s{:]/)[0].toLowerCase().replace(/^language-/, "");
    return tag === "markdown" || tag === "md" || tag === "mdx";
  }
  function matchNestedFenceOpen(line, fenceCh, minLen, maxIndent) {
    const om = String(line || "").match(/^([ \t]*)(`{3,}(?!`)|~{3,}(?!~))(.+)$/);
    if (!om) return null;
    if (om[2][0] !== fenceCh || om[2].length < minLen) return null;
    if (measureMdIndent(om[1]) > maxIndent) return null;
    const nestedInfo = om[3];
    if (!nestedInfo.trim()) return null;
    if (fenceCh === "`" && nestedInfo.includes("`")) return null;
    return { len: om[2].length, isMd: isMarkdownFenceInfo(nestedInfo) };
  }
  function scanFencedBlockEnd(lines, openIdx, indent, fenceCh, fenceLen, info, streaming = false) {
    const maxCloseIndent = Math.max(3, indent);
    const isMdFence = isMarkdownFenceInfo(info);
    const nestedStack = [];
    let firstSkippedClose = -1;
    let j = openIdx + 1;
    for (; j < lines.length; j++) {
      const cur = lines[j];
      if (isMdFence) {
        const top = nestedStack.length ? nestedStack[nestedStack.length - 1] : null;
        if (!top || top.isMd) {
          const nestedOpen = matchNestedFenceOpen(cur, fenceCh, top ? top.len : fenceLen, maxCloseIndent);
          if (nestedOpen) {
            nestedStack.push(nestedOpen);
            continue;
          }
        }
      }
      const cm = cur.match(/^([ \t]*)(`{3,}|~{3,})[ \t]*$/);
      if (cm && cm[2][0] === fenceCh && measureMdIndent(cm[1]) <= maxCloseIndent) {
        if (nestedStack.length > 0) {
          if (firstSkippedClose < 0 && cm[2].length >= fenceLen) firstSkippedClose = j;
          if (cm[2].length >= nestedStack[nestedStack.length - 1].len) nestedStack.pop();
          continue;
        }
        if (cm[2].length >= fenceLen) break;
      }
    }
    if (j >= lines.length && !streaming && firstSkippedClose >= 0) return firstSkippedClose;
    return j;
  }
  // null masks the fenced text at its original offsets for edits to the surrounding prose.
  function stripFencedBlocks(src, replacement = " ") {
    const lines = String(src || "").replace(/\r\n?/g, "\n").split("\n");
    const out = [];
    let listContentIndent = 0;
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const m = line.match(/^([ \t]*)(`{3,}|~{3,})(.*)$/);
      if (m) {
        const indent = measureMdIndent(m[1]);
        const fenceCh = m[2][0];
        const fenceLen = m[2].length;
        const info = m[3];
        const allowedIndent = listContentIndent > 0 ? listContentIndent + 3 : 3;
        if (indent <= allowedIndent && !(fenceCh === "`" && info.includes("`"))) {
          const j = scanFencedBlockEnd(lines, i, indent, fenceCh, fenceLen, info, false);
          if (replacement === null) out.push(" ".repeat(lines.slice(i, j + 1).join("\n").length));
          else if (replacement) out.push(replacement);
          i = j;
          continue;
        }
      }
      const liCol = listItemContentIndent(line);
      if (liCol > 0) listContentIndent = liCol;
      else if (line.trim() && measureMdIndent((line.match(/^[ \t]*/) || [""])[0]) === 0) listContentIndent = 0;
      out.push(line);
    }
    return out.join("\n");
  }
  function parseHtmlCardInfo(info) {
    const raw = String(info || "").trim();
    if (!raw) return null;
    const tokens = raw.split(/\s+/);
    const first = tokens[0].toLowerCase().replace(/^language-/, "");
    let rest = [];
    if (first === "html-card") {
      rest = tokens.slice(1);
    } else if (first === "html" || first === "htm") {
      let matched = false;
      for (let i = 1; i < tokens.length; i++) {
        const low = tokens[i].toLowerCase();
        if (!matched && (low === "preview" || low === "card")) {
          matched = true;
        } else {
          rest.push(tokens[i]);
        }
      }
      if (!matched) return null;
    } else {
      return null;
    }
    let title = rest.join(" ").trim();
    const tm = title.match(/^title=(?:"([^"]*)"|'([^']*)'|(\S+))$/i);
    if (tm) title = (tm[1] ?? tm[2] ?? tm[3] ?? "").trim();
    return { title };
  }
  const ICON_STEP_DONE = '<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.5 6.2 5 8.7 9.5 3.6"/></svg>';
  const ICON_STEP_ERR = '<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M6 3.1v3.4"/><circle cx="6" cy="9" r=".8" fill="currentColor" stroke="none"/></svg>';
  function parseMetricTone(raw) {
    const t = String(raw || "").trim().toLowerCase();
    return (t === "ok" || t === "warn" || t === "danger" || t === "info") ? t : "";
  }
  function parseMetricsBlock(raw) {
    const items = [];
    for (const rawLine of String(raw || "").split("\n")) {
      const line = rawLine.trim().replace(/^[-*•]\s+/, "");
      if (!line) continue;
      if (/^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$/.test(line)) continue;
      let label = "", value = "", delta = "", tone = "";
      if (line.includes("|")) {
        const parts = line.replace(/^\|/, "").replace(/\|$/, "").split(/(?<!\\)\|/).map((s) => s.trim().replace(/\\\|/g, "|"));
        if (parts.length < 2) continue;
        label = parts[0];
        value = parts[1];
        let tail = parts.slice(2);
        if (parts.length >= 4) {
          const explicitTone = parseMetricTone(tail[tail.length - 1]);
          if (explicitTone) {
            tone = explicitTone;
            tail = tail.slice(0, -1);
          }
        }
        delta = tail.filter(Boolean).join(" · ");
      } else {
        const cm = line.match(/^([^:：]+?)\s*[:：]\s*(.+)$/);
        if (!cm) continue;
        label = cm[1].trim();
        value = cm[2].trim();
      }
      if (!label || !value) continue;
      items.push({ label, value, delta, tone });
    }
    return items.length ? items : null;
  }
  function classifyMetricDelta(delta) {
    const d = String(delta || "").trim();
    if (!d) return "";
    if (/^(?:[↑▲↗]|[+]\s*[\d$¥€£])/.test(d)) return "is-pos";
    if (/^(?:[↓▼↘]|[-−]\s*[\d$¥€£])/.test(d)) return "is-neg";
    return "";
  }
  function metricValVisualUnits(raw) {
    let units = 0;
    for (const ch of String(raw || "").trim()) {
      units += ch.charCodeAt(0) > 0x7f ? 1.85 : 1;
    }
    return units;
  }
  function metricValSizeClass(value, cols = 3) {
    const s = String(value || "").trim();
    if (!s) return "";
    const units = metricValVisualUnits(s);
    const hasParenNote = /[（(][^）)]{3,}[）)]/.test(s);
    const mdCut = cols >= 4 ? 10 : (cols === 3 ? 12 : 16);
    const lgCut = cols >= 4 ? 18 : (cols === 3 ? 21 : 28);
    if (units > lgCut || (hasParenNote && units > mdCut + 4)) return "is-val-lg";
    if (units > mdCut || hasParenNote) return "is-val-md";
    return "";
  }
  function renderMetricsBlock(raw) {
    const items = parseMetricsBlock(raw);
    if (!items) return "";
    const n = items.length;
    const cols = n <= 4 ? n : (n <= 6 ? 3 : 4);
    const body = items.map((it) => {
      const deltaTone = it.tone ? "" : classifyMetricDelta(it.delta);
      const valCls = metricValSizeClass(it.value, cols);
      const toneAttr = it.tone ? ` data-tone="${it.tone}"` : "";
      const deltaHtml = it.delta
        ? `<dd class="md-metric-delta${deltaTone ? " " + deltaTone : ""}">${esc(it.delta)}</dd>`
        : "";
      return `<div class="md-metric"${toneAttr}><dt class="md-metric-label">${esc(it.label)}</dt><dd class="md-metric-val${valCls ? " " + valCls : ""}">${esc(it.value)}</dd>${deltaHtml}</div>`;
    }).join("");
    return `<div class="md-metrics" role="region" aria-label="${esc(tx("md.metricsAria", "核心指标"))}" data-cols="${cols}" data-count="${n}"><dl class="md-metrics-grid">${body}</dl></div>`;
  }
  function parseStepsBlock(raw) {
    const items = [];
    for (const rawLine of String(raw || "").split("\n")) {
      const line = rawLine.trim();
      if (!line) continue;
      const m = line.match(/^(?:(?:[-*•]|\d+[.)])\s+)?\[([xX~*! ])\]\s+(.+)$/);
      if (!m) continue;
      const sig = m[1];
      const status = (sig === "x" || sig === "X") ? "done"
        : (sig === "~" || sig === "*") ? "active"
        : sig === "!" ? "error"
        : "todo";
      const rest = m[2].trim();
      const parts = rest.split(/(?<!\\)\|/).map((s) => s.trim().replace(/\\\|/g, "|"));
      const title = parts[0] || "";
      const note = parts.slice(1).filter(Boolean).join(" · ");
      if (!title) continue;
      items.push({ status, title, note });
    }
    return items.length ? items : null;
  }
  function renderStepsBlock(raw, inlineFn = null) {
    const items = parseStepsBlock(raw);
    if (!items) return "";
    const fmt = (s) => (typeof inlineFn === "function" ? inlineFn(esc(s)) : esc(s));
    const statusLabel = {
      done: tx("md.stepDone", "已完成"),
      active: tx("md.stepActive", "进行中"),
      error: tx("md.stepError", "阻塞或失败"),
      todo: tx("md.stepTodo", "待办"),
    };
    const lis = items.map((it) => {
      const icon = it.status === "done"
        ? ICON_STEP_DONE
        : it.status === "error"
          ? ICON_STEP_ERR
          : '<span class="md-step-dot" aria-hidden="true"></span>';
      const noteHtml = it.note ? `<div class="md-step-note">${fmt(it.note)}</div>` : "";
      return `<li class="md-step is-${it.status}"><span class="md-step-node" role="img" aria-label="${esc(statusLabel[it.status])}">${icon}</span><div class="md-step-body"><div class="md-step-title">${fmt(it.title)}</div>${noteHtml}</div></li>`;
    }).join("");
    return `<ol class="md-steps" aria-label="${esc(tx("md.stepsAria", "执行步骤"))}">${lis}</ol>`;
  }
  function renderFencedBlock(info, code, inlineFn = null, opts = null) {
    const raw = String(code || "").replace(/\n$/, "");
    if (opts?.streamingOpen) {
      return renderCodeBlock(info, raw, opts);
    }
    const fenceTag = String(info || "").trim().split(/[\s{:]/)[0].toLowerCase().replace(/^language-/, "");
    if (fenceTag === "metrics" && raw.trim()) {
      const mHtml = renderMetricsBlock(raw);
      if (mHtml) return mHtml;
    }
    if (fenceTag === "steps" && raw.trim()) {
      const sHtml = renderStepsBlock(raw, inlineFn);
      if (sHtml) return sHtml;
    }
    if (fenceTag === "mermaid" && raw.trim()) {
      const hash = richVisualHash("mermaid:" + raw);
      return `<div class="rv-card rv-mermaid is-pending" data-rv-kind="mermaid" data-rv-hash="${hash}" data-rv-mode="diagram"><div class="rv-float-acts" role="toolbar" aria-label="${esc(tx("rv.mermaidOpsAria", "Mermaid 图表操作"))}"><button type="button" class="rv-ico" data-rv-toggle="source" aria-pressed="false" title="${esc(tx("rv.viewSource", "查看源码"))}" aria-label="${esc(tx("rv.mermaidSourceAria", "查看 Mermaid 源码"))}">${ICON_RV_CODE}</button><button type="button" class="rv-ico" data-rv-expand="mermaid" title="${esc(tx("rv.expandFull", "全屏放大"))}" aria-label="${esc(tx("rv.mermaidExpandAria", "全屏放大查看图表"))}" hidden>${ICON_RV_EXPAND}</button></div><div class="rv-stage rv-mermaid-stage" role="img" aria-label="${esc(tx("rv.mermaidChart", "Mermaid 图表"))}"><div class="rv-mermaid-skeleton" aria-hidden="true"><span>${esc(tx("rv.mermaidLoading", "渲染图表中…"))}</span></div></div><span class="rv-scroll-cue" aria-hidden="true"><svg viewBox="0 0 12 12"><path d="M4.5 2.5L8 6l-3.5 3.5"/></svg></span><pre class="rv-source" hidden><code data-lang="mermaid">${esc(raw)}</code></pre></div>`;
    }
    if (fenceTag === "svg" && raw.trim()) {
      const hash = richVisualHash("svg:" + raw);
      const pauseLbl = esc(tx("rv.pauseMotion", "暂停动效"));
      return `<div class="rv-card rv-svg is-pending" data-rv-kind="svg" data-rv-hash="${hash}" data-rv-mode="diagram"><div class="rv-float-acts" role="toolbar" aria-label="${esc(tx("rv.svgOpsAria", "SVG 图表操作"))}"><button type="button" class="rv-ico" data-rv-anim-toggle title="${pauseLbl}" aria-label="${pauseLbl}" hidden>${ICON_RV_PAUSE}${ICON_RV_PLAY}</button><button type="button" class="rv-ico" data-rv-toggle="source" aria-pressed="false" title="${esc(tx("rv.viewSource", "查看源码"))}" aria-label="${esc(tx("rv.svgSourceAria", "查看 SVG 源码"))}">${ICON_RV_CODE}</button><button type="button" class="rv-ico" data-rv-expand="svg" title="${esc(tx("rv.expandFull", "全屏放大"))}" aria-label="${esc(tx("rv.svgExpandAria", "全屏放大查看 SVG"))}" hidden>${ICON_RV_EXPAND}</button></div><div class="rv-stage rv-svg-stage" role="img" aria-label="${esc(tx("rv.svgChart", "SVG 图表"))}"><div class="rv-mermaid-skeleton" aria-hidden="true"><span>${esc(tx("rv.svgLoading", "渲染 SVG 中…"))}</span></div></div><span class="rv-scroll-cue" aria-hidden="true"><svg viewBox="0 0 12 12"><path d="M4.5 2.5L8 6l-3.5 3.5"/></svg></span><pre class="rv-source" hidden><code data-lang="html">${highlightCode(raw, "html")}</code></pre></div>`;
    }
    const htmlCard = parseHtmlCardInfo(info);
    if (htmlCard && raw.trim()) {
      const hash = richVisualHash("html-code:" + raw);
      const label = htmlCard.title || tx("rv.htmlCard", "HTML 卡片");
      return `<section class="rv-card rv-html-card is-pending" data-rv-kind="html-code" data-rv-hash="${hash}" data-rv-mode="preview" data-rv-title="${esc(label)}" aria-label="${esc(label)}"><div class="rv-float-acts" role="toolbar" aria-label="${esc(tx("file.snapOpsAria", "{name} 操作", { name: label }))}"><button type="button" class="rv-ico" data-rv-toggle="source" aria-pressed="false" title="${esc(tx("rv.viewSource", "查看源码"))}" aria-label="${esc(tx("rv.htmlSourceAria", "查看 HTML 源码"))}">${ICON_RV_CODE}</button><button type="button" class="rv-ico" data-rv-open-code-win="1" title="${esc(tx("file.snapOpenNewWin", "在新窗口打开"))}" aria-label="${esc(tx("file.snapOpenNewWinName", "在新窗口打开 {name}", { name: label }))}">${ICON_RV_NEWWIN}</button></div><div class="rv-html-stage" data-rv-stage><div class="rv-html-skeleton" aria-hidden="true"><span>${esc(tx("rv.htmlLoading", "渲染卡片中…"))}</span></div></div><pre class="rv-source" hidden><code data-lang="html">${highlightCode(raw, "html")}</code></pre></section>`;
    }
    return renderCodeBlock(info, raw);
  }
  function extractFencedBlocks(text, blocks, inlineFn = null, opts = null) {
    const lines = String(text || "").split("\n");
    const out = [];
    let listContentIndent = 0;
    let detailsDepth = 0;
    const rawDetOpenRe = /^\s*<details(?:\s+open(?:\s*=\s*(?:"(?:open)?"|'(?:open)?'|open)?)?)?\s*>/i;
    const rawDetCloseRe = /^\s*<\/details>\s*$/i;
    const rawDetInlineRe = /^\s*<details(?:\s+open(?:\s*=\s*(?:"(?:open)?"|'(?:open)?'|open)?)?)?\s*>[\s\S]*<\/details>\s*$/i;
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const m = line.match(/^([ \t]*)(`{3,}|~{3,})(.*)$/);
      if (m) {
        const indentStr = m[1];
        const indent = measureMdIndent(indentStr);
        const fenceCh = m[2][0];
        const fenceLen = m[2].length;
        const info = m[3];
        const allowedIndent = listContentIndent > 0 ? listContentIndent + 3 : 3;
        if (indent <= allowedIndent && !(fenceCh === "`" && info.includes("`"))) {
          const j = scanFencedBlockEnd(lines, i, indent, fenceCh, fenceLen, info, !!opts?.streaming);
          const bodyLines = [];
          for (let k = i + 1; k < j; k++) bodyLines.push(stripMdIndent(lines[k], indent));
          const isOpenFence = j >= lines.length;
          if (
            isOpenFence &&
            !opts?.streaming &&
            detailsDepth > 0 &&
            !info.trim() &&
            bodyLines.some((bl) => rawDetCloseRe.test(bl)) &&
            bodyLines.every((bl) => !bl.trim() || rawDetCloseRe.test(bl))
          ) {
            out.push(line);
            continue;
          }
          blocks.push(renderFencedBlock(info, bodyLines.join("\n"), inlineFn, opts?.streaming && isOpenFence ? { streamingOpen: true } : null));
          out.push(`${indentStr}\u0000${blocks.length - 1}\u0000`);
          i = j;
          continue;
        }
      }
      if (!rawDetInlineRe.test(line)) {
        if (rawDetOpenRe.test(line) && !/<\/details>/i.test(line)) detailsDepth++;
        else if (rawDetCloseRe.test(line) && detailsDepth > 0) detailsDepth--;
      }
      const liCol = listItemContentIndent(line);
      if (liCol > 0) listContentIndent = liCol;
      else if (line.trim() && measureMdIndent((line.match(/^[ \t]*/) || [""])[0]) === 0) listContentIndent = 0;
      out.push(line);
    }
    return out.join("\n");
  }

  let _lastFileMarkGen = -1, _lastFileMarkPath = null;
  function syncActiveFileMarks(box, openFilePath) {
    if (!box) return;
    const cur = openFilePath || "";
    if (_lastFileMarkGen === superDomGen && _lastFileMarkPath === cur) return;
    _lastFileMarkGen = superDomGen;
    _lastFileMarkPath = cur;
    for (const btn of box.querySelectorAll?.(".snap-head[data-open-file], .snap-chip[data-open-file]") || []) {
      const p = btn.dataset?.openFile || "";
      const active = !!(cur && p === cur);
      const wasActive = !!btn.classList?.contains("is-active");
      if (active === wasActive) continue;
      btn.classList.toggle("is-active", active);
      const chev = btn.querySelector?.(".snap-chev, .snap-chip-chev");
      if (chev) {
        const dot = chev.querySelector?.(".snap-act-dot");
        if (active && !dot && typeof document?.createElement === "function") {
          const d = document.createElement("span");
          d.className = "snap-act-dot";
          chev.insertBefore(d, chev.firstChild);
        } else if (!active && dot) {
          dot.remove();
        }
      }
    }
  }
  let _lastCiteMarkGen = -1, _lastCiteMarkSig = "";
  function syncCitePillMarks(box) {
    if (!box || typeof box.querySelectorAll !== "function") return;
    const sig = currentMdCiteSig();
    if (_lastCiteMarkGen === superDomGen && _lastCiteMarkSig === sig) return;
    _lastCiteMarkGen = superDomGen;
    _lastCiteMarkSig = sig;
    const pills = box.querySelectorAll("a.cite-pill[data-goto]");
    if (!pills || !pills.length) return;
    for (const a of pills) {
      const eid = a.dataset?.goto || "";
      if (!eid) continue;
      const labelRaw = a.querySelector?.(".cite-lbl")?.textContent || a.textContent || "";
      const { tip, aria, isPending } = buildCitePillMeta(labelRaw, eid);
      if (a.title !== tip) a.title = tip;
      if (a.getAttribute?.("aria-label") !== aria) a.setAttribute?.("aria-label", aria);
      const dot = a.querySelector?.(".cite-pending-dot") || null;
      if (isPending && !dot && typeof document?.createElement === "function") {
        const sp = document.createElement("span");
        sp.className = "cite-pending-dot";
        sp.setAttribute?.("aria-hidden", "true");
        a.appendChild?.(sp);
      } else if (!isPending && dot) {
        dot.remove?.();
      }
    }
  }
  // Worker links already on screen (chat and thread drawer) follow their run's
  // status as it changes; fresh renders already carry it.
  let _workerRefMarkFp = "";
  function syncWorkerRefMarks() {
    const fp = workerStateFingerprint();
    if (fp === _workerRefMarkFp) return;
    _workerRefMarkFp = fp;
    for (const a of document.querySelectorAll("a.worker-link[data-ref]")) {
      const st = workerRefStatus(a.dataset.ref);
      if (a.dataset.workerStatus !== st) a.dataset.workerStatus = st;
    }
  }

  const mermaidSvgCache = new Map();
  const MERMAID_CACHE_MAX = 200;
  const svgSanitizedCache = new Map();
  const SVG_CACHE_MAX = 200;
  const SVG_NS = "http://www.w3.org/2000/svg";
  const XLINK_NS = "http://www.w3.org/1999/xlink";
  const svgSet = (s) => new Set(s.split(" "));
  const SVG_ALLOWED_TAGS = svgSet(
    "svg g defs symbol use title desc style path rect circle ellipse line polyline polygon " +
    "text tspan lineargradient radialgradient stop clippath mask marker pattern " +
    "filter fegaussianblur fedropshadow feoffset femerge femergenode fecolormatrix feblend fecomposite " +
    "a animate animatetransform animatemotion"
  );
  const SVG_SMIL_TAGS = svgSet("animate animatetransform animatemotion");
  const SVG_SMIL_SAFE_ATTRS = svgSet("opacity fill-opacity stroke-opacity stroke-dashoffset transform");
  const SVG_HREF_TAGS = svgSet("a use lineargradient radialgradient pattern filter");
  const SVG_PAINT_URL_ATTRS = svgSet("fill stroke filter clip-path mask marker-start marker-mid marker-end");
  const SVG_ALLOWED_ATTRS = svgSet(
    "id class style lang role tabindex focusable data-svg-scope xmlns xmlns:xlink version baseprofile xml:space " +
    "aria-label aria-labelledby aria-describedby aria-hidden viewbox preserveaspectratio " +
    "x y x1 y1 x2 y2 cx cy r rx ry width height d points pathlength dx dy rotate textlength lengthadjust " +
    "fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap stroke-linejoin " +
    "stroke-dasharray stroke-dashoffset stroke-miterlimit opacity color visibility display overflow " +
    "paint-order vector-effect shape-rendering text-rendering color-interpolation color-interpolation-filters " +
    "mix-blend-mode isolation font-family font-size font-weight font-style font-variant font-stretch " +
    "letter-spacing word-spacing text-anchor dominant-baseline alignment-baseline baseline-shift " +
    "text-decoration direction unicode-bidi writing-mode transform transform-origin transform-box " +
    "clip-path clip-rule clippathunits mask maskunits maskcontentunits marker-start marker-mid marker-end " +
    "markerwidth markerheight markerunits refx refy orient gradientunits gradienttransform spreadmethod " +
    "fx fy fr offset stop-color stop-opacity patternunits patterncontentunits patterntransform " +
    "filter filterunits primitiveunits in in2 result stddeviation edgemode flood-color flood-opacity " +
    "mode operator k1 k2 k3 k4 values type slope intercept href xlink:href"
  );
  const SVG_SMIL_ONLY_ATTRS = svgSet(
    "attributename attributetype from to by values dur begin end repeatcount repeatdur " +
    "calcmode keytimes keysplines keypoints additive accumulate path restart min max"
  );
  const SVG_STYLE_PROPS = svgSet(
    "fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap stroke-linejoin " +
    "stroke-dasharray stroke-dashoffset stroke-miterlimit opacity color visibility display paint-order " +
    "font font-family font-size font-weight font-style font-variant text-anchor dominant-baseline " +
    "alignment-baseline letter-spacing word-spacing transform transform-box transform-origin translate " +
    "scale rotate vector-effect clip-path clip-rule mask filter marker-start marker-mid marker-end " +
    "rx ry stop-color stop-opacity mix-blend-mode animation animation-name animation-duration " +
    "animation-timing-function animation-delay animation-iteration-count animation-direction " +
    "animation-fill-mode animation-play-state transition transition-property transition-duration " +
    "transition-timing-function transition-delay"
  );
  const SVG_KEYFRAME_PROPS = svgSet("opacity transform translate scale rotate stroke-dashoffset stroke-opacity fill-opacity clip-path");
  const SVG_ANIM_KEYWORDS = svgSet(
    "none normal reverse alternate alternate-reverse forwards backwards both running paused infinite " +
    "linear ease ease-in ease-out ease-in-out step-start step-end inherit initial unset revert"
  );
  const SVG_SAFE_PSEUDOS = svgSet("hover focus focus-visible first-child last-child only-child first-of-type last-of-type");
  const CALICO_FONT_SANS = '-apple-system,BlinkMacSystemFont,"Inter","PingFang SC","Hiragino Sans GB","Segoe UI",sans-serif';
  const CALICO_FONT_MONO = '"JetBrains Mono","SF Mono",ui-monospace,"MesloLGS NF","Symbols Nerd Font Mono",Menlo,Consolas,monospace';
  const CALICO_EXPORT_VARS = [
    ["--calico-bg", "#ffffff", "#111113"],
    ["--calico-surface", "#f7f7f6", "#151518"],
    ["--calico-surface-2", "#efefed", "#1b1b1f"],
    ["--calico-ink", "#111111", "#ededeb"],
    ["--calico-fg", "#111111", "#ededeb"],
    ["--calico-fg-2", "#55554f", "#a8a8a3"],
    ["--calico-muted", "#8e8e88", "#858580"],
    ["--calico-line", "#e9e9e6", "#26262b"],
    ["--calico-line-2", "#dcdcd8", "#34343b"],
    ["--calico-accent", "#111111", "#dcdcd9"],
    ["--calico-ok", "#15803d", "#58c285"],
    ["--calico-attn", "#9e4908", "#e0a258"],
    ["--calico-danger", "#b42318", "#e38c85"],
    ["--calico-font", CALICO_FONT_SANS, CALICO_FONT_SANS],
    ["--calico-mono", CALICO_FONT_MONO, CALICO_FONT_MONO],
  ];
  function isUnsafeProtocol(raw) {
    const norm = String(raw || "").replace(/[\u0000-\u0020]+/g, "").toLowerCase();
    return /^(?:javascript|vbscript|data|file):/i.test(norm);
  }
  function scopeSvgId(rawId, scopeId) {
    const clean = String(rawId || "").trim();
    if (!/^[A-Za-z_][A-Za-z0-9_.:-]*$/.test(clean)) return "";
    return clean.startsWith(scopeId + "_") ? clean : `${scopeId}_${clean}`;
  }
  function normalizeSvgCss(raw) {
    let s = String(raw || "").replace(/\u0000/g, "").replace(/\r\n?/g, "\n").replace(/\\\n/g, "");
    const stripComments = (str) => str.replace(/\/\*[\s\S]*?(?:\*\/|$)/g, "");
    const decodeEscapes = (str) => str
      .replace(/\\([0-9a-fA-F]{1,6})[ \t\n\f]?/g, (_, hex) => {
        const cp = parseInt(hex, 16);
        if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return "";
        try { return String.fromCodePoint(cp); } catch { return ""; }
      })
      .replace(/\\([^\n\f0-9a-fA-F])/g, "$1");
    // An escaped backslash must not leave an escape for the browser to read past the checks.
    return stripComments(decodeEscapes(stripComments(s))).replace(/\\/g, "");
  }
  function parseCssBlocks(css) {
    const blocks = [];
    const s = String(css || "");
    const n = s.length;
    let i = 0;
    while (i < n) {
      while (i < n && /[\s;]/.test(s[i])) i++;
      if (i >= n) break;
      const start = i;
      let q = "";
      while (i < n) {
        const ch = s[i];
        if (q) { if (ch === q) q = ""; i++; continue; }
        if (ch === '"' || ch === "'") { q = ch; i++; continue; }
        if (ch === "{" || ch === ";") break;
        i++;
      }
      if (i >= n) break;
      const prelude = s.slice(start, i).trim();
      if (s[i] === ";") { i++; continue; }
      i++; // consume '{'
      const bodyStart = i;
      let depth = 1;
      q = "";
      while (i < n && depth > 0) {
        const ch = s[i];
        if (q) { if (ch === q) q = ""; i++; continue; }
        if (ch === '"' || ch === "'") { q = ch; i++; continue; }
        if (ch === "{") depth++;
        else if (ch === "}") depth--;
        if (depth > 0) i++;
      }
      if (depth !== 0) break;
      blocks.push({ prelude, body: s.slice(bodyStart, i) });
      i++; // consume '}'
    }
    return blocks;
  }
  function splitCssTopLevel(str, sep) {
    const parts = [];
    let start = 0, depth = 0, q = "";
    for (let i = 0; i < str.length; i++) {
      const ch = str[i];
      if (q) { if (ch === q) q = ""; continue; }
      if (ch === '"' || ch === "'") { q = ch; continue; }
      if (ch === "(") depth++;
      else if (ch === ")" && depth > 0) depth--;
      else if (ch === sep && depth === 0) {
        parts.push(str.slice(start, i));
        start = i + 1;
      }
    }
    parts.push(str.slice(start));
    return parts;
  }
  function sanitizeSvgUrlRefs(val, scopeId) {
    const s = String(val || "");
    if (!/\burl\s*\(/i.test(s)) return s;
    let out = "", pos = 0;
    const re = /\burl\s*\(/gi;
    let m;
    while ((m = re.exec(s))) {
      out += s.slice(pos, m.index);
      const openEnd = m.index + m[0].length;
      const closeIdx = s.indexOf(")", openEnd);
      if (closeIdx < 0) return null;
      const inner = s.slice(openEnd, closeIdx).trim().replace(/^(['"])(.*)\1$/, "$2").trim();
      if (!inner.startsWith("#")) return null;
      const scoped = scopeSvgId(inner.slice(1), scopeId);
      if (!scoped) return null;
      out += `url(#${scoped})`;
      pos = closeIdx + 1;
      re.lastIndex = pos;
    }
    out += s.slice(pos);
    return out;
  }
  function sanitizeSvgAnimValue(prop, val, keyframeMap, state) {
    const items = splitCssTopLevel(val, ",").map((x) => x.trim()).filter(Boolean);
    if (!items.length) return null;
    const outItems = [];
    for (const item of items) {
      if (prop === "animation-name") {
        if (item.toLowerCase() === "none") { outItems.push("none"); continue; }
        const mapped = keyframeMap.get(item);
        if (!mapped) return null;
        state.hasMotion = true;
        outItems.push(mapped);
        continue;
      }
      const toks = item.match(/[A-Za-z_-][A-Za-z0-9_-]*\([^()]*\)|[^\s]+/g) || [];
      if (!toks.length) return null;
      const outToks = [];
      for (const tok of toks) {
        const low = tok.toLowerCase();
        if (/^(?:cubic-bezier\(\s*[0-9.,\s+-]+\)|steps\(\s*\d+(?:\s*,\s*(?:jump-start|jump-end|jump-none|jump-both|start|end))?\s*\)|linear\(\s*[0-9.,%\s+-]+\))$/i.test(tok) || /^[+-]?(?:\d+\.?\d*|\.\d+)(?:m?s)?$/i.test(tok) || SVG_ANIM_KEYWORDS.has(low)) {
          outToks.push(tok);
        } else if (keyframeMap.has(tok)) {
          state.hasMotion = true;
          outToks.push(keyframeMap.get(tok));
        } else {
          return null;
        }
      }
      outItems.push(outToks.join(" "));
    }
    return outItems.join(",");
  }
  function sanitizeSvgDeclarations(rawDecls, scopeId, keyframeMap, isKeyframe, state) {
    const allowed = isKeyframe ? SVG_KEYFRAME_PROPS : SVG_STYLE_PROPS;
    const out = [];
    for (const part of splitCssTopLevel(String(rawDecls || ""), ";")) {
      const idx = part.indexOf(":");
      if (idx <= 0) continue;
      const name = part.slice(0, idx).trim(), custom = !isKeyframe && /^--[\w-]+$/.test(name);
      const prop = custom ? name : name.toLowerCase(); // a custom property's name is case-sensitive
      if (!custom && !allowed.has(prop)) continue;
      let val = part.slice(idx + 1).trim().replace(/\s*!important\s*$/i, "").trim();
      if (!val) continue;
      if (/(?:https?|javascript|vbscript|data|file)\s*:|expression\s*\(|(?:behavior|-moz-binding)\b|(?:image-set|cross-fade|element)\s*\(|@import|[{};<>]/i.test(val)) continue;
      const urlChecked = sanitizeSvgUrlRefs(val, scopeId);
      if (urlChecked === null) continue;
      val = urlChecked;
      if (!isKeyframe && (prop === "animation" || prop === "animation-name")) {
        const animChecked = sanitizeSvgAnimValue(prop, val, keyframeMap, state);
        if (!animChecked) continue;
        val = animChecked;
      }
      out.push(`${prop}:${val}`);
    }
    return out.join(";");
  }
  function sanitizeSvgSelectorList(rawPrelude, scopeId) {
    const out = [];
    for (const rawSel of String(rawPrelude || "").split(",")) {
      let sel = rawSel.trim().replace(/\s+/g, " ");
      if (!sel) continue;
      if (/[\[\]{};@\\"'<>]|::/.test(sel)) continue;
      if (!/^[A-Za-z0-9_\s.*#>:+~()-]+$/.test(sel)) continue;
      if (/(?:^|[\s>+~])(?:html|body|head|script|style)(?=$|[\s>+~.:#])/i.test(sel)) continue;
      let badPseudo = false;
      for (const pm of sel.matchAll(/:([A-Za-z-]+)(\([^)]*\))?/g)) {
        const pn = pm[1].toLowerCase();
        if (SVG_SAFE_PSEUDOS.has(pn) && !pm[2]) continue;
        if ((pn === "nth-child" || pn === "nth-of-type") && pm[2] && /^\(\s*(?:odd|even|[+-]?\d*n(?:\s*[+-]\s*\d+)?|[+-]?\d+)\s*\)$/i.test(pm[2])) continue;
        badPseudo = true;
        break;
      }
      if (badPseudo) continue;
      sel = sel.replace(/#([A-Za-z_][A-Za-z0-9_.:-]*)/g, (_, id) => {
        const scoped = scopeSvgId(id, scopeId);
        return scoped ? `#${scoped}` : `#${id}`;
      });
      if (/^svg(?=$|[\s>+~.:#])/i.test(sel)) {
        sel = `svg[data-svg-scope="${scopeId}"]` + sel.slice(3);
      } else {
        sel = `[data-svg-scope="${scopeId}"] ${sel}`;
      }
      out.push(sel);
    }
    return out.join(",");
  }
  function sanitizeSvgMediaQuery(prelude) {
    const rest = prelude.replace(/^@media\s+/i, "").trim();
    const clauses = rest.split(/\s+and\s+/i).map((c) => c.trim()).filter(Boolean);
    if (!clauses.length || clauses.length > 2) return "";
    const clean = [];
    for (const c of clauses) {
      const m = c.match(/^\(\s*(prefers-reduced-motion\s*:\s*(?:reduce|no-preference)|prefers-color-scheme\s*:\s*(?:dark|light))\s*\)$/i);
      if (!m) return "";
      clean.push(`(${m[1].toLowerCase().replace(/\s*:\s*/, ":")})`);
    }
    return `@media ${clean.join(" and ")}`;
  }
  function collectKeyframesFromCss(css, scopeId, keyframeMap, depth = 0) {
    for (const { prelude, body } of parseCssBlocks(css)) {
      const km = prelude.match(/^@(?:-(?:webkit)-)?keyframes\s+([A-Za-z_][A-Za-z0-9_-]*)$/i);
      if (km) {
        const name = km[1];
        if (!SVG_ANIM_KEYWORDS.has(name.toLowerCase())) {
          keyframeMap.set(name, `${scopeId}_${name}`);
        }
      } else if (depth < 1 && /^@media\b/i.test(prelude) && sanitizeSvgMediaQuery(prelude)) {
        collectKeyframesFromCss(body, scopeId, keyframeMap, depth + 1);
      }
    }
  }
  function sanitizeSvgStyleSheet(rawCss, scopeId, keyframeMap, state, depth = 0) {
    const css = depth === 0 ? normalizeSvgCss(rawCss) : rawCss;
    const out = [];
    for (const { prelude, body } of parseCssBlocks(css)) {
      if (!prelude) continue;
      if (prelude.startsWith("@")) {
        const km = prelude.match(/^@(?:-(?:webkit)-)?keyframes\s+([A-Za-z_][A-Za-z0-9_-]*)$/i);
        if (km) {
          const scopedName = keyframeMap.get(km[1]);
          if (!scopedName) continue;
          const steps = [];
          for (const step of parseCssBlocks(body)) {
            const sel = step.prelude.trim().replace(/\s+/g, " ");
            if (!/^(?:from|to|\d{1,3}(?:\.\d+)?%)(?:\s*,\s*(?:from|to|\d{1,3}(?:\.\d+)?%))*$/i.test(sel)) continue;
            const decls = sanitizeSvgDeclarations(step.body, scopeId, keyframeMap, true, state);
            if (decls) steps.push(`${sel}{${decls}}`);
          }
          if (steps.length) {
            state.hasMotion = true;
            out.push(`@keyframes ${scopedName}{${steps.join("")}}`);
          }
          continue;
        }
        if (depth < 1 && /^@media\b/i.test(prelude)) {
          const mq = sanitizeSvgMediaQuery(prelude);
          if (!mq) continue;
          const inner = sanitizeSvgStyleSheet(body, scopeId, keyframeMap, state, depth + 1);
          if (inner) out.push(`${mq}{${inner}}`);
        }
        continue;
      }
      const sel = sanitizeSvgSelectorList(prelude, scopeId);
      if (!sel) continue;
      const decls = sanitizeSvgDeclarations(body, scopeId, keyframeMap, false, state);
      if (decls) out.push(`${sel}{${decls}}`);
    }
    return out.join("\n");
  }
  function serializeSvgForExport(svgRaw) {
    let out = String(svgRaw || "");
    if (!out.includes("xmlns=")) {
      out = out.replace("<svg", '<svg xmlns="http://www.w3.org/2000/svg"');
    }
    if (!/--calico-/i.test(out)) return out;
    const isDark = currentVisualTheme() === "dark";
    let cs = null;
    try {
      if (typeof getComputedStyle === "function" && document?.documentElement) {
        cs = getComputedStyle(document.documentElement);
      }
    } catch {}
    const decls = [];
    for (const [k, lightDef, darkDef] of CALICO_EXPORT_VARS) {
      const live = cs?.getPropertyValue?.(k)?.trim() || "";
      const val = (live || (isDark ? darkDef : lightDef)).replace(/"/g, "'");
      decls.push(`${k}:${val}`);
    }
    const varsStyle = decls.join(";");
    return out.replace(/<svg\b([^>]*)>/i, (m, attrs) => {
      if (/\bstyle\s*=\s*"([^"]*)"/i.test(attrs)) {
        return `<svg${attrs.replace(/\bstyle\s*=\s*"([^"]*)"/i, (_, existing) => `style="${varsStyle};${existing}"`)}>`;
      }
      if (/\bstyle\s*=\s*'([^']*)'/i.test(attrs)) {
        return `<svg${attrs.replace(/\bstyle\s*=\s*'([^']*)'/i, (_, existing) => `style="${varsStyle};${existing.replace(/"/g, "'")}"`)}>`;
      }
      return `<svg${attrs} style="${varsStyle}">`;
    });
  }
  function svgNeedsLightCanvas(svgEl) {
    const raw = svgEl?.outerHTML || "";
    if (!raw) return false;
    if (/currentColor|prefers-color-scheme|--calico-/i.test(raw)) return false;
    if (/<rect\b[^>]*fill\s*=\s*["']\s*(?:#(?:0[0-9a-f]|1[0-9a-f]|2[0-9a-f])[0-9a-f]{3,5}|#(?:0|1|2)[0-9a-f]{2}|black|rgb\(\s*[0-4]\d)/i.test(raw)) {
      return false;
    }
    if (/(?:stroke|fill)\s*=\s*["']\s*(?:#(?:d|e|f)[0-9a-f]{2,5}|white)/i.test(raw) && !/(?:stroke|fill)\s*=\s*["']\s*(?:#(?:0|1|2|3)[0-9a-f]{2,5}|black)/i.test(raw)) {
      return false;
    }
    return true;
  }
  function sanitizeSvgElement(raw) {
    const src = String(raw || "").trim();
    if (!src || !/<svg[\s>]/i.test(src)) return null;
    if (typeof DOMParser !== "function") return null;
    let xmlSrc = src;
    if (!/<svg\b[^>]*\bxmlns\s*=/i.test(xmlSrc)) {
      xmlSrc = xmlSrc.replace(/<svg\b/i, '<svg xmlns="http://www.w3.org/2000/svg"');
    }
    if (/\bxlink:/i.test(xmlSrc) && !/<svg\b[^>]*\bxmlns:xlink\s*=/i.test(xmlSrc)) {
      xmlSrc = xmlSrc.replace(/<svg\b/i, '<svg xmlns:xlink="http://www.w3.org/1999/xlink"');
    }
    let doc;
    try {
      doc = new DOMParser().parseFromString(xmlSrc, "image/svg+xml");
    } catch {
      return null;
    }
    if (!doc || !doc.documentElement) return null;
    if (doc.getElementsByTagName?.("parsererror")?.length) return null;
    if (doc.getElementsByTagNameNS?.("*", "parsererror")?.length) return null;
    const root = doc.documentElement;
    if ((root.localName || root.tagName || "").toLowerCase() !== "svg") return null;
    if (root.namespaceURI !== undefined && root.namespaceURI !== SVG_NS) return null;

    const scopeId = "s_" + richVisualHash(src).slice(0, 8);
    const keyframeMap = new Map();
    const state = { hasMotion: false, hasSmil: false };
    const isSvgNamespaceNode = (el) => {
      if (el.namespaceURI !== undefined && el.namespaceURI !== SVG_NS) return false;
      const xmlnsAttr = el.getAttribute?.("xmlns");
      if (xmlnsAttr && xmlnsAttr.trim() !== SVG_NS) return false;
      if (el.namespaceURI === undefined && String(el.tagName || "").includes(":")) return false;
      return true;
    };

    const collectStyles = (node) => {
      for (const ch of [...(node.childNodes || [])]) {
        if (ch.nodeType !== 1) continue;
        const tag = (ch.localName || ch.tagName || "").toLowerCase();
        if (!isSvgNamespaceNode(ch) || !SVG_ALLOWED_TAGS.has(tag)) continue;
        if (tag === "style") {
          collectKeyframesFromCss(normalizeSvgCss(ch.textContent || ""), scopeId, keyframeMap);
        } else {
          collectStyles(ch);
        }
      }
    };
    collectStyles(root);

    const sanitizeAttrs = (el, tag, isRoot) => {
      const isSmil = SVG_SMIL_TAGS.has(tag);
      for (const attr of [...(el.attributes || [])]) {
        const name = String(attr.name || "");
        const low = name.toLowerCase();
        const val = String(attr.value || "");
        if (/^on/i.test(low)) { el.removeAttribute(name); continue; }
        if (low === "xmlns") {
          if (val.trim() !== SVG_NS) el.removeAttribute(name);
          continue;
        }
        if (low === "xmlns:xlink") {
          if (val.trim() !== XLINK_NS) el.removeAttribute(name);
          continue;
        }
        if (low.startsWith("xmlns:")) { el.removeAttribute(name); continue; }
        if (!SVG_ALLOWED_ATTRS.has(low) && !(isSmil && SVG_SMIL_ONLY_ATTRS.has(low))) {
          el.removeAttribute(name);
          continue;
        }
        if (low === "id") {
          const scoped = scopeSvgId(val, scopeId);
          if (scoped) el.setAttribute(name, scoped);
          else el.removeAttribute(name);
          continue;
        }
        if (low === "aria-labelledby" || low === "aria-describedby") {
          const ids = val.trim().split(/\s+/).map((id) => scopeSvgId(id, scopeId)).filter(Boolean);
          if (ids.length) el.setAttribute(name, ids.join(" "));
          else el.removeAttribute(name);
          continue;
        }
        if (low === "href" || low === "xlink:href") {
          const trimmed = val.trim();
          if (isRoot || !SVG_HREF_TAGS.has(tag) || isUnsafeProtocol(trimmed)) {
            el.removeAttribute(name);
            continue;
          }
          if (trimmed.startsWith("#")) {
            const scoped = scopeSvgId(trimmed.slice(1), scopeId);
            if (scoped) el.setAttribute(name, "#" + scoped);
            else el.removeAttribute(name);
            continue;
          }
          if (tag === "a" && /^https?:\/\//i.test(trimmed)) {
            el.setAttribute("target", "_blank");
            el.setAttribute("rel", "noopener noreferrer");
            continue;
          }
          el.removeAttribute(name);
          continue;
        }
        if (low === "style") {
          const cleanedStyle = sanitizeSvgDeclarations(normalizeSvgCss(val), scopeId, keyframeMap, false, state);
          if (cleanedStyle) el.setAttribute(name, cleanedStyle);
          else el.removeAttribute(name);
          continue;
        }
        if (SVG_PAINT_URL_ATTRS.has(low)) {
          const normVal = normalizeSvgCss(val).trim();
          if (isUnsafeProtocol(normVal) || /(?:https?|javascript|vbscript|data|file)\s*:/i.test(normVal)) {
            el.removeAttribute(name);
            continue;
          }
          const rewritten = sanitizeSvgUrlRefs(normVal, scopeId);
          if (rewritten === null) el.removeAttribute(name);
          else if (rewritten !== val) el.setAttribute(name, rewritten);
          continue;
        }
        if (isUnsafeProtocol(val) || /(?:javascript|vbscript|data)\s*:/i.test(val.replace(/[\u0000-\u0020]+/g, ""))) {
          el.removeAttribute(name);
        }
      }
    };

    const cleanNode = (node) => {
      for (const ch of [...(node.childNodes || [])]) {
        if (ch.nodeType === 8) { ch.remove?.(); continue; }
        if (ch.nodeType !== 1) continue;
        const tag = (ch.localName || ch.tagName || "").toLowerCase();
        if (!isSvgNamespaceNode(ch) || !SVG_ALLOWED_TAGS.has(tag)) {
          ch.remove?.();
          continue;
        }
        if (SVG_SMIL_TAGS.has(tag)) {
          const targetAttr = (ch.getAttribute?.("attributeName") || "").trim().toLowerCase();
          const triggers = [ch.getAttribute?.("begin"), ch.getAttribute?.("end")].join(" ");
          const vals = [ch.getAttribute?.("to"), ch.getAttribute?.("from"), ch.getAttribute?.("values"), ch.getAttribute?.("by"), ch.getAttribute?.("path")].join(" ");
          const attrOk = tag === "animatemotion"
            ? (!targetAttr || SVG_SMIL_SAFE_ATTRS.has(targetAttr))
            : SVG_SMIL_SAFE_ATTRS.has(targetAttr);
          const triggerBad = /accesskey\s*\(|(?:javascript|vbscript|data|http|https|file)\s*:/i.test(triggers.replace(/[\u0000-\u0020]+/g, ""));
          const valBad = /(?:javascript|vbscript|data|http|https|file)\s*:|url\s*\(/i.test(vals.replace(/[\u0000-\u0020]+/g, ""));
          if (!attrOk || triggerBad || valBad) {
            ch.remove?.();
            continue;
          }
          state.hasMotion = true;
          state.hasSmil = true;
        }
        sanitizeAttrs(ch, tag, false);
        if (tag === "style") {
          const cleanedCss = sanitizeSvgStyleSheet(ch.textContent || "", scopeId, keyframeMap, state, 0);
          if (cleanedCss) ch.textContent = cleanedCss;
          else ch.remove?.();
        } else {
          cleanNode(ch);
        }
      }
    };

    sanitizeAttrs(root, "svg", true);
    cleanNode(root);
    root.setAttribute("xmlns", SVG_NS);
    root.setAttribute("data-svg-scope", scopeId);
    if (!root.getAttribute("viewBox")) {
      const rw = parseFloat(root.getAttribute("width") || "");
      const rh = parseFloat(root.getAttribute("height") || "");
      if (Number.isFinite(rw) && rw > 0 && Number.isFinite(rh) && rh > 0) {
        root.setAttribute("viewBox", `0 0 ${rw} ${rh}`);
      }
    }
    root.removeAttribute("height");
    return { node: root, lightCanvas: svgNeedsLightCanvas(root), animated: state.hasMotion, hasSmil: state.hasSmil, scopeId };
  }
  function extractSvgMinFontSize(svgEl) {
    if (!svgEl || typeof svgEl.querySelectorAll !== "function") return 0;
    const textEls = svgEl.querySelectorAll("text, tspan");
    if (!textEls?.length) return 0;
    let minFs = Infinity;
    let hasText = false;
    for (const el of textEls) {
      if (!(el.textContent || "").trim()) continue;
      hasText = true;
      let cur = el;
      let found = 0;
      while (cur && cur.nodeType === 1) {
        const attrFs = parseFloat(cur.getAttribute?.("font-size") || "");
        if (Number.isFinite(attrFs) && attrFs > 0) { found = attrFs; break; }
        const st = String(cur.getAttribute?.("style") || "");
        const m = st.match(/font-size\s*:\s*([0-9.]+)/i);
        if (m) {
          const parsed = parseFloat(m[1]);
          if (Number.isFinite(parsed) && parsed > 0) { found = parsed; break; }
        }
        if (cur === svgEl) break;
        cur = cur.parentElement || cur.parentNode;
      }
      if (found >= 6 && found < minFs) minFs = found;
    }
    if (!hasText) return 0;
    return Number.isFinite(minFs) ? minFs : 14;
  }
  function computeResponsiveSvgMetrics(svgEl, kind) {
    let vbW = 0, vbH = 0;
    const vb = (svgEl?.getAttribute?.("viewBox") || "").trim().split(/[\s,]+/).map(Number);
    if (vb.length === 4 && Number.isFinite(vb[2]) && vb[2] > 0) {
      vbW = vb[2];
      if (Number.isFinite(vb[3]) && vb[3] > 0) vbH = vb[3];
    }
    if (!vbW) {
      const aw = parseFloat(svgEl?.getAttribute?.("width") || "");
      if (Number.isFinite(aw) && aw > 0) vbW = aw;
    }
    if (!vbW) return { natW: 0, minW: 0, vbH: 0 };
    const natW = Math.ceil(vbW);
    let minScale = 0;
    if (kind === "mermaid") {
      minScale = 0.93;
    } else {
      const minFs = extractSvgMinFontSize(svgEl);
      if (minFs > 0) {
        minScale = Math.min(1, Math.max(0.65, 10.5 / minFs));
      }
    }
    const minW = minScale > 0 ? Math.min(natW, Math.ceil(vbW * minScale)) : 0;
    return { natW, minW, vbH: Math.ceil(vbH) };
  }
  function applyResponsiveSvgSizing(svgEl, kind = "svg") {
    if (!svgEl) return;
    const { natW, minW, vbH } = computeResponsiveSvgMetrics(svgEl, kind);
    svgEl.removeAttribute?.("height");
    svgEl.removeAttribute?.("width");
    const maxW = (kind === "svg" && natW > 0 && vbH > 0)
      ? Math.max(minW, Math.ceil((560 * natW) / vbH))
      : 0;
    if (svgEl.dataset) {
      if (natW > 0) svgEl.dataset.rvNatW = String(natW);
      else delete svgEl.dataset.rvNatW;
      if (minW > 0) svgEl.dataset.rvMinW = String(minW);
      else delete svgEl.dataset.rvMinW;
      if (maxW > 0) svgEl.dataset.rvMaxW = String(maxW);
      else delete svgEl.dataset.rvMaxW;
    }
    if (svgEl.style) {
      if (natW > 0) {
        svgEl.style.setProperty?.("--rv-vb-w", natW + "px");
        svgEl.style.setProperty?.("--rv-min-w", minW + "px");
        if (kind === "svg") {
          if (maxW > 0) {
            svgEl.style.setProperty?.("--rv-max-w", maxW + "px");
            svgEl.style.width = minW > 0 ? `clamp(${minW}px, 100%, ${maxW}px)` : `min(100%, ${maxW}px)`;
          } else {
            svgEl.style.removeProperty?.("--rv-max-w");
            svgEl.style.width = minW > 0 ? `max(${minW}px, 100%)` : "100%";
          }
        } else {
          svgEl.style.removeProperty?.("--rv-max-w");
          svgEl.style.width = minW > 0 ? `clamp(${minW}px, 100%, ${natW}px)` : `min(100%, ${natW}px)`;
        }
        svgEl.style.maxWidth = "none";
      } else {
        svgEl.style.removeProperty?.("--rv-max-w");
        svgEl.style.width = "100%";
        svgEl.style.maxWidth = "100%";
      }
      svgEl.style.height = "auto";
    }
  }
  function syncRichStageScroll(card) {
    if (!card) return;
    const stage = card.querySelector?.(".rv-mermaid-stage, .rv-svg-stage");
    if (!stage) return;
    const clientW = stage.clientWidth || 0;
    const scrollW = stage.scrollWidth || 0;
    const scrollL = stage.scrollLeft || 0;
    const maxScroll = scrollW - clientW;
    const scrollable = maxScroll > 2;
    let effectiveRight = scrollW;
    if (scrollable && clientW > 0) {
      const svg = stage.querySelector?.("svg");
      if (svg && typeof svg.getBBox === "function") {
        try {
          const vb = (svg.getAttribute?.("viewBox") || "").trim().split(/[\s,]+/).map(Number);
          const sr = svg.getBoundingClientRect?.();
          if (vb.length === 4 && vb[2] > 0 && sr && sr.width > 0) {
            const bb = svg.getBBox();
            if (bb && bb.width > 0) {
              const scale = sr.width / vb[2];
              const paintedRight = Math.ceil((bb.x + bb.width - vb[0]) * scale);
              if (paintedRight > 0 && paintedRight < effectiveRight) effectiveRight = paintedRight;
            }
          }
        } catch {}
      }
    }
    const paintedFits = scrollable && scrollL === 0 && clientW > 0 && effectiveRight <= clientW + 2;
    const effectiveScrollable = scrollable && !paintedFits;
    const canScrollR = effectiveScrollable && scrollL < maxScroll - 4 && (scrollL + clientW) < effectiveRight - 4;
    card.classList?.toggle("is-painted-fit", paintedFits);
    card.classList?.toggle("is-scrollable", effectiveScrollable);
    card.classList?.toggle("can-scroll-l", effectiveScrollable && scrollL > 4);
    card.classList?.toggle("can-scroll-r", canScrollR);
    if (effectiveScrollable) {
      stage.setAttribute?.("tabindex", "0");
    } else {
      stage.removeAttribute?.("tabindex");
    }
  }
  const boundRvStageScrolls = new WeakSet();
  let rvStageRO = null;
  let _rvStagePending = new Set();
  let _rvStageRAF = 0;
  function scheduleRichStageSync(card) {
    if (!card) return;
    _rvStagePending.add(card);
    if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
    if (_rvStageRAF) return;
    const flush = () => {
      _rvStageRAF = 0;
      if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
      const batch = [..._rvStagePending];
      _rvStagePending.clear();
      for (const c of batch) if (c.isConnected) syncRichStageScroll(c);
    };
    if (typeof requestAnimationFrame === "function") _rvStageRAF = requestAnimationFrame(flush);
    else flush();
  }
  function bindRichStageScroll(card, stage) {
    if (!card || !stage) return;
    if (!boundRvStageScrolls.has(stage)) {
      boundRvStageScrolls.add(stage);
      stage.addEventListener?.("scroll", () => syncRichStageScroll(card), { passive: true });
      if (typeof ResizeObserver === "function") {
        if (!rvStageRO) {
          rvStageRO = new ResizeObserver((entries) => {
            for (const entry of entries) {
              const el = entry.target;
              const w = Math.round(entry.contentRect?.width ?? el?.clientWidth ?? 0);
              if (w <= 0) continue;
              if (el._roLastW === w) continue;
              el._roLastW = w;
              const c = el.closest?.(".rv-card");
              if (c) scheduleRichStageSync(c);
            }
          });
        }
        try { rvStageRO.observe(stage); } catch {}
      }
    }
    scheduleRichStageSync(card);
  }
  const rvMotionObservers = typeof WeakMap === "function" ? new WeakMap() : null;
  let rvDefaultMotionObserver = null;
  let rvReducedMotionMQ = null;
  try {
    rvReducedMotionMQ = typeof matchMedia === "function" ? matchMedia("(prefers-reduced-motion: reduce)") : null;
  } catch {}
  function syncSvgAnimState(card) {
    if (!card || card.dataset?.rvAnimated !== "1") return;
    const userPaused = !!card.classList?.contains("is-anim-paused");
    const offscreen = !!card.classList?.contains("is-offscreen");
    const reduced = prefersReducedMotion();
    const btn = card.querySelector?.("[data-rv-anim-toggle]");
    if (btn) {
      const icoPause = btn.querySelector?.(".ico-pause");
      const icoPlay = btn.querySelector?.(".ico-play");
      if (icoPause) icoPause.hidden = userPaused;
      if (icoPlay) icoPlay.hidden = !userPaused;
      const lbl = userPaused ? tx("rv.playMotion", "播放动效") : tx("rv.pauseMotion", "暂停动效");
      btn.title = lbl;
      btn.setAttribute("aria-label", lbl);
    }
    const svg = card.querySelector?.(".rv-svg-stage svg");
    if (svg) {
      try {
        if (userPaused || offscreen || reduced) svg.pauseAnimations?.();
        else svg.unpauseAnimations?.();
      } catch {}
    }
  }
  function getSvgMotionObserver(card) {
    if (typeof IntersectionObserver !== "function") return null;
    const scroller = card?.closest?.(".viewer, #fv-body, #rv-scroller, .mem-scroll, #v-memory") || null;
    const onEntries = (entries, io) => {
      for (const entry of entries) {
        const el = entry.target;
        if (el.isConnected === false) { io.unobserve(el); continue; }
        el.classList?.toggle("is-offscreen", !entry.isIntersecting);
        syncSvgAnimState(el);
      }
    };
    if (scroller && rvMotionObservers) {
      let obs = rvMotionObservers.get(scroller);
      if (!obs) {
        obs = new IntersectionObserver(onEntries, { root: scroller, rootMargin: "360px 0px" });
        rvMotionObservers.set(scroller, obs);
      }
      return obs;
    }
    if (!rvDefaultMotionObserver) {
      rvDefaultMotionObserver = new IntersectionObserver(onEntries, { rootMargin: "360px 0px" });
    }
    return rvDefaultMotionObserver;
  }
  function observeAnimatedSvg(card) {
    if (!card || card.dataset?.rvAnimated !== "1" || card.dataset.rvMotionWatched === "1") return;
    card.dataset.rvMotionWatched = "1";
    const obs = getSvgMotionObserver(card);
    if (obs) {
      try { obs.observe(card); } catch {}
    }
  }
  let rvIOSeen = false;
  const rvRevealObservers = typeof WeakMap === "function" ? new WeakMap() : null;
  let rvDefaultRevealObserver = null;
  const rvRevealCallbacks = typeof WeakMap === "function" ? new WeakMap() : null;
  function getRichRevealObserver(card) {
    if (typeof IntersectionObserver !== "function" || !rvRevealCallbacks) return null;
    const scroller = card?.closest?.(".viewer, #fv-body, #rv-scroller, .mem-scroll, #v-memory") || null;
    const onEntries = (entries, io) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        io.unobserve(entry.target);
        const fn = rvRevealCallbacks.get(entry.target);
        if (fn) {
          rvRevealCallbacks.delete(entry.target);
          fn();
        }
      }
    };
    if (scroller && rvRevealObservers) {
      let obs = rvRevealObservers.get(scroller);
      if (!obs) {
        obs = new IntersectionObserver(onEntries, { root: scroller, rootMargin: "0px", threshold: 0 });
        rvRevealObservers.set(scroller, obs);
      }
      return obs;
    }
    if (!rvDefaultRevealObserver) {
      rvDefaultRevealObserver = new IntersectionObserver(onEntries, { rootMargin: "0px", threshold: 0 });
    }
    return rvDefaultRevealObserver;
  }
  function scheduleRichReveal(card, onReveal) {
    if (!card || !card.isConnected || typeof onReveal !== "function") return;
    if (card.dataset?.rvRevealed === "1" || prefersReducedMotion() || !rvIOSeen || !rvRevealCallbacks || typeof IntersectionObserver !== "function") {
      onReveal();
      return;
    }
    rvRevealCallbacks.set(card, onReveal);
    const obs = getRichRevealObserver(card);
    if (obs) {
      try { obs.observe(card); return; } catch {}
    }
    rvRevealCallbacks.delete(card);
    onReveal();
  }
  function fadeOutAndRemoveEl(el, fallbackMs = 240) {
    if (!el || !el.isConnected) return;
    if (el.dataset?.rvFading === "1") return;
    if (el.dataset) el.dataset.rvFading = "1";
    if (prefersReducedMotion()) {
      el.remove?.();
      return;
    }
    el.classList?.add?.("is-fading");
    let removed = false;
    let onEnd = null;
    const finish = () => {
      if (removed) return;
      removed = true;
      clearTimeout(el._fadeTimer);
      el._fadeTimer = 0;
      if (onEnd) {
        el.removeEventListener?.("transitionend", onEnd);
        onEnd = null;
      }
      el.remove?.();
    };
    if (typeof el.addEventListener === "function") {
      onEnd = (ev) => {
        if (ev && ev.target !== el) return;
        finish();
      };
      el.addEventListener("transitionend", onEnd);
    }
    el._fadeTimer = setTimeout(finish, fallbackMs);
    if (typeof requestAnimationFrame === "function" && typeof el.getAnimations === "function") {
      requestAnimationFrame(() => {
        if (removed || !el.isConnected) return;
        try {
          const anims = el.getAnimations();
          if (!anims || anims.length === 0) finish();
        } catch {}
      });
    }
  }
  function armRichDiagramReveal(card, stage, opts = {}) {
    if (!card || !stage) return;
    const skip = !!(opts.noReveal || card.dataset?.rvRevealed === "1" || prefersReducedMotion());
    if (skip) {
      card.dataset.rvRevealed = "1";
      card.classList.remove("is-rv-pre-reveal", "is-rv-revealing");
      return;
    }
    const runReveal = () => {
      if (!card.isConnected) return;
      card.dataset.rvRevealed = "1";
      card.classList.remove("is-rv-pre-reveal");
      if (prefersReducedMotion()) return;
      card.classList.add("is-rv-revealing");
      const svgEl = stage.querySelector?.("svg");
      let done = false;
      const clean = (ev) => {
        if (ev && svgEl && ev.target !== svgEl) return;
        if (done) return;
        done = true;
        clearTimeout(card._rvRevealTimer);
        card._rvRevealTimer = 0;
        if (svgEl && card._rvRevealOnEnd) {
          svgEl.removeEventListener?.("animationend", card._rvRevealOnEnd);
          card._rvRevealOnEnd = null;
        }
        card.classList.remove("is-rv-revealing");
      };
      if (svgEl && card._rvRevealOnEnd) {
        svgEl.removeEventListener?.("animationend", card._rvRevealOnEnd);
      }
      card._rvRevealOnEnd = clean;
      svgEl?.addEventListener?.("animationend", clean);
      clearTimeout(card._rvRevealTimer);
      card._rvRevealTimer = setTimeout(clean, 280);
    };
    if (rvIOSeen && rvRevealCallbacks && typeof IntersectionObserver === "function") {
      card.classList.add("is-rv-pre-reveal");
      scheduleRichReveal(card, runReveal);
    } else {
      runReveal();
    }
  }
  function applySanitizedSvg(card, entry, hash, opts = {}) {
    const stage = card.querySelector?.(".rv-svg-stage");
    if (!stage || !entry?.node) return;
    withCalicoStreamScrollAnchor(card, () => {
      const imported = typeof document?.importNode === "function"
        ? document.importNode(entry.node, true)
        : entry.node.cloneNode(true);
      applyResponsiveSvgSizing(imported, "svg");
      if (typeof stage.replaceChildren === "function") stage.replaceChildren(imported);
      else { stage.innerHTML = ""; stage.appendChild(imported); }
      stage.classList.toggle("is-light-canvas", !!entry.lightCanvas);
      card.dataset.rvRendered = `svg:${hash}`;
      card.dataset.rvLightCanvas = entry.lightCanvas ? "1" : "0";
      const animated = !!entry.animated;
      if (animated) card.dataset.rvAnimated = "1";
      else delete card.dataset.rvAnimated;
      card.classList.remove("is-pending", "is-fallback");
      card.classList.add("is-ready");
      armRichDiagramReveal(card, stage, opts);
      const animBtn = card.querySelector?.("[data-rv-anim-toggle]");
      if (animBtn) animBtn.hidden = !animated;
      const expandBtn = card.querySelector?.('[data-rv-expand="svg"]');
      if (expandBtn) expandBtn.hidden = false;
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = false;
      const showSource = card.dataset.rvMode === "source";
      stage.hidden = showSource;
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = !showSource;
      if (animated) {
        syncSvgAnimState(card);
        observeAnimatedSvg(card);
      }
      bindRichStageScroll(card, stage);
    });
  }
  function fallbackSvgCard(card) {
    withCalicoStreamScrollAnchor(card, () => {
      card.classList.remove("is-pending", "is-ready", "is-acts-open");
      card.classList.add("is-fallback");
      card.dataset.rvRendered = "fallback";
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = true;
      const stage = card.querySelector?.(".rv-svg-stage");
      if (stage) stage.hidden = true;
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = false;
    });
  }
  function renderSvgCard(card) {
    if (!card || card.dataset?.rvKind !== "svg") return;
    const hash = card.dataset.rvHash || "";
    const sig = `svg:${hash}`;
    if (card.dataset.rvRendered === sig || card.dataset.rvRendered === "fallback") return;
    let entry = svgSanitizedCache.get(hash);
    if (entry === undefined) {
      const code = (card.querySelector?.(".rv-source code")?.textContent || "").trim();
      entry = sanitizeSvgElement(code) || null;
      if (svgSanitizedCache.size >= SVG_CACHE_MAX) {
        const oldest = svgSanitizedCache.keys().next().value;
        if (oldest !== undefined) svgSanitizedCache.delete(oldest);
      }
      svgSanitizedCache.set(hash, entry);
    }
    if (!entry) { fallbackSvgCard(card); return; }
    applySanitizedSvg(card, entry, hash);
  }
  const htmlFileCache = new Map();
  const htmlFileInflight = new Map();
  const htmlFileDeferredSizes = new Map();
  const HTML_FILE_CACHE_MAX = 40;
  const HTML_FILE_CACHE_TTL_MS = 60000;
  const HTML_LARGE_INLINE_BYTES = 512 * 1024;
  const HTML_FILE_DWELL_MS = 140;
  const HTML_FILE_SCROLL_IDLE_MS = 200;
  const rvHeightCache = new Map();
  const RV_HEIGHT_CACHE_MAX = 200;
  const htmlCardFrames = new Map();
  const htmlCardByEl = typeof WeakMap === "function" ? new WeakMap() : null;
  let mermaidLoadPromise = null;
  let mermaidQueue = Promise.resolve();
  let mermaidRenderSeq = 0;
  let mermaidInitTheme = "";
  let rvFrameSeq = 0;
  let rvLastTheme = "";

  function currentVisualTheme() {
    const t = document?.documentElement?.dataset?.theme;
    if (t === "dark") return "dark";
    if (t === "light") return "light";
    return darkMQ?.matches ? "dark" : "light";
  }
  function isCompactHtmlCard(card) {
    if (typeof innerWidth === "number" && innerWidth <= 760) return true;
    return !!card?.closest?.("#file-view");
  }
  function rvHeightMax(card) {
    // Reply stages cap their natural height in CSS so viewport growth restores it.
    if (card?.dataset?.outputMachine !== undefined) return 8192;
    return isCompactHtmlCard(card) ? 380 : 460;
  }
  function rvHeightKey(card) {
    const h = card?.dataset?.rvHash || "";
    if (!h) return "";
    return `${isCompactHtmlCard(card) ? "c" : "w"}:${h}`;
  }
  function rememberRvHeight(card, height) {
    const key = rvHeightKey(card);
    if (!key || !height) return;
    rvHeightCache.set(key, height);
    if (rvHeightCache.size > RV_HEIGHT_CACHE_MAX) rvHeightCache.delete(rvHeightCache.keys().next().value);
  }
  function rvRandToken() {
    if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
      const a = new Uint32Array(2);
      crypto.getRandomValues(a);
      return a[0].toString(36) + a[1].toString(36);
    }
    return Math.random().toString(36).slice(2) + Date.now().toString(36);
  }
  function mermaidConfig(isDark) {
    const sans = '-apple-system, BlinkMacSystemFont, "Inter", "PingFang SC", "Hiragino Sans GB", "Segoe UI", sans-serif';
    const bgCol = isDark ? "#111113" : "#ffffff";
    const inkCol = isDark ? "#ededeb" : "#111111";
    const edgeInk = isDark ? "#9e9e98" : "#63635d";
    const nodeStroke = isDark ? "#363640" : "#cecec8";
    const clusterStroke = isDark ? "#2c2c34" : "#dcdcd8";
    const linkCol = isDark ? "#747480" : "#787872";
    const arrowCol = isDark ? "#9c9ca8" : "#3f3f3a";
    const actorLineCol = isDark ? "#2c2c34" : "#dcdcd6";
    return {
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      logLevel: 5,
      fontFamily: sans,
      htmlLabels: false,
      theme: "base",
      themeVariables: isDark ? {
        darkMode: true,
        background: "#111113",
        fontFamily: sans,
        fontSize: "14px",
        primaryColor: "#1c1c21",
        primaryTextColor: "#ededeb",
        primaryBorderColor: "#363640",
        secondaryColor: "#222228",
        secondaryTextColor: "#ededeb",
        secondaryBorderColor: "#40404c",
        tertiaryColor: "#151518",
        tertiaryTextColor: "#ededeb",
        tertiaryBorderColor: "#2c2c34",
        lineColor: "#747480",
        textColor: "#ededeb",
        mainBkg: "#1c1c21",
        nodeBorder: "#363640",
        clusterBkg: "#151518",
        clusterBorder: "#2c2c34",
        defaultLinkColor: "#747480",
        titleColor: "#ededeb",
        edgeLabelBackground: "#111113",
        actorBkg: "#202026",
        actorBorder: "#40404c",
        actorTextColor: "#ededeb",
        actorLineColor: "#2c2c34",
        signalColor: "#9c9ca8",
        signalTextColor: "#ededeb",
        labelBoxBkgColor: "#151518",
        labelBoxBorderColor: "#2c2c34",
        labelTextColor: "#ededeb",
        loopTextColor: "#9e9e98",
        noteBkgColor: "#18181d",
        noteBorderColor: "#32323b",
        noteTextColor: "#ededeb",
        activationBkgColor: "#26262f",
        activationBorderColor: "#555562",
        sequenceNumberColor: "#111113",
        pie1: "#dcdcd9", pie2: "#a8a8a3", pie3: "#76767a", pie4: "#4d4d55", pie5: "#34343b", pie6: "#232329",
        pieStrokeColor: "#111113", pieStrokeWidth: "1px", pieOpacity: "0.95",
        pieSectionTextColor: "#111113", pieTitleTextColor: "#ededeb", pieLegendTextColor: "#c8c8c3",
        cScale0: "#1c1c21", cScale1: "#222228", cScale2: "#292932", cScale3: "#34343f",
        cScaleLabel0: "#ededeb", cScaleLabel1: "#ededeb", cScaleLabel2: "#ededeb", cScaleLabel3: "#ededeb",
      } : {
        darkMode: false,
        background: "#ffffff",
        fontFamily: sans,
        fontSize: "14px",
        primaryColor: "#ffffff",
        primaryTextColor: "#111111",
        primaryBorderColor: "#cecec8",
        secondaryColor: "#f5f5f3",
        secondaryTextColor: "#111111",
        secondaryBorderColor: "#b8b8b0",
        tertiaryColor: "#f7f7f6",
        tertiaryTextColor: "#111111",
        tertiaryBorderColor: "#dcdcd8",
        lineColor: "#787872",
        textColor: "#111111",
        mainBkg: "#ffffff",
        nodeBorder: "#cecec8",
        clusterBkg: "#f7f7f6",
        clusterBorder: "#dcdcd8",
        defaultLinkColor: "#787872",
        titleColor: "#111111",
        edgeLabelBackground: "#ffffff",
        actorBkg: "#f4f4f2",
        actorBorder: "#b8b8b0",
        actorTextColor: "#111111",
        actorLineColor: "#dcdcd6",
        signalColor: "#3f3f3a",
        signalTextColor: "#111111",
        labelBoxBkgColor: "#ffffff",
        labelBoxBorderColor: "#dcdcd8",
        labelTextColor: "#111111",
        loopTextColor: "#63635d",
        noteBkgColor: "#f7f7f5",
        noteBorderColor: "#dcdcd6",
        noteTextColor: "#111111",
        activationBkgColor: "#efefec",
        activationBorderColor: "#a8a8a0",
        sequenceNumberColor: "#ffffff",
        pie1: "#27272a", pie2: "#52525b", pie3: "#8e8e88", pie4: "#bdbdb7", pie5: "#dcdcd8", pie6: "#efefed",
        pieStrokeColor: "#ffffff", pieStrokeWidth: "1px", pieOpacity: "0.95",
        pieSectionTextColor: "#ffffff", pieTitleTextColor: "#111111", pieLegendTextColor: "#3f3f46",
        cScale0: "#ffffff", cScale1: "#f5f5f3", cScale2: "#ecece8", cScale3: "#dcdcd8",
        cScaleLabel0: "#111111", cScaleLabel1: "#111111", cScaleLabel2: "#111111", cScaleLabel3: "#111111",
      },
      themeCSS: [
        `:where(svg) { background: transparent; }`,
        `:where(.node rect, .node circle, .node ellipse, .node polygon, .node path, rect.actor, .note) { stroke: ${nodeStroke}; stroke-width: 1px; }`,
        `:where(.node rect, rect.actor, .note) { rx: 8px; ry: 8px; }`,
        `:where(.cluster rect) { stroke: ${clusterStroke}; stroke-width: 1px; stroke-dasharray: 4 3; rx: 10px; ry: 10px; }`,
        `:where(.flowchart-link, .edgePath path, .messageLine0, .messageLine1) { stroke: ${linkCol}; stroke-width: 1.25px; }`,
        `:where(.arrowheadPath, .marker) { fill: ${arrowCol}; stroke: ${arrowCol}; }`,
        `:where(.actor-line) { stroke: ${actorLineCol}; stroke-width: 1px; stroke-dasharray: 3 3; }`,
        `:where(.nodeLabel, .label, .node text, .node tspan, text.actor > tspan) { font-weight: 500; font-size: 14px; fill: ${inkCol}; }`,
        `:where(.edgeLabel, .edgeLabel p, .edgeLabel text, .edgeLabel tspan, .messageText) { font-weight: 400; font-size: 12.5px; color: ${edgeInk}; fill: ${edgeInk}; }`,
        `:where(.edgeLabel rect, .labelBkg) { fill: ${bgCol}; opacity: 1; rx: 4px; ry: 4px; }`,
        `:where(.cluster-label .nodeLabel, .cluster-label text, .cluster-label tspan) { font-weight: 500; font-size: 12px; color: ${edgeInk}; fill: ${edgeInk}; }`,
      ].join("\n"),
      flowchart: { htmlLabels: false, curve: "basis", padding: 12, nodeSpacing: 24, rankSpacing: 36, useMaxWidth: false },
      sequence: { useMaxWidth: false, diagramMarginX: 12, diagramMarginY: 10, boxMargin: 10, actorMargin: 40, messageMargin: 32, mirrorActors: false },
      gantt: { useMaxWidth: false },
      er: { useMaxWidth: false },
      state: { useMaxWidth: false },
      class: { useMaxWidth: false },
    };
  }
  function loadMermaid() {
    const existing = typeof mermaid !== "undefined" ? mermaid : globalThis.mermaid;
    if (existing && typeof existing.render === "function") return Promise.resolve(existing);
    if (mermaidLoadPromise) return mermaidLoadPromise;
    if (typeof document === "undefined" || !document.head) return Promise.reject(new Error("mermaid DOM unavailable"));
    mermaidLoadPromise = new Promise((resolve, reject) => {
      const s = document.createElement("script");
      s.src = RV_MERMAID_SCRIPT;
      s.async = true;
      s.onload = () => {
        const m = typeof mermaid !== "undefined" ? mermaid : globalThis.mermaid;
        if (m && typeof m.render === "function") resolve(m);
        else { mermaidLoadPromise = null; reject(new Error("mermaid unavailable")); }
      };
      s.onerror = () => {
        mermaidLoadPromise = null;
        reject(new Error("mermaid script load failed"));
      };
      document.head.appendChild(s);
    });
    return mermaidLoadPromise;
  }
  function isMobileMermaidViewport() {
    return typeof innerWidth === "number" && innerWidth <= 760;
  }
  function mermaidLayoutKey() {
    return isMobileMermaidViewport() ? "m" : "d";
  }
  function rewriteMermaidLrToTd(code) {
    const lines = String(code || "").split("\n");
    let inFrontmatter = false;
    for (let i = 0; i < lines.length; i++) {
      const trimmed = lines[i].trim();
      if (i === 0 && trimmed === "---") { inFrontmatter = true; continue; }
      if (inFrontmatter) { if (trimmed === "---") inFrontmatter = false; continue; }
      if (!trimmed || trimmed.startsWith("%%")) continue;
      const m = lines[i].match(/^(\s*(?:flowchart|graph)\s+)LR(\b.*)$/i);
      if (!m) return null;
      lines[i] = m[1] + "TD" + m[2];
      return lines.join("\n");
    }
    return null;
  }
  function extractSvgViewBoxWidth(svgHtml) {
    const s = String(svgHtml || "");
    const m = s.match(/\bviewBox\s*=\s*["']\s*[-+0-9.eE]+[\s,]+[-+0-9.eE]+[\s,]+([-+0-9.eE]+)[\s,]+[-+0-9.eE]+\s*["']/i);
    if (m) {
      const w = parseFloat(m[1]);
      if (Number.isFinite(w) && w > 0) return w;
    }
    const wm = s.match(/<svg\b[^>]*\bwidth\s*=\s*["']\s*([0-9.]+)(?:px)?\s*["']/i);
    if (wm) {
      const w = parseFloat(wm[1]);
      if (Number.isFinite(w) && w > 0) return w;
    }
    return 0;
  }
  function applyMermaidSvg(card, svg, themeKey, hash, layoutKey = mermaidLayoutKey(), opts = {}) {
    const stage = card.querySelector?.(".rv-mermaid-stage");
    if (!stage) return;
    withCalicoStreamScrollAnchor(card, () => {
      stage.innerHTML = svg;
      const svgEl = stage.querySelector?.("svg");
      if (svgEl) {
        applyResponsiveSvgSizing(svgEl, "mermaid");
        for (const rect of svgEl.querySelectorAll?.(".node rect, rect.actor, .cluster rect") || []) {
          const w = parseFloat(rect.getAttribute?.("width") || "0");
          const h = parseFloat(rect.getAttribute?.("height") || "0");
          if ((!w || w >= 18) && (!h || h >= 18)) {
            const r = rect.closest?.(".cluster") ? "10" : "8";
            rect.setAttribute?.("rx", r);
            rect.setAttribute?.("ry", r);
          }
        }
      }
      stage.style.minHeight = "";
      card.dataset.rvRendered = `${themeKey}:${layoutKey}:${hash}`;
      card.dataset.rvTheme = themeKey;
      card.dataset.rvLayout = layoutKey;
      card.classList.remove("is-pending", "is-fallback");
      card.classList.add("is-ready");
      armRichDiagramReveal(card, stage, opts);
      const expandBtn = card.querySelector?.('[data-rv-expand="mermaid"]');
      if (expandBtn) expandBtn.hidden = false;
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = false;
      const showSource = card.dataset.rvMode === "source";
      stage.hidden = showSource;
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = !showSource;
      if (!showSource) {
        const mh = Math.round(stage.offsetHeight || 0);
        if (mh > 40) rememberRvHeight(card, mh);
      }
      bindRichStageScroll(card, stage);
    });
  }
  function fallbackMermaidCard(card) {
    withCalicoStreamScrollAnchor(card, () => {
      card.classList.remove("is-pending", "is-ready", "is-acts-open");
      card.classList.add("is-fallback");
      card.dataset.rvRendered = "fallback";
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = true;
      const stage = card.querySelector?.(".rv-mermaid-stage");
      if (stage) { stage.hidden = true; stage.style.minHeight = ""; }
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = false;
    });
  }
  function renderMermaidCard(card, opts = {}) {
    if (!card || card.dataset?.rvKind !== "mermaid") return;
    const hash = card.dataset.rvHash || "";
    const themeKey = currentVisualTheme();
    const layoutKey = mermaidLayoutKey();
    const cacheKey = `${themeKey}:${layoutKey}:${hash}`;
    if (!opts.force && card.dataset.rvRendered === cacheKey) return;
    if (!opts.force && card.dataset.rvRendered === "fallback") return;
    const cachedSvg = mermaidSvgCache.get(cacheKey);
    if (cachedSvg) {
      applyMermaidSvg(card, cachedSvg, themeKey, hash, layoutKey, opts);
      return;
    }
    if (card.dataset.rvRendering === cacheKey) return;
    const code = (card.querySelector?.(".rv-source code")?.textContent || "").trim();
    if (!code) { fallbackMermaidCard(card); return; }
    card.dataset.rvRendering = cacheKey;
    const stage = card.querySelector?.(".rv-mermaid-stage");
    if (stage && card.classList.contains("is-ready")) {
      const h = stage.offsetHeight || 0;
      if (h > 40) stage.style.minHeight = h + "px";
    }
    mermaidQueue = mermaidQueue.then(async () => {
      if (!card.isConnected) return;
      const curTheme = currentVisualTheme();
      const curLayout = mermaidLayoutKey();
      const curKey = `${curTheme}:${curLayout}:${hash}`;
      const hitNow = mermaidSvgCache.get(curKey);
      if (hitNow) {
        applyMermaidSvg(card, hitNow, curTheme, hash, curLayout, opts);
        return;
      }
      let m;
      try {
        m = await loadMermaid();
      } catch {
        if (card.isConnected) fallbackMermaidCard(card);
        return;
      }
      if (!card.isConnected) return;
      if (mermaidInitTheme !== curTheme) {
        m.initialize(mermaidConfig(curTheme === "dark"));
        mermaidInitTheme = curTheme;
      }
      const rid = `calico-mmd-${++mermaidRenderSeq}`;
      let ridTd = "";
      let tempHost = null;
      const cleanMermaidId = (id) => {
        if (!id) return;
        document.getElementById?.("d" + id)?.remove?.();
        const sEl = document.getElementById?.(id);
        if (sEl && !sEl.closest?.(".rv-mermaid-stage")) sEl.remove?.();
      };
      try {
        if (typeof m.parse === "function") {
          const valid = await m.parse(code, { suppressErrors: true });
          if (valid === false) {
            if (card.isConnected) fallbackMermaidCard(card);
            return;
          }
        }
        if (typeof document?.createElement === "function" && document.body) {
          tempHost = document.createElement("div");
          tempHost.style.cssText = "position:fixed;left:-99999px;top:0;width:820px;visibility:hidden;pointer-events:none;";
          document.body.appendChild(tempHost);
        }
        const res = await m.render(rid, code, tempHost || undefined);
        let svg = typeof res === "string" ? res : (res?.svg || "");
        cleanMermaidId(rid);
        if (!svg || !svg.includes("<svg")) {
          if (card.isConnected) fallbackMermaidCard(card);
          return;
        }
        if (curLayout === "m") {
          const tdCode = rewriteMermaidLrToTd(code);
          if (tdCode) {
            const lrW = extractSvgViewBoxWidth(svg);
            const containerW = (stage?.clientWidth > 0 ? stage.clientWidth : 0) || Math.max(280, (typeof innerWidth === "number" ? innerWidth : 390) - 34);
            if (lrW > containerW * 1.25) {
              try {
                ridTd = `calico-mmd-${++mermaidRenderSeq}`;
                const tdRes = await m.render(ridTd, tdCode, tempHost || undefined);
                const tdSvg = typeof tdRes === "string" ? tdRes : (tdRes?.svg || "");
                cleanMermaidId(ridTd);
                if (tdSvg && tdSvg.includes("<svg")) {
                  const tdW = extractSvgViewBoxWidth(tdSvg);
                  if (tdW > 0 && tdW < lrW * 0.9) svg = tdSvg;
                }
              } catch {}
            }
          }
        }
        if (tempHost) { tempHost.remove(); tempHost = null; }
        if (mermaidSvgCache.size >= MERMAID_CACHE_MAX) {
          const oldest = mermaidSvgCache.keys().next().value;
          if (oldest !== undefined) mermaidSvgCache.delete(oldest);
        }
        mermaidSvgCache.set(curKey, svg);
        if (card.isConnected) applyMermaidSvg(card, svg, curTheme, hash, curLayout, opts);
      } catch {
        if (card.isConnected) fallbackMermaidCard(card);
      } finally {
        if (card.dataset.rvRendering === cacheKey) delete card.dataset.rvRendering;
        if (tempHost) tempHost.remove();
        cleanMermaidId(rid);
        cleanMermaidId(ridTd);
        if (typeof requestAnimationFrame === "function") {
          await new Promise((r) => requestAnimationFrame(r));
        }
      }
    });
  }
  function calicoThemeVarsCss() {
    return `<style id="calico-theme-vars">:root,:root[data-theme="light"]{color-scheme:light;--calico-bg:#ffffff;--calico-surface:#f7f7f6;--calico-surface-2:#efefed;--calico-ink:#111111;--calico-fg:#111111;--calico-fg-2:#55554f;--calico-muted:#8e8e88;--calico-line:#e9e9e6;--calico-line-2:#dcdcd8;--calico-accent:#111111;--calico-ok:#15803d;--calico-attn:#9e4908;--calico-danger:#b42318;--calico-font:${CALICO_FONT_SANS};--calico-mono:${CALICO_FONT_MONO}}:root[data-theme="dark"]{color-scheme:dark;--calico-bg:#111113;--calico-surface:#151518;--calico-surface-2:#1b1b1f;--calico-ink:#ededeb;--calico-fg:#ededeb;--calico-fg-2:#a8a8a3;--calico-muted:#858580;--calico-line:#26262b;--calico-line-2:#34343b;--calico-accent:#dcdcd9;--calico-ok:#58c285;--calico-attn:#e0a258;--calico-danger:#e38c85;--calico-font:${CALICO_FONT_SANS};--calico-mono:${CALICO_FONT_MONO}}:where(html){background:transparent}:where(body){background:transparent;color:var(--calico-ink);font-family:var(--calico-font);margin:0}</style>`;
  }
  // Serialized into the sandbox. Drawer and standalone frames follow the
  // theme but do not report measurements or taps to the containing page.
  function htmlCardBridge(theme, id, token, measure, fit) {
    const root = document.documentElement;
    let lastH = 0, lastW = 0, lastV = 0, raf = 0;
    function applyTheme(t) {
      root.dataset.theme = root.dataset.calicoTheme = root.style.colorScheme = t;
      const meta = document.querySelector('meta[name="color-scheme"]');
      if (meta) meta.content = t;
    }
    function clipsPage(body) {
      // The viewport inherits body overflow when html leaves it visible.
      let x = getComputedStyle(root).overflowX;
      if (x === "visible") x = getComputedStyle(body).overflowX;
      return x === "hidden" || x === "clip";
    }
    function report() {
      raf = 0;
      const body = document.body;
      if (!body || !innerWidth || !innerHeight || document.visibilityState === "hidden") return;
      const clipped = fit && clipsPage(body);
      let right = clipped ? Math.max(root.offsetWidth, body.offsetWidth) : 0;
      let bottom = 0;
      for (const el of body.children) {
        if (el.tagName === "SCRIPT" || el.tagName === "STYLE") continue;
        const box = el.getBoundingClientRect();
        bottom = Math.max(bottom, box.bottom);
        // A centered canvas can start left of the viewport. Fit its layout
        // width, excluding floating menus and horizontally shifted decoration.
        if (clipped && box.right > 0 && box.left < root.clientWidth && Math.max(box.right, box.width) > root.clientWidth) {
          const s = getComputedStyle(el);
          if (s.position === "absolute" || s.position === "fixed" || s.visibility !== "visible") continue;
          if ((s.transform !== "none" || s.translate !== "none") && Math.abs(el.offsetLeft - box.left) > 1) continue;
          right = Math.max(right, Math.max(0, Math.round(box.left)) + (el.offsetWidth || Math.round(box.width)));
        }
      }
      if (bottom > 0) bottom += parseFloat(getComputedStyle(body).paddingBottom) || 0;
      // A fixed-height body still counts once the fitted viewport contains it.
      const overflow = fit || body.scrollHeight > innerHeight ? body.scrollHeight : 0;
      const height = Math.ceil(Math.max(bottom, overflow));
      const viewport = fit ? innerWidth : 0;
      // 100vw includes the scrollbar gutter even when the page clips it.
      let width = viewport;
      if (fit && (!clipped || right > innerWidth + 2)) width += Math.max(0, (clipped ? right : root.scrollWidth) - root.clientWidth);
      if (!height || (Math.abs(height - lastH) < 4 && width === lastW && viewport === lastV)) return;
      lastH = height;
      lastW = width;
      lastV = viewport;
      parent.postMessage({ type: "calico:card-height", id, token, height, width, clipped, viewport, viewportHeight: innerHeight }, "*");
    }
    function schedule() {
      if (!raf) raf = requestAnimationFrame(report);
    }
    applyTheme(theme);
    window.addEventListener("message", ({ data }) => {
      if (data?.type !== "calico-theme" && data?.type !== "calico:theme") return;
      if (data.theme !== "light" && data.theme !== "dark") return;
      applyTheme(data.theme);
      window.dispatchEvent(new CustomEvent("calico-theme", { detail: { theme: data.theme } }));
      if (measure) schedule();
    });
    if (!measure) return;
    document.addEventListener("click", ({ target }) => {
      if (target?.closest?.("a,button,input,select,textarea,summary,label,[role=button]")) return;
      parent.postMessage({ type: "calico:card-tap", id, token }, "*");
    });
    if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", schedule, { once: true });
    else schedule();
    window.addEventListener("load", schedule, { once: true });
    if (fit) {
      window.addEventListener("resize", schedule);
      document.addEventListener("visibilitychange", schedule);
    }
    if (typeof ResizeObserver === "function" && document.body) new ResizeObserver(schedule).observe(document.body);
    setTimeout(schedule, 180);
  }
  function buildSandboxedCardSrcdoc(rawHtml, { frameId, token, isFragment, isDark, measure = true, fit = false }) {
    const src = String(rawHtml || "");
    const theme = isDark ? "dark" : "light";
    const varsStyle = calicoThemeVarsCss();
    const args = JSON.stringify([theme, frameId || "", token || "", measure, fit]);
    const bridge = `<script>(${htmlCardBridge.toString()})(...${args});<\/script>`;
    const hasDoc = /<!doctype\s+html|<html[\s>]/i.test(src);
    if (!hasDoc && isFragment) {
      return `<!doctype html><html lang="zh-CN" data-theme="${theme}" data-calico-theme="${theme}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="${theme}">${varsStyle}<style>:where(*){box-sizing:border-box}:where(html,body){margin:0;padding:0;background:transparent;color:var(--calico-ink);font-family:var(--calico-font);font-size:13.5px;line-height:1.55;overflow-x:hidden}</style></head><body>${src}${bridge}</body></html>`;
    }
    let out = src;
    if (/<html\b[^>]*>/i.test(out)) {
      out = out.replace(/<html\b([^>]*)>/i, (m, attrs) => {
        let nextAttrs = attrs;
        if (/\bdata-theme\s*=/i.test(nextAttrs)) {
          nextAttrs = nextAttrs.replace(/\bdata-theme\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)/i, `data-theme="${theme}"`);
        } else {
          nextAttrs = `${nextAttrs} data-theme="${theme}"`;
        }
        return `<html${nextAttrs}>`;
      });
    }
    const metaCS = /<meta\b[^>]*name\s*=\s*["']color-scheme["']/i.test(out) ? "" : `<meta name="color-scheme" content="${theme}">`;
    const headInject = metaCS + varsStyle;
    if (/<head\b[^>]*>/i.test(out)) {
      out = out.replace(/<head\b[^>]*>/i, (m) => m + headInject);
    } else if (/<html\b[^>]*>/i.test(out)) {
      out = out.replace(/<html\b[^>]*>/i, (m) => m + `<head>${headInject}</head>`);
    } else {
      out = headInject + out;
    }
    // By functions: a script's "$&" is no pattern of replace's.
    if (/<\/body>/i.test(out)) return out.replace(/<\/body>/i, () => bridge + "</body>");
    if (/<\/html>/i.test(out)) return out.replace(/<\/html>/i, () => bridge + "</html>");
    return out + bridge;
  }
  function fmtHtmlCardSize(bytes) {
    const n = Number(bytes) || 0;
    if (n >= 1048576) return (n / 1048576).toFixed(1) + " MB";
    if (n >= 1024) return Math.round(n / 1024) + " KB";
    return n > 0 ? n + " B" : "";
  }
  function rememberDeferredHtmlSize(path, size) {
    if (!path || !(size > 0)) return;
    if (htmlFileDeferredSizes.size >= 64 && !htmlFileDeferredSizes.has(path)) {
      const oldest = htmlFileDeferredSizes.keys().next().value;
      if (oldest !== undefined) htmlFileDeferredSizes.delete(oldest);
    }
    htmlFileDeferredSizes.set(path, size);
  }
  function deferLargeHtmlCard(card, stage, title, size) {
    if (!card || !stage) return;
    const hash = card.dataset?.rvHash || "";
    const szText = fmtHtmlCardSize(size);
    const actLabel = tx("rv.htmlTapPreview", "点击加载预览");
    card.classList.remove("is-pending", "is-error", "is-ready");
    card.classList.add("is-deferred");
    card.dataset.rvDeferredHash = hash;
    if (size > 0) card.dataset.rvDeferredSize = String(size);
    delete card.dataset.rvMounting;
    if (stage.style) stage.style.height = "";
    const infoHtml = `<span class="rv-html-defer-ico" aria-hidden="true">${ICON_RV_VISUAL}</span>`
      + `<span class="rv-html-defer-name">${esc(title)}</span>`
      + (szText ? `<span class="rv-html-defer-sep" aria-hidden="true">·</span><span class="rv-html-defer-size">${esc(szText)}</span>` : "");
    stage.innerHTML = `<button type="button" class="rv-html-defer" data-rv-load-html aria-label="${esc(tx("rv.htmlTapPreviewAria", "加载 {name} 的内联预览", { name: title }))}"><span class="rv-html-defer-meta">${infoHtml}</span><span class="rv-html-defer-act">${esc(actLabel)}</span></button>`;
  }
  async function getCachedHtmlFile(path, opts = null) {
    const maxAutoBytes = opts && opts.maxAutoBytes > 0 ? opts.maxAutoBytes : 0;
    const now = Date.now();
    const hit = htmlFileCache.get(path);
    if (hit && now - hit.at < HTML_FILE_CACHE_TTL_MS) return hit.data;
    const inflightKey = (maxAutoBytes > 0 ? "auto:" : "full:") + path;
    let p = htmlFileInflight.get(inflightKey);
    if (!p) {
      p = fetchHtmlFile(path, fileTries(), "", maxAutoBytes > 0 ? { maxAutoBytes } : null).then((data) => {
        htmlFileInflight.delete(inflightKey);
        if (data?.deferred) {
          rememberDeferredHtmlSize(path, data.size);
          return data;
        }
        if (data && typeof data.htmlText === "string") {
          if (htmlFileCache.size >= HTML_FILE_CACHE_MAX) {
            const oldest = htmlFileCache.keys().next().value;
            if (oldest !== undefined) htmlFileCache.delete(oldest);
          }
          htmlFileCache.set(path, { data, at: Date.now() });
        }
        return data;
      }).catch((err) => {
        htmlFileInflight.delete(inflightKey);
        throw err;
      });
      htmlFileInflight.set(inflightKey, p);
    }
    return p;
  }
  function disposeHtmlCardRec(rec) {
    if (!rec) return;
    rec.detach?.();
    clearTimeout(rec.revealFallbackTimer);
    clearTimeout(rec.heightRevealTimer);
    clearTimeout(rec.settleTimer);
    if (rec.raf1 && typeof cancelAnimationFrame === "function") cancelAnimationFrame(rec.raf1);
    if (rec.raf2 && typeof cancelAnimationFrame === "function") cancelAnimationFrame(rec.raf2);
    rec.revealFallbackTimer = rec.heightRevealTimer = rec.settleTimer = rec.raf1 = rec.raf2 = 0;
    if (rec.frameId) htmlCardFrames.delete(rec.frameId);
    _pendingHtmlCardHeights.delete(rec);
    if (rec.card && htmlCardByEl?.get(rec.card) === rec) htmlCardByEl.delete(rec.card);
  }
  function disposeHtmlCard(card) {
    if (!card) return;
    cancelHtmlDwellTimer(card);
    card._rvMountSeq = (card._rvMountSeq || 0) + 1;
    if (card.dataset) delete card.dataset.rvMounting;
    rvRevealCallbacks?.delete(card);
    const rec = htmlCardByEl?.get(card);
    if (rec) {
      disposeHtmlCardRec(rec);
      return;
    }
    for (const [, r] of htmlCardFrames) {
      if (r?.card === card) disposeHtmlCardRec(r);
    }
  }
  function hasMountedHtmlCardIn(root) {
    if (!root || !htmlCardFrames.size) return false;
    for (const rec of htmlCardFrames.values()) {
      const c = rec?.card;
      if (c && c.isConnected !== false && (root === c || root.contains?.(c))) return true;
    }
    return false;
  }
  function disposeHtmlCardsIn(root) {
    if (!root || root.nodeType !== 1) return;
    if (root.classList?.contains("rv-html-card")) disposeHtmlCard(root);
    if (root.childElementCount > 0 && typeof root.querySelectorAll === "function") {
      for (const c of root.querySelectorAll(".rv-html-card")) disposeHtmlCard(c);
    }
  }
  function pruneDisconnectedHtmlFrames() {
    for (const [id, rec] of [...htmlCardFrames.entries()]) {
      if (!rec?.iframe?.isConnected) {
        htmlCardFrames.delete(id);
        disposeHtmlCardRec(rec);
      }
    }
  }
  async function mountHtmlCard(card, opts = null) {
    if (!card) return;
    const kind = card.dataset?.rvKind;
    if (kind !== "html-file" && kind !== "html-code") return;
    const force = !!(opts && opts.force);
    const hash = card.dataset.rvHash || "";
    const stage = card.querySelector?.("[data-rv-stage]");
    if (!stage) return;
    const existingFrame = stage.querySelector?.("iframe") || null;
    if (card.dataset.rvMountedHash === hash && existingFrame) {
      const keepSk = !card.classList?.contains("is-ready");
      let keptSk = false;
      for (const ch of [...(stage.children || [])]) {
        if (ch === existingFrame) continue;
        if (keepSk && !keptSk && ch.classList?.contains("rv-html-skeleton")) { keptSk = true; continue; }
        ch.remove?.();
      }
      return;
    }
    if (!force && card.dataset.rvDeferredHash === hash && card.classList?.contains("is-deferred")) return;
    if (card.dataset.rvMounting === hash) return;
    const hKey = rvHeightKey(card);
    const prevH = hKey ? rvHeightCache.get(hKey) : 0;
    if (prevH && !stage.style.height) stage.style.height = prevH + "px";

    disposeHtmlCard(card);
    if (force && card.classList?.contains("is-deferred")) {
      card.classList.remove("is-deferred");
      card.classList.add("is-pending");
      delete card.dataset.rvDeferredHash;
      delete card.dataset.rvDeferredSize;
      stage.innerHTML = `<div class="rv-html-skeleton" aria-hidden="true"><span>${esc(kind === "html-file" ? tx("file.snapLoading", "加载预览中…") : tx("rv.htmlLoading", "渲染卡片中…"))}</span></div>`;
    }
    const mountSeq = (card._rvMountSeq = (card._rvMountSeq || 0) + 1);
    card.dataset.rvMounting = hash;
    const allowDefer = !force && card.dataset.rvRevealed !== "1";
    let frameOutput;
    let rawHtml = "";
    let title = card.dataset.rvTitle || tx("file.htmlPreviewTitle", "HTML 预览");
    if (kind === "html-file") {
      const path = card.dataset.rvPath || "";
      const machine = card.dataset.outputMachine;
      const output = machine !== undefined;
      title = baseFileName(path);
      if (allowDefer && !output) {
        const knownDef = htmlFileDeferredSizes.get(path);
        if (knownDef > HTML_LARGE_INLINE_BYTES) {
          deferLargeHtmlCard(card, stage, title, knownDef);
          return;
        }
        const hit = htmlFileCache.get(path);
        const hitSize = hit && Date.now() - hit.at < HTML_FILE_CACHE_TTL_MS
          ? Math.max(hit.data?.size || 0, hit.data?.htmlText?.length || 0)
          : 0;
        if (hitSize > HTML_LARGE_INLINE_BYTES) {
          rememberDeferredHtmlSize(path, hitSize);
          deferLargeHtmlCard(card, stage, title, hitSize);
          return;
        }
      }
      try {
        // A reply belongs to one machine. Never reuse another session's path-only cache.
        const limits = allowDefer ? { maxAutoBytes: HTML_LARGE_INLINE_BYTES } : null;
        const hf = output ? await fetchHtmlFile(path, [machine], EXACT_QS, limits) : await getCachedHtmlFile(path, limits);
        if (!card.isConnected || card._rvMountSeq !== mountSeq) {
          if (card.dataset.rvMounting === hash) delete card.dataset.rvMounting;
          return;
        }
        if (hf?.deferred) {
          deferLargeHtmlCard(card, stage, title, hf.size);
          return;
        }
        if (!hf || typeof hf.htmlText !== "string") {
          withCalicoStreamScrollAnchor(card, () => {
            card.classList.remove("is-pending");
            card.classList.add("is-error");
            const missing = output ? tx("rv.htmlOutputMissing", "未找到这个 HTML 文件，可点击下方标题重试。")
              : tx("rv.htmlNotFound", "未找到这个 HTML 文件，可点下方「在抽屉打开」重试。");
            stage.innerHTML = `<div class="rv-html-err">${esc(missing)}</div>`;
            stage.style.height = "auto";
          });
          delete card.dataset.rvMounting;
          return;
        }
        const fileSize = Math.max(hf.size || 0, hf.htmlText.length);
        if (allowDefer && fileSize > HTML_LARGE_INLINE_BYTES) {
          if (!output) rememberDeferredHtmlSize(path, fileSize);
          deferLargeHtmlCard(card, stage, title, fileSize);
          return;
        }
        rawHtml = hf.htmlText;
        // Apply the same isolation as the project review, including its network and navigation restrictions.
        if (output) {
          frameOutput = (await ensureAppViewerLoaded()).porReplyFrame;
          if (!frameOutput) throw new Error(tx("rv.htmlLoadErr", "加载 HTML 预览失败"));
        }
      } catch (err) {
        if (!card.isConnected || card._rvMountSeq !== mountSeq) {
          if (card.dataset.rvMounting === hash) delete card.dataset.rvMounting;
          return;
        }
        withCalicoStreamScrollAnchor(card, () => {
          card.classList.remove("is-pending");
          card.classList.add("is-error");
          stage.innerHTML = `<div class="rv-html-err">${esc(err?.message || tx("rv.htmlLoadErr", "加载 HTML 预览失败"))}</div>`;
          stage.style.height = "auto";
        });
        delete card.dataset.rvMounting;
        return;
      }
    } else {
      rawHtml = card.querySelector?.(".rv-source code")?.textContent || "";
      if (allowDefer && rawHtml.length > HTML_LARGE_INLINE_BYTES) {
        deferLargeHtmlCard(card, stage, title, rawHtml.length);
        return;
      }
    }
    if (!card.isConnected || card._rvMountSeq !== mountSeq) {
      if (card.dataset.rvMounting === hash) delete card.dataset.rvMounting;
      return;
    }
    pruneDisconnectedHtmlFrames();
    const frameId = `rvf-${++rvFrameSeq}`;
    const token = rvRandToken();
    const curTheme = currentVisualTheme();
    const instantReveal = card.dataset.rvRevealed === "1" || prefersReducedMotion();
    const iframe = document.createElement("iframe");
    iframe.className = instantReveal ? "rv-html-frame is-loading is-settled" : "rv-html-frame is-loading";
    iframe.setAttribute("sandbox", HTML_SANDBOX_ATTR);
    iframe.setAttribute("referrerpolicy", "no-referrer");
    iframe.setAttribute("allow", "focus-without-user-activation 'none'");
    iframe.setAttribute("title", title);
    if (iframe.style) iframe.style.colorScheme = curTheme;
    const pinnedOrigin = typeof Origin === "function" ? new Origin() : null;
    let keptSk = false;
    for (const ch of [...(stage.children || [])]) {
      if (!instantReveal && !keptSk && ch.classList?.contains("rv-html-skeleton")) { keptSk = true; continue; }
      ch.remove?.();
    }
    stage.appendChild(iframe);

    let frameArmed = instantReveal || typeof requestAnimationFrame !== "function";
    let pendingReveal = false;
    let revealScheduled = false;
    let revealed = false;

    const removeAllSkels = () => {
      for (const ch of [...(stage.children || [])]) {
        if (ch !== iframe && ch.classList?.contains("rv-html-skeleton")) ch.remove?.();
      }
    };
    const settleFrame = () => {
      clearTimeout(rec.settleTimer);
      rec.settleTimer = 0;
      if (card._rvMountSeq !== mountSeq || !iframe.isConnected) return;
      iframe.classList.add("is-settled");
      removeAllSkels();
    };
    const finishReveal = () => {
      if (revealed || card._rvMountSeq !== mountSeq) return;
      if (!card.isConnected || !iframe.isConnected) return;
      revealed = true;
      clearTimeout(rec.revealFallbackTimer);
      rec.revealFallbackTimer = 0;
      clearTimeout(rec.heightRevealTimer);
      rec.heightRevealTimer = 0;
      rec.revealed = true;
      card.dataset.rvRevealed = "1";
      card.classList.remove("is-pending", "is-error");
      card.classList.add("is-ready");
      iframe.classList.remove("is-loading");
      iframe.classList.add("is-loaded");
      if (instantReveal) {
        settleFrame();
        return;
      }
      const sk = stage.querySelector?.(".rv-html-skeleton");
      if (sk) fadeOutAndRemoveEl(sk, 220);
      if (typeof iframe.addEventListener === "function") {
        const onEnd = (ev) => {
          if (ev && ev.target !== iframe) return;
          iframe.removeEventListener?.("transitionend", onEnd);
          settleFrame();
        };
        iframe.addEventListener("transitionend", onEnd);
      }
      rec.settleTimer = setTimeout(settleFrame, 260);
    };
    const triggerReveal = () => {
      if (revealed || revealScheduled || card._rvMountSeq !== mountSeq) return;
      revealScheduled = true;
      clearTimeout(rec.revealFallbackTimer);
      rec.revealFallbackTimer = 0;
      clearTimeout(rec.heightRevealTimer);
      rec.heightRevealTimer = 0;
      if (!frameArmed) {
        pendingReveal = true;
        return;
      }
      scheduleRichReveal(card, finishReveal);
    };
    const rec = {
      frameId, iframe, card, stage, hash, token,
      pinnedOrigin, originPinned: false,
      updates: 0, lastH: prevH || 0,
      revealed: false,
      triggerReveal,
      heightRevealTimer: 0,
      revealFallbackTimer: 0,
      settleTimer: 0,
      raf1: 0,
      raf2: 0,
    };
    htmlCardFrames.set(frameId, rec);
    htmlCardByEl?.set(card, rec);
    if (!frameArmed) {
      rec.raf1 = requestAnimationFrame(() => {
        rec.raf1 = 0;
        if (card._rvMountSeq !== mountSeq) return;
        frameArmed = true;
        if (pendingReveal && !revealed && card.isConnected) {
          pendingReveal = false;
          rec.raf2 = requestAnimationFrame(() => {
            rec.raf2 = 0;
            if (!revealed && card._rvMountSeq === mountSeq && card.isConnected) scheduleRichReveal(card, finishReveal);
          });
        }
      });
    }
    iframe.addEventListener?.("load", () => {
      if (card._rvMountSeq !== mountSeq || !iframe.isConnected) return;
      const liveTheme = currentVisualTheme();
      if (iframe.style) iframe.style.colorScheme = liveTheme;
      try { iframe.contentWindow?.postMessage({ type: "calico-theme", theme: liveTheme }, "*"); } catch {}
      triggerReveal();
    });
    rec.revealFallbackTimer = setTimeout(() => {
      rec.revealFallbackTimer = 0;
      triggerReveal();
    }, 2400);
    const srcdoc = buildSandboxedCardSrcdoc(rawHtml, {
      frameId, token,
      isFragment: kind === "html-code", fit: !!frameOutput,
      isDark: curTheme === "dark",
    });
    if (frameOutput) rec.detach = frameOutput(rec, srcdoc);
    else iframe.srcdoc = srcdoc;
    card.dataset.rvMountedHash = hash;
    delete card.dataset.rvMounting;
  }
  function isCoarseRvPointer() {
    try {
      if (typeof matchMedia === "function" && matchMedia("(pointer: coarse)").matches) return true;
    } catch {}
    return typeof innerWidth === "number" && innerWidth <= 760;
  }
  function closeOtherRvFloatActs(exceptCard) {
    for (const open of document.querySelectorAll?.(".rv-card.is-acts-open") || []) {
      if (open !== exceptCard) open.classList.remove("is-acts-open");
    }
  }
  const _pendingHtmlCardHeights = new Map();
  function applyHtmlCardHeight(rec, clamped, opts = {}) {
    if (!rec?.iframe?.isConnected || !rec.stage) return;
    withCalicoStreamScrollAnchor(rec.card, () => {
      rec.lastH = clamped;
      rec.stage.style.height = clamped + "px";
      rememberRvHeight(rec.card, clamped);
    }, { skipStick: !!opts.skipStick });
  }
  function handleRichCardMessage(ev) {
    const data = ev?.data;
    if (!data || typeof data !== "object") return;
    const isBridge = data.type === "calico:card-height";
    const isCardTap = data.type === "calico:card-tap";
    const isUserResize = data.type === "calico:resize";
    if (!isBridge && !isCardTap && !isUserResize) return;
    let rec = null;
    if ((isBridge || isCardTap) && typeof data.id === "string") {
      rec = htmlCardFrames.get(data.id) || null;
      if (!rec || data.token !== rec.token) return;
    } else if (isUserResize) {
      for (const r of htmlCardFrames.values()) {
        if (r?.iframe?.contentWindow && ev.source === r.iframe.contentWindow) { rec = r; break; }
      }
    }
    if (!rec || !rec.iframe?.isConnected || !rec.iframe.contentWindow || ev.source !== rec.iframe.contentWindow) return;
    if (typeof Origin === "function" && typeof Origin.from === "function") {
      try {
        const senderOrigin = Origin.from(ev);
        if (!rec.originPinned) {
          rec.pinnedOrigin = senderOrigin;
          rec.originPinned = true;
        } else if (!senderOrigin.isSameOrigin(rec.pinnedOrigin)) {
          return;
        }
      } catch {
      }
    }
    if (isCardTap) {
      if (isCoarseRvPointer() && rec.card) {
        const next = !rec.card.classList.contains("is-acts-open");
        closeOtherRvFloatActs(next ? rec.card : null);
        rec.card.classList.toggle("is-acts-open", next);
      }
      return;
    }
    const rawH = Number(data.height);
    if (!Number.isFinite(rawH) || rawH <= 0) return;
    if (rec.stage?.hidden || rec.card?.dataset?.rvMode === "source" || rec.card?.closest?.(".is-parked, .is-layout-parked")) return;
    if (!rec.revealed && !rec.heightRevealTimer && typeof rec.triggerReveal === "function") {
      rec.heightRevealTimer = setTimeout(() => {
        rec.heightRevealTimer = 0;
        rec.triggerReveal();
      }, 220);
    }
    if (rec.updates >= 24) return;
    if (isBridge && rec.fit && !rec.fit(data)) return;
    const maxH = rvHeightMax(rec.card);
    const clamped = Math.round(Math.max(64, Math.min(maxH, rawH * (rec.scale || 1) + 2)));
    if (Math.abs(clamped - (rec.lastH || 0)) < 4) return;
    rec.updates++;
    if (isLayoutGliding()) {
      _pendingHtmlCardHeights.set(rec, clamped);
      return;
    }
    applyHtmlCardHeight(rec, clamped);
  }
  if (typeof addEventListener === "function") {
    addEventListener("message", handleRichCardMessage);
  }
  function carryRichVisualState(oldEl, newEl) {
    if (!oldEl || !newEl) return;
    const oldCards = oldEl.querySelectorAll?.(".rv-card[data-rv-hash]");
    const newCards = newEl.querySelectorAll?.(".rv-card[data-rv-hash]");
    if (!oldCards?.length || !newCards?.length) return;
    const buckets = new Map();
    for (const oc of oldCards) {
      const k = `${oc.dataset?.rvKind || ""}:${oc.dataset?.rvHash || ""}`;
      if (!buckets.has(k)) buckets.set(k, []);
      buckets.get(k).push(oc);
    }
    const curTheme = currentVisualTheme();
    const curLayout = mermaidLayoutKey();
    for (const nc of newCards) {
      const kind = nc.dataset?.rvKind || "";
      const hash = nc.dataset?.rvHash || "";
      const q = buckets.get(`${kind}:${hash}`);
      const oc = q?.shift();
      if (!oc) continue;
      if (oc.dataset?.rvMode === "source") {
        setRichCardMode(nc, "source");
      }
      if (oc.dataset?.rvRevealed === "1") {
        nc.dataset.rvRevealed = "1";
      }
      if (kind === "mermaid") {
        const svg = mermaidSvgCache.get(`${curTheme}:${curLayout}:${hash}`);
        if (svg) applyMermaidSvg(nc, svg, curTheme, hash, curLayout, { noReveal: true });
      } else if (kind === "svg") {
        const entry = svgSanitizedCache.get(hash);
        if (entry) {
          if (oc.classList?.contains("is-anim-paused")) nc.classList.add("is-anim-paused");
          applySanitizedSvg(nc, entry, hash, { noReveal: true });
        }
      } else if (kind === "html-file" || kind === "html-code") {
        const oh = oc.querySelector?.("[data-rv-stage]")?.style?.height;
        const ns = nc.querySelector?.("[data-rv-stage]");
        if (oh && ns) ns.style.height = oh;
        if (oc.dataset?.rvDeferredHash === hash && oc.classList?.contains("is-deferred") && ns) {
          const defTitle = kind === "html-file" ? baseFileName(nc.dataset?.rvPath || "") : (nc.dataset?.rvTitle || tx("file.htmlPreviewTitle", "HTML 预览"));
          deferLargeHtmlCard(nc, ns, defTitle, +oc.dataset.rvDeferredSize || 0);
        }
      }
    }
  }
  function setRichCardMode(card, mode) {
    if (!card) return;
    withCalicoStreamScrollAnchor(card, () => {
      const kind = card.dataset?.rvKind || "";
      const isDiagram = kind === "mermaid" || kind === "svg";
      const showSource = mode === "source";
      card.dataset.rvMode = showSource ? "source" : (isDiagram ? "diagram" : "preview");
      const stage = card.querySelector?.(".rv-mermaid-stage, .rv-svg-stage, .rv-html-stage");
      const srcEl = card.querySelector?.(".rv-source");
      if (stage) stage.hidden = showSource;
      if (srcEl) srcEl.hidden = !showSource;
      if (!showSource && isDiagram) syncRichStageScroll(card);
      if (!showSource && (kind === "html-file" || kind === "html-code")) {
        const f = stage?.querySelector?.("iframe");
        if (f?.contentWindow) {
          try { f.contentWindow.postMessage({ type: "calico-theme", theme: currentVisualTheme() }, "*"); } catch {}
        }
      }
      const btn = card.querySelector?.('[data-rv-toggle="source"]');
      if (btn) {
        btn.setAttribute("aria-pressed", showSource ? "true" : "false");
        btn.classList.toggle("on", showSource);
        if (btn.classList?.contains("rv-ico")) {
          btn.innerHTML = showSource ? ICON_RV_VISUAL : ICON_RV_CODE;
        } else {
          btn.textContent = showSource ? (isDiagram ? tx("rv.btnDiagram", "图表") : tx("rv.btnPreview", "预览")) : tx("rv.btnSource", "源码");
        }
        const lbl = showSource ? (isDiagram ? tx("rv.backDiagram", "切回图表") : tx("rv.backPreview", "切回预览")) : tx("rv.viewSource", "查看源码");
        btn.title = lbl;
        btn.setAttribute("aria-label", lbl);
      }
    });
  }
  async function mountReplyImage(card) {
    const { outputPath: path, outputMachine: machine } = card.dataset;
    const stage = card.querySelector(".reply-output-image");
    let img;
    try {
      const f = await fetchFile(path, machine, EXACT_QS, { thumbW: thumbRequestWidth() * 2 });
      if (!card.isConnected) return;
      if (f?.kind !== "image") throw new Error();
      img = new Image();
      img.alt = card.getAttribute("aria-label");
      img.src = URL.createObjectURL(new Blob([f.blob], { type: f.thumbMime || imgMime(path) }));
      try { await img.decode(); } finally { URL.revokeObjectURL(img.src); }
    } catch {
      img = null;
    }
    if (!card.isConnected) return;
    // A slow first preview may outlive the opening scroll pin. Follow only if still at the end.
    const th = card.closest(".thread");
    const sc = th && isChatPage(th) && !th._scrollPin && !th._restore ? scroller(th) : null;
    const atEnd = sc && sc.scrollHeight - sc.scrollTop - sc.clientHeight <= 1;
    withCalicoStreamScrollAnchor(card, () => {
      stage.style.height = "";
      if (img) stage.replaceChildren(img);
      else stage.textContent = tx("lb.loadErr", "这张图片加载失败了。");
      card.classList.remove("is-pending");
    });
    if (img) rememberRvHeight(card, stage.offsetHeight);
    else rvHeightCache.delete(rvHeightKey(card));
    // The image loaded off-DOM, so the thread's capture listener missed its load event.
    if (atEnd) sc.scrollTop = sc.scrollHeight;
    else reconcileThreadScrollPin(th);
  }
  function activateRichCard(card) {
    if (!card || !card.isConnected) return;
    const kind = card.dataset?.rvKind;
    if (kind === "mermaid") renderMermaidCard(card);
    else if (kind === "svg") renderSvgCard(card);
    else if (kind === "image-file") mountReplyImage(card);
    else if (kind === "html-file" || kind === "html-code") mountHtmlCard(card);
  }
  const rvRootObservers = typeof WeakMap === "function" ? new WeakMap() : null;
  let rvDefaultObserver = null;
  const rvHtmlFileObservers = typeof WeakMap === "function" ? new WeakMap() : null;
  let rvDefaultHtmlFileObserver = null;
  const rvHtmlScrollStates = typeof WeakMap === "function" ? new WeakMap() : null;
  const rvDefaultHtmlScrollState = { lastScrollAt: 0, flushTimer: 0, visible: new Set(), obs: null, bound: false };
  const rvHtmlDwellTimers = typeof WeakMap === "function" ? new WeakMap() : null;

  function cancelHtmlDwellTimer(card) {
    if (!card || !rvHtmlDwellTimers) return;
    const tid = rvHtmlDwellTimers.get(card);
    if (tid) {
      clearTimeout(tid);
      rvHtmlDwellTimers.delete(card);
    }
  }
  function isHtmlScrollerActive(scroller, st) {
    if (scroller?.classList?.contains?.("is-scrolling")) return true;
    if (st && st.lastScrollAt > 0) {
      const now = typeof performance !== "undefined" ? performance.now() : Date.now();
      if (now - st.lastScrollAt < HTML_FILE_SCROLL_IDLE_MS) return true;
    }
    return false;
  }
  function flushVisibleHtmlFileCards(scroller, st) {
    if (!st || !st.visible.size) return;
    if (isHtmlScrollerActive(scroller, st)) {
      if (!st.flushTimer) {
        st.flushTimer = setTimeout(() => {
          st.flushTimer = 0;
          flushVisibleHtmlFileCards(scroller, st);
        }, 80);
      }
      return;
    }
    for (const card of [...st.visible]) {
      if (!card || card.isConnected === false) {
        st.visible.delete(card);
        cancelHtmlDwellTimer(card);
        continue;
      }
      scheduleHtmlFileCardMount(card, scroller, st, true);
    }
  }
  function bindHtmlScrollTarget(target, scroller, st) {
    if (!target || typeof target.addEventListener !== "function") return;
    target.addEventListener("scroll", () => {
      st.lastScrollAt = typeof performance !== "undefined" ? performance.now() : Date.now();
      for (const c of st.visible) cancelHtmlDwellTimer(c);
      clearTimeout(st.flushTimer);
      st.flushTimer = setTimeout(() => { st.flushTimer = 0; flushVisibleHtmlFileCards(scroller, st); }, HTML_FILE_SCROLL_IDLE_MS);
    }, { passive: true });
    target.addEventListener("scrollend", () => {
      st.lastScrollAt = 0;
      clearTimeout(st.flushTimer);
      st.flushTimer = 0;
      flushVisibleHtmlFileCards(scroller, st);
    }, { passive: true });
  }
  function getHtmlScrollState(scroller) {
    if (!scroller || !rvHtmlScrollStates) {
      if (!rvDefaultHtmlScrollState.bound) {
        rvDefaultHtmlScrollState.bound = true;
        bindHtmlScrollTarget(typeof window !== "undefined" ? window : null, null, rvDefaultHtmlScrollState);
      }
      return rvDefaultHtmlScrollState;
    }
    let st = rvHtmlScrollStates.get(scroller);
    if (!st) {
      st = { lastScrollAt: 0, flushTimer: 0, visible: new Set(), obs: null };
      rvHtmlScrollStates.set(scroller, st);
      bindHtmlScrollTarget(scroller, scroller, st);
    }
    return st;
  }
  function armHtmlScrollFlush(scroller, st, ms) {
    if (!st || st.flushTimer) return;
    st.flushTimer = setTimeout(() => { st.flushTimer = 0; flushVisibleHtmlFileCards(scroller, st); }, ms);
  }
  function scheduleHtmlFileCardMount(card, scroller, st, settled = false) {
    if (!card || card.isConnected === false) return;
    const hash = card.dataset?.rvHash || "";
    const stage = card.querySelector?.("[data-rv-stage]");
    if (
      (card.dataset.rvMountedHash === hash && stage?.querySelector?.("iframe")) ||
      card.dataset.rvMounting === hash ||
      (card.dataset.rvDeferredHash === hash && card.classList?.contains("is-deferred"))
    ) {
      st?.visible?.delete(card);
      cancelHtmlDwellTimer(card);
      st?.obs?.unobserve?.(card);
      return;
    }
    if (isHtmlScrollerActive(scroller, st)) {
      cancelHtmlDwellTimer(card);
      armHtmlScrollFlush(scroller, st, HTML_FILE_SCROLL_IDLE_MS);
      return;
    }
    if (settled) {
      cancelHtmlDwellTimer(card);
      st?.visible?.delete(card);
      st?.obs?.unobserve?.(card);
      mountHtmlCard(card);
      return;
    }
    if (rvHtmlDwellTimers?.has(card)) return;
    const tid = setTimeout(() => {
      rvHtmlDwellTimers?.delete(card);
      if (!card.isConnected || !st?.visible?.has(card)) return;
      if (isHtmlScrollerActive(scroller, st)) { armHtmlScrollFlush(scroller, st, HTML_FILE_SCROLL_IDLE_MS); return; }
      st.visible.delete(card);
      st.obs?.unobserve?.(card);
      mountHtmlCard(card);
    }, HTML_FILE_DWELL_MS);
    rvHtmlDwellTimers?.set(card, tid);
  }
  function getHtmlFileObserver(card) {
    if (typeof IntersectionObserver !== "function") return null;
    const scroller = card?.closest?.(".viewer, #fv-body, #rv-scroller, .mem-scroll, #v-memory") || null;
    const st = getHtmlScrollState(scroller);
    const onEntries = (entries, io) => {
      rvIOSeen = true;
      for (const entry of entries) {
        const el = entry.target;
        if (el.isConnected === false) {
          st.visible.delete(el);
          cancelHtmlDwellTimer(el);
          io.unobserve(el);
          continue;
        }
        if (entry.isIntersecting) {
          st.visible.add(el);
          scheduleHtmlFileCardMount(el, scroller, st, false);
        } else {
          st.visible.delete(el);
          cancelHtmlDwellTimer(el);
        }
      }
    };
    if (scroller && rvHtmlFileObservers) {
      let obs = rvHtmlFileObservers.get(scroller);
      if (!obs) {
        obs = new IntersectionObserver(onEntries, { root: scroller, rootMargin: "80px 0px" });
        rvHtmlFileObservers.set(scroller, obs);
      }
      st.obs = obs;
      return obs;
    }
    if (!rvDefaultHtmlFileObserver) {
      rvDefaultHtmlFileObserver = new IntersectionObserver(onEntries, { rootMargin: "80px 0px" });
    }
    st.obs = rvDefaultHtmlFileObserver;
    return rvDefaultHtmlFileObserver;
  }
  function getRichVisualObserver(card) {
    if (typeof IntersectionObserver !== "function") return null;
    const scroller = card?.closest?.(".viewer, #fv-body, #rv-scroller, .mem-scroll, #v-memory") || null;
    if (scroller && rvRootObservers) {
      let obs = rvRootObservers.get(scroller);
      if (!obs) {
        obs = new IntersectionObserver((entries, io) => {
          rvIOSeen = true;
          for (const entry of entries) {
            if (!entry.isIntersecting) continue;
            io.unobserve(entry.target);
            activateRichCard(entry.target);
          }
        }, { root: scroller, rootMargin: "360px 0px" });
        rvRootObservers.set(scroller, obs);
      }
      return obs;
    }
    if (!rvDefaultObserver) {
      rvDefaultObserver = new IntersectionObserver((entries, io) => {
        rvIOSeen = true;
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          io.unobserve(entry.target);
          activateRichCard(entry.target);
        }
      }, { rootMargin: "360px 0px" });
    }
    return rvDefaultObserver;
  }
  function observeRichVisuals(root) {
    if (!root || root.nodeType !== 1) return;
    const cards = [];
    if (root.classList?.contains("rv-card") && root.dataset?.rvKind) cards.push(root);
    if (root.childElementCount > 0) {
      for (const c of root.querySelectorAll?.(".rv-card[data-rv-kind]") || []) cards.push(c);
    }
    if (!cards.length) return;
    const curTheme = currentVisualTheme();
    const curLayout = mermaidLayoutKey();
    for (const card of cards) {
      const kind = card.dataset.rvKind;
      const hash = card.dataset.rvHash || "";
      if (kind === "mermaid") {
        const cachedSvg = mermaidSvgCache.get(`${curTheme}:${curLayout}:${hash}`);
        if (cachedSvg && card.dataset.rvRendered !== `${curTheme}:${curLayout}:${hash}`) {
          applyMermaidSvg(card, cachedSvg, curTheme, hash, curLayout);
          card.dataset.rvWatched = "1";
          continue;
        }
        const hk = rvHeightKey(card);
        const prevH = hk ? rvHeightCache.get(hk) : 0;
        const st = card.querySelector?.(".rv-mermaid-stage");
        if (prevH && st && !st.style.minHeight) st.style.minHeight = prevH + "px";
      } else if (kind === "svg") {
        const cachedEntry = svgSanitizedCache.get(hash);
        if (cachedEntry && card.dataset.rvRendered !== `svg:${hash}`) {
          applySanitizedSvg(card, cachedEntry, hash);
          card.dataset.rvWatched = "1";
          continue;
        }
      } else if (kind === "html-file" || kind === "html-code") {
        const st = card.querySelector?.("[data-rv-stage]");
        if (card.dataset.rvMountedHash === hash && st?.querySelector?.("iframe")) {
          card.dataset.rvWatched = "1";
          continue;
        }
        if (card.dataset.rvDeferredHash === hash && card.classList?.contains("is-deferred")) {
          card.dataset.rvWatched = "1";
          continue;
        }
        const hk = rvHeightKey(card);
        const prevH = hk ? rvHeightCache.get(hk) : 0;
        if (prevH && st && !st.style.height) st.style.height = prevH + "px";
      }
      if (card.dataset.rvWatched === "1") continue;
      card.dataset.rvWatched = "1";
      if (kind === "image-file") {
        const height = rvHeightCache.get(rvHeightKey(card));
        if (height) card.querySelector(".reply-output-image").style.height = height + "px";
      }
      const obs = kind === "html-file" ? getHtmlFileObserver(card) : getRichVisualObserver(card);
      if (obs) obs.observe(card);
      else activateRichCard(card);
    }
  }
  let rvThemeMermaidRAF = 0;
  function isRichCardHiddenOrParked(card) {
    if (!card) return true;
    return !!card.closest?.(".is-parked, .is-layout-parked, [hidden]");
  }
  function flushVisibleMermaidTheme() {
    rvThemeMermaidRAF = 0;
    const liveTheme = currentVisualTheme();
    for (const card of document.querySelectorAll?.(".rv-mermaid.is-ready") || []) {
      if (card.dataset?.rvTheme !== liveTheme && !isRichCardHiddenOrParked(card)) {
        renderMermaidCard(card, { force: true, noReveal: true });
      }
    }
  }
  function onRichVisualThemeChange() {
    const nextTheme = currentVisualTheme();
    if (nextTheme === rvLastTheme) return;
    rvLastTheme = nextTheme;
    if (typeof requestAnimationFrame === "function") {
      if (rvThemeMermaidRAF) cancelAnimationFrame(rvThemeMermaidRAF);
      rvThemeMermaidRAF = requestAnimationFrame(flushVisibleMermaidTheme);
    } else {
      flushVisibleMermaidTheme();
    }
    pruneDisconnectedHtmlFrames();
    for (const rec of htmlCardFrames.values()) {
      if (isRichCardHiddenOrParked(rec.card)) continue;
      if (rec.iframe?.style) rec.iframe.style.colorScheme = nextTheme;
      try {
        rec.iframe?.contentWindow?.postMessage({ type: "calico-theme", theme: nextTheme }, "*");
      } catch {}
    }
    for (const frame of document.querySelectorAll?.("iframe.fv-html-sandbox") || []) {
      if (isRichCardHiddenOrParked(frame)) continue;
      if (frame?.style) frame.style.colorScheme = nextTheme;
      try {
        frame.contentWindow?.postMessage({ type: "calico-theme", theme: nextTheme }, "*");
      } catch {}
    }
  }
  function syncHtmlCardsOnShow(root) {
    pruneDisconnectedHtmlFrames();
    const liveTheme = currentVisualTheme();
    const scope = root && typeof root.querySelectorAll === "function" ? root : document;
    for (const card of scope.querySelectorAll?.(".rv-mermaid.is-ready") || []) {
      if (card.dataset?.rvTheme !== liveTheme && !isRichCardHiddenOrParked(card)) {
        renderMermaidCard(card, { force: true, noReveal: true });
      }
    }
    for (const rec of htmlCardFrames.values()) {
      if (root && rec.card && typeof root.contains === "function" && !root.contains(rec.card)) continue;
      if (rec.iframe?.style) rec.iframe.style.colorScheme = liveTheme;
      if (rec.revealed && rec.stage) {
        for (const ch of [...(rec.stage.children || [])]) {
          if (ch !== rec.iframe && ch.classList?.contains("rv-html-skeleton")) ch.remove?.();
        }
        rec.iframe?.classList?.add("is-settled");
      }
      if (!rec.stage?.hidden && rec.card?.dataset?.rvMode !== "source") {
        try { rec.iframe?.contentWindow?.postMessage({ type: "calico-theme", theme: liveTheme }, "*"); } catch {}
      }
    }
  }
  function onRichVisualViewportChange() {
    const nextLayout = mermaidLayoutKey();
    for (const card of document.querySelectorAll?.(".rv-mermaid.is-ready") || []) {
      if (card.dataset?.rvLayout !== nextLayout) renderMermaidCard(card, { force: true, noReveal: true });
    }
    pruneDisconnectedHtmlFrames();
    for (const rec of htmlCardFrames.values()) {
      const maxH = rvHeightMax(rec.card);
      if (rec.lastH > maxH) applyHtmlCardHeight(rec, maxH, { skipStick: true });
    }
  }
  if (typeof addEventListener === "function") {
    rvLastTheme = currentVisualTheme();
    addEventListener("calico:theme", onRichVisualThemeChange);
  }
  darkMQ?.addEventListener?.("change", onRichVisualThemeChange);
  rvReducedMotionMQ?.addEventListener?.("change", () => {
    for (const card of document.querySelectorAll?.('.rv-svg[data-rv-animated="1"]') || []) {
      syncSvgAnimState(card);
    }
  });
  try {
    const rvMobileMQ = typeof matchMedia === "function" ? matchMedia("(max-width: 760px)") : null;
    rvMobileMQ?.addEventListener?.("change", onRichVisualViewportChange);
  } catch {}
  document.addEventListener?.("click", (ev) => {
    const animBtn = ev.target?.closest?.("[data-rv-anim-toggle]");
    if (animBtn) {
      const card = animBtn.closest(".rv-svg");
      if (card) {
        ev.preventDefault();
        card.classList.toggle("is-anim-paused");
        syncSvgAnimState(card);
      }
      return;
    }
    const toggleBtn = ev.target?.closest?.('[data-rv-toggle="source"]');
    if (toggleBtn) {
      const card = toggleBtn.closest(".rv-card");
      if (card) {
        ev.preventDefault();
        const nextMode = card.dataset.rvMode === "source" ? "visual" : "source";
        setRichCardMode(card, nextMode);
        if (nextMode !== "source") activateRichCard(card);
      }
      return;
    }
    const expandBtn = ev.target?.closest?.('[data-rv-expand="mermaid"], [data-rv-expand="svg"]');
    const stageClick = !expandBtn ? ev.target?.closest?.(".rv-mermaid.is-ready .rv-mermaid-stage, .rv-svg.is-ready .rv-svg-stage") : null;
    if (expandBtn || stageClick) {
      const card = (expandBtn || stageClick).closest(".rv-mermaid, .rv-svg");
      const isSvgCard = card?.dataset?.rvKind === "svg";
      const svgEl = card?.querySelector?.(isSvgCard ? ".rv-svg-stage svg" : ".rv-mermaid-stage svg");
      if (svgEl) {
        ev.preventDefault();
        closeOtherRvFloatActs(null);
        openLightbox([{
          svgNode: svgEl.cloneNode(true),
          svgHtml: svgEl.outerHTML,
          lightCanvas: isSvgCard && card.dataset.rvLightCanvas === "1",
          title: isSvgCard ? tx("rv.svgChart", "SVG 图表") : tx("rv.mermaidChart", "Mermaid 图表"),
          alt: isSvgCard ? tx("rv.svgChart", "SVG 图表") : tx("rv.mermaidChart", "Mermaid 图表"),
          dlName: isSvgCard ? "diagram.svg" : "mermaid-diagram.svg",
        }], 0);
      }
      return;
    }
    if (!ev.target?.closest?.(".rv-card")) {
      closeOtherRvFloatActs(null);
    }
    const loadHtmlBtn = ev.target?.closest?.("[data-rv-load-html]");
    if (loadHtmlBtn) {
      const card = loadHtmlBtn.closest(".rv-html-card");
      if (card) {
        ev.preventDefault();
        mountHtmlCard(card, { force: true });
      }
      return;
    }
    const openWinBtn = ev.target?.closest?.("[data-rv-open-win]");
    if (openWinBtn) {
      ev.preventDefault();
      const path = openWinBtn.dataset.rvOpenWin || "";
      if (!path) return;
      const cached = htmlFileCache.get(path)?.data;
      const curMachine = cached?.machine || fileContextMachine() || "";
      const isRemoteHub = !!hubOf(curMachine);
      if ((isStandaloneMode() || isRemoteHub) && typeof cached?.htmlText === "string") {
        const themedHtml = buildSandboxedCardSrcdoc(cached.htmlText, { frameId: "win", token: "", isFragment: false, isDark: currentVisualTheme() === "dark", measure: false });
        if (!openSandboxedHtmlWindow(baseFileName(cached.path || path), themedHtml)) {
          toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
        }
        return;
      }
      if (isRemoteHub) {
        const win = window.open("", "_blank");
        if (win) { try { win.opener = null; } catch {} }
        openSandboxedHtmlRemote(path, win);
        return;
      }
      const win = window.open(htmlFileURL(path, curMachine), "_blank");
      if (win) { try { win.opener = null; } catch {} return; }
      toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
      return;
    }
    const openCodeWinBtn = ev.target?.closest?.("[data-rv-open-code-win]");
    if (openCodeWinBtn) {
      ev.preventDefault();
      const card = openCodeWinBtn.closest(".rv-html-card");
      const rawHtml = card?.querySelector?.(".rv-source code")?.textContent || "";
      if (!rawHtml.trim()) return;
      const title = card?.dataset?.rvTitle || tx("rv.htmlCard", "HTML 卡片");
      const docHtml = buildSandboxedCardSrcdoc(rawHtml, {
        frameId: "win", token: "", isFragment: true, isDark: currentVisualTheme() === "dark",
      });
      if (!openSandboxedHtmlWindow(title, docHtml)) {
        toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
      }
    }
  });

  const CODE_FOLD_THRESHOLD = 18;
  const CODE_FOLD_HEAD = 14;
  const ICON_MD_COPY = `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><g class="ic-copy"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></g><path class="ic-ok" d="m4 12 5 5L20 6"/></svg>`;
  const ICON_MD_CHEV = `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg>`;
  const ICON_TASK_BOX_DONE = `<svg class="md-task-svg" viewBox="0 0 16 16" aria-hidden="true"><rect x="1.5" y="1.5" width="13" height="13" rx="4" fill="currentColor"/><path d="M4.6 8.2 6.9 10.5 11.4 5.6" fill="none" stroke="var(--md-task-chk, var(--bg))" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
  const ICON_TASK_BOX_TODO = `<svg class="md-task-svg" viewBox="0 0 16 16" aria-hidden="true"><rect x="1.5" y="1.5" width="13" height="13" rx="4" fill="none" stroke="currentColor" stroke-width="1.4"/></svg>`;
  const CALLOUT_META = {
    NOTE: { cls: "is-note", get label() { return tx("md.callout.NOTE", "说明"); }, icon: `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/></svg>` },
    TIP: { cls: "is-tip", get label() { return tx("md.callout.TIP", "提示"); }, icon: `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 18h6M10 22h4M12 2a7 7 0 0 0-4 12.7c.6.5 1 1.2 1 2h6c0-.8.4-1.5 1-2A7 7 0 0 0 12 2Z"/></svg>` },
    IMPORTANT: { cls: "is-important", get label() { return tx("md.callout.IMPORTANT", "重要"); }, icon: `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/><path d="M12 7.5v4M12 14.5h.01"/></svg>` },
    WARNING: { cls: "is-warn", get label() { return tx("md.callout.WARNING", "注意"); }, icon: `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4 3 20h18L12 4Z"/><path d="M12 10v4.5M12 17.5h.01"/></svg>` },
    CAUTION: { cls: "is-caution", get label() { return tx("md.callout.CAUTION", "风险"); }, icon: `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M7.86 2h8.28L22 7.86v8.28L16.14 22H7.86L2 16.14V7.86L7.86 2Z"/><path d="M12 8v5M12 16.5h.01"/></svg>` },
  };
  const TABLE_NUM_RE = /^(?:[<>≤≥~≈±+\-−$€£¥]?\s*)?\d[\d,]*(?:\.\d+)?(?:\s*(?:%|ms|us|µs|ns|s|min|h|B|KB|MB|GB|TB|KiB|MiB|GiB|px|fps|FPS|x|×|\/s|次|行|列|条|个|张|天|小时|分钟|秒))?(?:\s*[–\-~→]\s*[+-]?\d[\d,]*(?:\.\d+)?(?:\s*(?:%|ms|s|KB|MB|GB|px|x|×))?)?$/;
  function isNumericTableCell(raw) {
    const clean = unesc(String(raw || "")).replace(/\*\*|__|~~|`|[*_]/g, "").trim();
    return !!clean && TABLE_NUM_RE.test(clean);
  }
  function splitHighlightedLines(html, keepLines) {
    let lineCount = 0;
    const openTags = [];
    for (let i = 0; i < html.length; ) {
      const ch = html[i];
      if (ch === "<") {
        const end = html.indexOf(">", i);
        if (end < 0) break;
        const tag = html.slice(i, end + 1);
        if (tag.startsWith("</")) openTags.pop();
        else if (!tag.endsWith("/>")) openTags.push(tag);
        i = end + 1;
        continue;
      }
      if (ch === "\n") {
        lineCount++;
        if (lineCount === keepLines) {
          const closeAll = openTags.length ? "</span>".repeat(openTags.length) : "";
          const reopenAll = openTags.join("");
          return { head: html.slice(0, i) + closeAll, tail: reopenAll + html.slice(i + 1) };
        }
      }
      i++;
    }
    return { head: html, tail: "" };
  }
  function renderCodeBlock(info, raw, opts = null) {
    const streamingOpen = !!opts?.streamingOpen;
    const infoTrim = String(info || "").trim();
    const infoParts = infoTrim ? infoTrim.split(/\s+/) : [];
    const lang = detectCodeLang(infoTrim, false);
    const rawTag = infoParts[0] ? infoParts[0].replace(/^language-/i, "").slice(0, 24) : "";
    const langLabel = lang ? lang.label : rawTag;
    const rawLines = raw.split("\n");
    const totalLines = rawLines.length;
    const isDiff = !streamingOpen && lang?.id === "diff";
    const collapsible = !streamingOpen && totalLines > CODE_FOLD_THRESHOLD;
    const remain = collapsible ? totalLines - CODE_FOLD_HEAD : 0;
    const hiddenAttr = SUPPORTS_UNTIL_FOUND ? 'hidden="until-found"' : 'hidden=""';
    let addCount = 0, delCount = 0;
    let bodyCodeHtml = "";
    if (streamingOpen) {
      bodyCodeHtml = esc(raw);
    } else if (isDiff) {
      const spans = rawLines.map((ln) => {
        if (/^@@/.test(ln)) return `<span class="diff-line is-hunk">${esc(ln)}</span>`;
        if (/^(?:diff |index |--- |\+\+\+ )/.test(ln)) return `<span class="diff-line is-meta">${esc(ln)}</span>`;
        if (ln.startsWith("+")) {
          addCount++;
          return `<span class="diff-line is-add has-sig"><span class="diff-sig">+</span>${esc(ln.slice(1))}</span>`;
        }
        if (ln.startsWith("-")) {
          delCount++;
          return `<span class="diff-line is-del has-sig"><span class="diff-sig">-</span>${esc(ln.slice(1))}</span>`;
        }
        if (ln.startsWith(" ")) return `<span class="diff-line has-sig"><span class="diff-sig"> </span>${esc(ln.slice(1))}</span>`;
        return `<span class="diff-line">${esc(ln)}</span>`;
      });
      bodyCodeHtml = collapsible
        ? `<span class="code-head-part">${spans.slice(0, CODE_FOLD_HEAD).join("")}</span><span class="code-tail" ${hiddenAttr}>${spans.slice(CODE_FOLD_HEAD).join("")}</span>`
        : spans.join("");
    } else {
      const hl = lang ? highlightCode(raw, lang.id) : esc(raw);
      if (collapsible) {
        const { head, tail } = splitHighlightedLines(hl, CODE_FOLD_HEAD);
        bodyCodeHtml = `<span class="code-head-part">${head}</span><span class="code-tail" ${hiddenAttr}>${tail}</span>`;
      } else {
        bodyCodeHtml = hl;
      }
    }
    const diffStatHtml = isDiff && (addCount > 0 || delCount > 0)
      ? `<span class="md-diff-stat" role="img" aria-label="${esc(tx("md.diffAria", "新增 {add} 行，删除 {del} 行", { add: addCount, del: delCount }))}">${addCount > 0 ? `<span class="add">+${addCount}</span>` : ""}${delCount > 0 ? `<span class="del">−${delCount}</span>` : ""}</span>`
      : "";
    const cornerTagInner = isDiff
      ? (diffStatHtml || `<span class="md-code-lang">Diff</span>`)
      : (langLabel ? `<span class="md-code-lang">${esc(langLabel)}</span>` : "");
    const barTagHtml = cornerTagInner ? `${cornerTagInner}<span class="md-code-sep" aria-hidden="true"></span>` : "";
    const codeBarHtml = `<div class="md-code-bar">${barTagHtml}<button type="button" class="mini-btn md-copy-btn" data-copy-code aria-label="${esc(tx("md.copyCodeAria", "复制代码"))}">${ICON_MD_COPY}<span class="md-copy-lbl">${esc(tx("common.copy", "复制"))}</span></button></div>`;
    const foldBtnHtml = collapsible
      ? `<button type="button" class="md-code-fold-btn" data-code-fold aria-expanded="false">${ICON_MD_CHEV}<span data-fold-label>${esc(tx("md.expandCode", "展开剩余 {n} 行", { n: remain }))}</span></button>`
      : "";
    const openFenceAttr = streamingOpen ? ' data-stream-open-fence="1"' : "";
    return `<div class="md-code${isDiff ? " is-diff" : ""}${cornerTagInner ? " has-tag" : ""}${collapsible ? " is-collapsed" : ""}" data-code-block${openFenceAttr}${collapsible ? ` data-foldable="1" data-total-lines="${totalLines}" data-head-lines="${CODE_FOLD_HEAD}"` : ""}>` +
      `<div class="md-code-surface">${codeBarHtml}<div class="md-code-body"><pre><code${lang ? ` data-lang="${lang.id}"` : ""}>${bodyCodeHtml}</code></pre></div>${foldBtnHtml}</div></div>`;
  }
  function mdLocalImage(path, reader) {
    // Exact reads cannot share a path-keyed thumbnail with another machine.
    const thumbKey = reader ? JSON.stringify([reader.machine, path]) : path;
    const attrs = `data-img="${esc(thumbKey)}"` + (reader ? ` data-output-path="${esc(path)}" data-output-machine="${esc(reader.machine)}"` : "");
    return { thumbKey, attrs };
  }
  function renderMdGallery(rawItems, reader) {
    if (!rawItems?.length) return "";
    const seen = new Set();
    const list = [];
    for (const it of rawItems) {
      const key = it.path ? "p:" + it.path : (it.url ? "u:" + it.url : "");
      if (!key || seen.has(key)) continue;
      seen.add(key);
      list.push(it.path ? { ...it, ...mdLocalImage(it.path, reader) } : it);
    }
    const n = list.length;
    if (!n) return "";
    const sizeCls = n === 1 ? "is-1" : n === 2 ? "is-2" : n === 3 ? "is-3" : n === 4 ? "is-4" : "is-many";
    const visible = list.slice(0, 6);
    const overflow = n - visible.length;
    const renderMdTile = (it, idx, aspect) => {
      const moreHtml = idx === 5 && overflow > 0 ? `<span class="gal-more" aria-hidden="true">+${overflow}</span>` : "";
      const capText = String(it.alt || "").trim();
      const capHtml = capText ? `<span class="gal-cap">${esc(capText)}</span>` : "";
      const clampedCls = n > 1 && aspect?.clamped ? " is-clamped" : "";
      const pendAttr = n > 1 && aspect && !aspect.known ? ' data-ar-pending="1"' : "";
      const multiStyle = n > 1 && aspect ? ` style="--tile-ar:${Number(aspect.ar.toFixed(6))}"` : "";
      if (it.path) {
        const ea = esc(capText);
        const aria = esc(capText ? tx("file.viewImgColon", "查看大图：{cap}", { cap: capText }) : tx("file.viewImgTip", "查看大图 {name}", { name: it.path.split("/").pop() || tx("lb.image", "图片") }));
        const arStyle = n === 1 ? thumbSingleArAttr(it.thumbKey) : multiStyle;
        return `<button type="button" class="gal-tile thumb md-thumb${clampedCls}" ${it.attrs} data-img-alt="${ea}" aria-label="${aria}"${pendAttr}${arStyle}><img alt="${ea}" decoding="async" draggable="false"${thumbImgAttrs(it.thumbKey, "md-img")}>${capHtml}${moreHtml}</button>`;
      }
      const eu = esc(it.url), ea = esc(capText);
      const loadCls = decodedThumbs.has(it.url) ? "" : " is-img-loading";
      const aria = esc(capText ? tx("file.viewImgColon", "查看大图：{cap}", { cap: capText }) : tx("file.viewImg", "查看大图"));
      const arStyle = n === 1 ? thumbSingleArAttr(it.url) : multiStyle;
      const dim = thumbDims.get(it.url);
      const dimAttr = dim ? ` width="${dim.w}" height="${dim.h}"` : "";
      return `<button type="button" class="gal-tile md-img-btn${clampedCls}" data-img-url="${eu}" data-img-alt="${ea}" aria-label="${aria}"${pendAttr}${arStyle}><img class="md-img${loadCls}" src="${eu}" alt="${ea}" loading="lazy" decoding="async" draggable="false"${dimAttr}>${capHtml}${moreHtml}</button>`;
    };
    const hiddenHtml = overflow > 0
      ? list.slice(6).map((it) => it.path
        ? `<span class="gal-hidden-item" hidden ${it.attrs} data-img-alt="${esc(it.alt || "")}"></span>`
        : `<span class="gal-hidden-item" hidden data-img-url="${esc(it.url)}" data-img-alt="${esc(it.alt || "")}"></span>`
      ).join("")
      : "";
    if (n === 1) {
      return `<div class="md-gallery ${sizeCls}" data-count="1" role="group" aria-label="${esc(tx("md.galleryAria", "图片画廊（{n} 张）", { n: 1 }))}">${renderMdTile(visible[0], 0, null)}</div>`;
    }
    const { html: rowsHtml, layoutSig, width } = buildJustifiedRowsHtml(visible, renderMdTile, "md", "div");
    return `<div class="md-gallery ${sizeCls}" data-count="${n}" data-justified="1" data-gal-kind="md" data-gal-w="${width}" data-gal-layout="${esc(layoutSig)}" role="group" aria-label="${esc(tx("md.galleryAria", "图片画廊（{n} 张）", { n }))}">${rowsHtml}${hiddenHtml}</div>`;
  }
  const MD_MEDIA_LINK = /\[([^\]\n]*)\]\((?:(https?:\/\/(?:[^()\s"]|\([^()\s"]*\))+)|(&lt;(?:(?!&gt;)[^\n])+&gt;|(?:[^()\s]|\([^()\s]*\))+))(?:\s+(?:&quot;(?:(?!&quot;)[^\n])*&quot;|&#39;(?:(?!&#39;)[^\n])*&#39;))?\)/;
  const MD_IMG_TOKEN_RE = new RegExp("!" + MD_MEDIA_LINK.source, "g");
  const MD_OUTPUT_LINE = new RegExp("^" + MD_MEDIA_LINK.source + "$");
  function parseReplyOutputLine(line, basePath) {
    const m = MD_OUTPUT_LINE.exec(line.trim());
    if (!m?.[3] || /[?#]/.test(unesc(m[3]))) return null;
    const parsed = parseLocalLinkTarget(unesc(m[3]), { allowRelative: !!basePath });
    if (!parsed || parsed.line || parsed.path.startsWith("//")) return null;
    const path = normalizeLocalPath(parsed.path, basePath);
    return path && (IMG_EXT.test(path) || HTML_EXT.test(path)) ? { path, alt: unesc(m[1]) } : null;
  }
  function renderReplyOutput({ path, alt }, { machine, at }) {
    const html = HTML_EXT.test(path), label = stripThreadMarkdownLine(alt) || baseFileName(path);
    const hash = richVisualHash(JSON.stringify([machine, path, at, label]));
    const href = esc(replyOutputHref(path, machine));
    const open = esc(html ? tx("file.snapOpenDrawer", "在抽屉打开") : tx("file.viewImg", "查看大图"));
    const newWin = esc(tx("file.snapOpenNewWin", "在新窗口打开"));
    const loading = esc(tx("file.snapLoading", "加载预览中…"));
    const stage = html
      ? `<div class="rv-html-stage" data-rv-stage><div class="rv-html-skeleton" aria-hidden="true"><span>${loading}</span></div></div>`
      : `<button type="button" class="reply-output-image" data-output-open aria-label="${open}">${loading}</button>`;
    return `<section class="rv-card reply-output${html ? " rv-html-card" : ""} is-pending" data-rv-kind="${html ? "html-file" : "image-file"}" data-rv-hash="${hash}" data-rv-path="${esc(path)}" data-output-path="${esc(path)}" data-output-machine="${esc(machine)}" data-output-at="${at}" aria-label="${esc(label)}">${stage}`
      + `<div class="reply-output-foot"><a class="reply-output-name" href="${href}" data-output-open title="${esc(path)}">${esc(label)}</a>`
      + (html ? `<button type="button" class="reply-output-note" data-html-note>${esc(tx("hn.note", "标注"))}</button>` : "")
      + `<a class="rv-ico" href="${href}" target="_blank" rel="noopener noreferrer" title="${newWin}" aria-label="${newWin}">${ICON_RV_NEWWIN}</a></div></section>`;
  }
  function parseImageOnlyLine(escapedLine, basePath = "") {
    const trimmed = String(escapedLine || "").trim();
    if (!trimmed || !trimmed.includes("![")) return null;
    MD_IMG_TOKEN_RE.lastIndex = 0;
    const items = [];
    let pos = 0, m;
    while ((m = MD_IMG_TOKEN_RE.exec(trimmed)) !== null) {
      if (trimmed.slice(pos, m.index).trim()) return null;
      const alt = unesc(m[1] || "");
      if (m[2]) {
        items.push({ url: unesc(m[2]), alt });
      } else if (m[3]) {
        const parsed = parseLocalLinkTarget(unesc(m[3]), { allowRelative: !!basePath });
        if (!parsed) return null;
        const resolved = parsed.isAbs ? normalizeLocalPath(parsed.path, "") : normalizeLocalPath(parsed.path, basePath);
        if (!resolved || !IMG_EXT.test(resolved)) return null;
        items.push({ path: resolved, alt });
      }
      pos = MD_IMG_TOKEN_RE.lastIndex;
    }
    if (!items.length || trimmed.slice(pos).trim()) return null;
    return items;
  }
  const DETAILS_OPEN_ATTR = `(?:\\s+open(?:\\s*=\\s*(?:&quot;(?:open)?&quot;|&#39;(?:open)?&#39;|open)?)?)?`;
  const DETAILS_OPEN_RE = new RegExp(`^\\s*&lt;details(${DETAILS_OPEN_ATTR})\\s*&gt;(?:\\s*&lt;summary&gt;([\\s\\S]*?)&lt;\\/summary&gt;(?:\\s*(.*))?)?\\s*$`, "i");
  const DETAILS_CLOSE_RE = /^\s*&lt;\/details&gt;\s*$/i;
  const SUMMARY_LINE_RE = /^\s*&lt;summary&gt;([\s\S]*?)&lt;\/summary&gt;\s*$/i;
  const DETAILS_INLINE_RE = new RegExp(`^\\s*&lt;details(${DETAILS_OPEN_ATTR})\\s*&gt;\\s*(?:&lt;summary&gt;([\\s\\S]*?)&lt;\\/summary&gt;)?\\s*([\\s\\S]*?)&lt;\\/details&gt;\\s*$`, "i");
  const MD_KBD_RE = /&lt;kbd&gt;((?:(?!&lt;(?:\/?kbd\b|[a-z/!]))[^\n]){1,64})&lt;\/kbd&gt;/gi;
  const MD_BR_RE = /&lt;br[ \t]*(?:\/[ \t]*)?&gt;/gi;
  const MD_MARK_RE = /(?<![A-Za-z0-9_=])==(?![=\s])([^\n]*?(?<![=\s]))==(?![A-Za-z0-9_=])/g;
  const MD_STATUS_RE = /(?<!!)\[!(ok|warn|danger|info):([^\[\]\n\u0000\u0001]{1,160})\]([：:、，,。.;；）)！？!?】》」』”’—]*)/gi;
  const PURE_STATUS_HTML_RE = /^<span class="md-status is-(?:ok|warn|danger|info)">[^<]+<\/span>$/;
  function mdRender(src, opts = null) {
    const reader = opts?.fileOnly ? opts : null;
    const fileSource = reader || opts?.output;
    const blocks = [];
    const mdImgPaths = new Set();
    const rawSrc = String(src || "");
    const basePath = opts && typeof opts.basePath === "string" ? opts.basePath.trim() : "";
    const applyInlineStyle = (t) => t
      .replace(MD_BR_RE, "<br>")
      .replace(MD_MARK_RE, '<mark class="md-mark">$1</mark>')
      .replace(/\*\*\*([^*\n]+?)\*\*\*/g, "<strong><em>$1</em></strong>")
      .replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>")
      .replace(/~~(?=\S)([^~\n]*?\S)~~/g, "<del>$1</del>")
      .replace(/(?<!\*)\*(?!\s|\*)([^*\n]+?)(?<!\s)\*(?!\*)/g, "<em>$1</em>")
      .replace(/(?<![A-Za-z0-9_\/])_(?!\s|_)([^_\n]+?)(?<!\s)_(?![A-Za-z0-9_\/])/g, "<em>$1</em>");
    const inline = (s) => {
      const stash = [];
      const keep = (h) => `\u0001${stash.push(h) - 1}\u0001`;
      let scanned = "";
      for (let i = 0; i < s.length; ) {
        const ch = s[i];
        if (ch === "`") {
          let ticks = 1;
          while (s[i + ticks] === "`") ticks++;
          let close = -1;
          for (let j = i + ticks; j < s.length; j++) {
            if (s[j] !== "`") continue;
            let n = 1;
            while (s[j + n] === "`") n++;
            if (n === ticks) { close = j; break; }
            j += n - 1;
          }
          if (close > i + ticks) {
            let c = s.slice(i + ticks, close);
            if (c.length >= 2 && c[0] === " " && c[c.length - 1] === " " && /[^ ]/.test(c)) {
              c = c.slice(1, -1);
            }
            const raw = unesc(c).trim();
            const prevOpenBr = s.lastIndexOf("[", i - 1);
            const prevCloseBr = s.lastIndexOf("]", i - 1);
            const nextCloseBr = s.indexOf("]", close + ticks);
            const insideMdLink = prevOpenBr > prevCloseBr && nextCloseBr >= close + ticks && s[nextCloseBr + 1] === "(";
            if (insideMdLink) {
              scanned += keep(`<code>${c}</code>`);
              i = close + ticks;
              continue;
            }
            const timerLead = TIMER_REF_ID_RE.test(raw) && scanned.match(TIMER_REF_LEAD_RE);
            if (timerLead) {
              scanned = scanned.slice(0, timerLead.index) + keep(renderTimerRefPill(timerLead[1], raw));
              i = close + ticks;
              continue;
            }
            const fref = parseFileLineRef(raw, basePath);
            if (fref) {
              scanned += keep(renderFileLinePill(fref, reader));
            } else {
              const parsedCodePath = parseInlineCodePath(raw, basePath);
              const cleanP = typeof parsedCodePath === "string" ? parsedCodePath : (parsedCodePath?.path || "");
              const rawRelP = typeof parsedCodePath === "object" && parsedCodePath ? (parsedCodePath.rawPath || "") : "";
              if (cleanP) {
                const rawAttr = rawRelP && rawRelP !== cleanP ? ` data-raw-path="${esc(rawRelP)}"` : "";
                scanned += keep(renderInlineFilePathLink(cleanP, c, true, rawAttr, rawRelP, fileSource));
              } else if (isPureHttpUrl(raw)) {
                const eu = esc(raw);
                scanned += keep(`<a class="url has-code-link" href="${eu}" target="_blank" rel="noopener noreferrer" title="${eu}"><code class="code-link">${c}</code></a>`);
              } else {
                scanned += keep(`<code>${c}</code>`);
              }
            }
            i = close + ticks;
            continue;
          }
          scanned += s.slice(i, i + ticks);
          i += ticks;
          continue;
        }
        if (ch === "\\" && i + 1 < s.length) {
          const next = s[i + 1];
          if (next === "[" && !(i > 0 && /[A-Za-z0-9_]/.test(s[i - 1]))) {
            const close = findLatexClose(s, i + 2, "]");
            if (close > i + 2 && s[close + 2] !== "(") {
              const raw = unesc(s.slice(i + 2, close));
              if (looksLikeLatexMath(raw)) {
                scanned += keep(renderMath(raw, true, true));
                i = close + 2;
                continue;
              }
            }
          }
          if (next === "(" && !(i > 0 && s[i - 1] === "]")) {
            const close = findLatexClose(s, i + 2, ")");
            if (close > i + 2) {
              const raw = unesc(s.slice(i + 2, close));
              if (looksLikeLatexMath(raw)) {
                scanned += keep(renderMath(raw, false));
                i = close + 2;
                continue;
              }
            }
          }
          const rest = s.slice(i + 1);
          const ent = rest.match(CM_ESC_ENTITY_RE);
          if (ent) {
            scanned += keep(ent[0]);
            i += 1 + ent[0].length;
            continue;
          }
          if (CM_ESC_PUNCT_RE.test(next)) {
            scanned += keep(next);
            i += 2;
            continue;
          }
        }
        if (ch === "$") {
          if (s[i + 1] === "$") {
            const close = findDoubleDollarClose(s, i + 2);
            if (close > i + 2) {
              const raw = unesc(s.slice(i + 2, close));
              if (raw.trim()) {
                scanned += keep(renderMath(raw, true, true));
                i = close + 2;
                continue;
              }
            }
            scanned += "$$";
            i += 2;
            continue;
          }
          if (!(i > 0 && /[A-Za-z0-9_]/.test(s[i - 1])) && i + 1 < s.length && !/\s/.test(s[i + 1])) {
            const close = findDollarClose(s, i + 1);
            if (close > i + 1) {
              const raw = unesc(s.slice(i + 1, close));
              const looksLikeCurrencyProse = !raw.includes("\\") && /^\d[\d,]*(?:\.\d+)?\s+[A-Za-z\u4e00-\u9fff]{2,}/.test(raw);
              if (!looksLikeCurrencyProse) {
                scanned += keep(renderMath(raw, false));
                i = close + 1;
                continue;
              }
            }
          }
        }
        scanned += ch;
        i++;
      }
      let r = scanned
        .replace(MD_KBD_RE, (m, inner) => {
          const t = String(inner || "").trim();
          if (!t || t.includes("\u0001")) return m;
          return keep(`<kbd class="md-kbd">${t}</kbd>`);
        })
        .replace(/!\[([^\]\n]*)\]\((https?:\/\/(?:[^()\s"]|\([^()\s"]*\))+)\)/g, (_, alt, u) => {
          const rawU = unesc(u), eu = esc(rawU);
          const loadCls = decodedThumbs.has(rawU) ? "" : " is-img-loading";
          const dim = thumbDims.get(rawU);
          const dimAttr = dim ? ` width="${dim.w}" height="${dim.h}"` : "";
          return keep(`<button type="button" class="md-img-btn" data-img-url="${eu}" data-img-alt="${alt}" aria-label="${alt || esc(tx("file.viewImg", "查看大图"))}"${thumbSingleArAttr(rawU)}><img class="md-img${loadCls}" src="${eu}" alt="${alt}" loading="lazy" decoding="async" draggable="false"${dimAttr}></button>`);
        })
        .replace(/!\[([^\]\n]*)\]\((&lt;(?:(?!&gt;)[^\n])+&gt;|(?:[^()\s]|\([^()\s]*\))+)(?:\s+(?:&quot;(?:(?!&quot;)[^\n])*&quot;|&#39;(?:(?!&#39;)[^\n])*&#39;))?\)/g, (full, alt, rawTargetEsc) => {
          const parsed = parseLocalLinkTarget(unesc(rawTargetEsc), { allowRelative: !!basePath });
          if (!parsed) return full;
          const resolved = parsed.isAbs ? normalizeLocalPath(parsed.path, "") : normalizeLocalPath(parsed.path, basePath);
          if (!resolved) return full;
          const ep = esc(resolved);
          const rawAttr = !parsed.isAbs ? ` data-raw-path="${esc(parsed.path)}"` : "";
          if (!IMG_EXT.test(resolved)) {
            const output = parsed.line ? reader : fileSource;
            return keep(alt ? `<a ${fileLinkAttrs(resolved, ep, ep, "", output)}${rawAttr}>${alt}</a>` : renderInlineFilePathLink(resolved, ep, false, rawAttr, !parsed.isAbs ? parsed.path : "", output));
          }
          const { thumbKey, attrs } = mdLocalImage(resolved, reader);
          mdImgPaths.add(thumbKey);
          return keep(`<button type="button" class="thumb md-thumb" ${attrs} data-img-alt="${alt}" aria-label="${alt || esc(tx("file.viewImgTip", "查看大图 {name}", { name: resolved.split("/").pop() || tx("lb.image", "图片") }))}"${thumbSingleArAttr(thumbKey)}><img alt="${alt}" decoding="async" draggable="false"${thumbImgAttrs(thumbKey, "md-img")}></button>`);
        })
        .replace(MD_STATUS_RE, (m, rawTier, innerEsc, tail) => {
          const rawLabel = unesc(innerEsc).trim();
          if (!rawLabel || rawLabel.length > 48) return m;
          const b = `<span class="md-status is-${rawTier.toLowerCase()}">${esc(rawLabel)}</span>`;
          return keep(tail ? `<span class="md-nw">${b}${tail}</span>` : b);
        })
        .replace(/\[([^\]\n]+)\]\((https?:\/\/(?:[^()\s"]|\([^()\s"]*\))+)\)/g, (_, l, u) => {
          const rawU = unesc(u);
          if (unesc(l).trim() === rawU.trim()) {
            const ent = parseGitEntityUrl(rawU);
            if (ent) return keep(renderGitEntityPill(rawU, ent));
          }
          return keep(`<a href="${u}" target="_blank" rel="noopener noreferrer">${applyInlineStyle(l)}</a>`);
        })
        .replace(/(?<!!)\[([^\]\n]{1,64})\]\(#(e\d+)\)/g, (full, labelEsc, eid) => {
          if (labelEsc.includes("\u0001")) return full;
          const labelRaw = unesc(labelEsc).trim();
          if (!labelRaw || labelRaw.length > 40) return full;
          return keep(renderInlineCitePill(labelRaw, eid));
        })
        .replace(/(?<!!)\[([^\]\n]+)\]\((#[swm]\d{1,15}|#\/s\/[^()\s]+)\)/g, (full, labelEsc, target) => {
          const labelRaw = unesc(labelEsc).trim();
          if (!labelRaw || labelRaw.length > 80 || labelEsc.includes("\u0001") || !isRefTarget(target)) return full;
          return keep(renderRefPill(labelRaw, target));
        })
        .replace(/\[([^\]\n]+)\]\((&lt;(?:(?!&gt;)[^\n])+&gt;|(?:[^()\s]|\([^()\s]*\))+)(?:\s+(?:&quot;(?:(?!&quot;)[^\n])*&quot;|&#39;(?:(?!&#39;)[^\n])*&#39;))?\)/g, (full, label, rawTargetEsc) => {
          const parsed = parseLocalLinkTarget(unesc(rawTargetEsc), { allowRelative: !!basePath });
          if (!parsed) return full;
          const resolved = parsed.isAbs ? normalizeLocalPath(parsed.path, "") : normalizeLocalPath(parsed.path, basePath);
          if (!resolved) return full;
          const ep = esc(resolved);
          const rawAttr = !parsed.isAbs ? ` data-raw-path="${esc(parsed.path)}"` : "";
          const lineAttr = parsed.line ? ` data-line="${esc(parsed.line)}"` : "";
          const output = parsed.line ? reader : fileSource;
          if (parsed.isAbs && !parsed.line && unesc(label).trim() === resolved) {
            return keep(renderInlineFilePathLink(resolved, ep, false, rawAttr, "", output));
          }
          return keep(`<a ${fileLinkAttrs(resolved, ep, ep, "", output)}${rawAttr}${lineAttr}>${applyInlineStyle(label)}</a>`);
        })
        .replace(MD_BR_RE, () => keep("<br>"))
        .replace(URL_RE, (m) => {
          const hit = linkifyUrlMatch(m);
          return hit ? keep(hit.anchor) + hit.suffix : m;
        })
        .replace(FILE_LINE_RE, (m) => {
          const fref = parseFileLineRef(unesc(m), basePath);
          return fref ? keep(renderFileLinePill(fref, reader)) : m;
        })
        .replace(FILE_RE, (full, pre, p) => {
          const rawP = unesc(p);
          if (isNonLinkLocalPath(rawP)) return full;
          return `${pre}${keep(renderInlineFilePathLink(rawP, p, false, "", "", fileSource))}`;
        })
        .replace(TIMER_REF_BARE_RE, (full, lead, id) => TIMER_REF_ID_RE.test(id) ? keep(renderTimerRefPill(lead, id)) : full);
      if (basePath) {
        r = r.replace(REL_FILE_RE, (full, pre, rawP) => {
          const parsed = parseLocalLinkTarget(unesc(rawP), { allowRelative: true });
          if (!parsed || parsed.isAbs) return full;
          const resolved = normalizeLocalPath(parsed.path, basePath);
          if (!resolved) return full;
          const ep = esc(resolved);
          const lineAttr = parsed.line ? ` data-line="${esc(parsed.line)}"` : "";
          return `${pre}${keep(`<a ${fileLinkAttrs(resolved, ep, ep, "", parsed.line ? reader : fileSource)} data-raw-path="${esc(parsed.path)}"${lineAttr}>${rawP}</a>`)}`;
        });
      }
      r = applyInlineStyle(r);
      while (r.includes("\u0001")) r = r.replace(/\u0001(\d+)\u0001/g, (_, n) => stash[+n]);
      return r;
    };
    let text = extractFencedBlocks(rawSrc.replace(/\r\n?/g, "\n").replace(/[\u0000\u0001]/g, ""), blocks, inline, opts);
    text = extractMathBlocks(text, blocks);
    text = esc(text);
    const cells = (row) => row.trim().replace(/^\|/, "").replace(/\|$/, "").split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|"));
    const isSep = (row) => /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/.test(row) && row.includes("-");
    const renderQuoteBlock = (qLines, depth = 0) => {
      const first = (qLines[0] || "").trim();
      const cm = first.match(/^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:\s+(.*))?$/i);
      const groupParas = (arr) => {
        const ps = [];
        let cur = [];
        for (const ql of arr) {
          if (!ql.trim()) { if (cur.length) { ps.push(cur); cur = []; } }
          else cur.push(ql);
        }
        if (cur.length) ps.push(cur);
        return ps.map((p) => `<p>${p.map(inline).join("<br>")}</p>`).join("");
      };
      if (cm) {
        const kind = cm[1].toUpperCase();
        const meta = CALLOUT_META[kind] || CALLOUT_META.NOTE;
        const extra = (cm[2] || "").trim();
        const headHtml = extra ? `${meta.label} · ${inline(extra)}` : meta.label;
        const bodyLines = qLines.slice(1);
        const bodyHtml = bodyLines.length
          ? (depth < 3 ? parseBlockLines(bodyLines, depth + 1) : groupParas(bodyLines))
          : "";
        return `<div class="md-callout ${meta.cls}" data-callout="${kind.toLowerCase()}" role="note"><div class="md-callout-head">${meta.icon}<span>${headHtml}</span></div>${bodyHtml ? `<div class="md-callout-body">${bodyHtml}</div>` : ""}</div>`;
      }
      const inner = depth < 3 ? parseBlockLines(qLines, depth + 1) : groupParas(qLines);
      if (!qLines.some((l) => l.trim())) return `<blockquote>${inner}</blockquote>`;
      // qLines are already HTML-escaped (quotes included) and never hold \u0000 block placeholders, so they are attribute-safe.
      return `<blockquote data-quote-src="${qLines.join("\n")}"><button type="button" class="mini-btn md-quote-copy" data-copy-quote aria-label="${esc(tx("md.copyQuoteAria", "复制引用"))}">${ICON_MD_COPY}<span class="md-copy-lbl">${esc(tx("common.copy", "复制"))}</span></button>${inner}</blockquote>`;
    };
    const parseBlockLines = (lines, depth = 0, trailingImgs = null) => {
      const out = [];
      const MAX_LIST_DEPTH = 4;
      let list = null, para = [], galleryBuf = [];
      const formatInlineRun = (arr) => arr.map((ln, idx) => {
        if (idx < arr.length - 1) {
          let s = ln.replace(/[ \t]+$/, "");
          let bs = 0;
          while (bs < s.length && s[s.length - 1 - bs] === "\\") bs++;
          if (bs % 2 === 1) s = s.slice(0, -1);
          return inline(s);
        }
        return inline(ln);
      }).join("<br>");
      const measureLineIndent = (ln) => measureMdIndent((ln.match(/^[ \t]*/) || [""])[0]);
      const matchTaskItem = (ln) => ln.match(/^([ \t]*)[-*+•]\s+\[([ xX])\]\s+(.*)$/);
      const matchListItem = (ln) => {
        const um = ln.match(/^([ \t]*)([-*•])([ \t]+)(.*)$/);
        if (um) {
          const indent = measureMdIndent(um[1]);
          const ci = listItemContentIndent(ln);
          return { tag: "ul", indent, contentIndent: ci > indent ? ci : indent + 2, start: 1, text: um[4] };
        }
        const om = ln.match(/^([ \t]*)(\d+)[.)]([ \t]+)(.*)$/);
        if (om) {
          const indent = measureMdIndent(om[1]);
          const ci = listItemContentIndent(ln);
          return { tag: "ol", indent, contentIndent: ci > indent ? ci : indent + 3, start: parseInt(om[2], 10) || 1, text: om[4] };
        }
        return null;
      };
      const matchPlaceholder = (ln) => ln.match(/^([ \t]*)(\u0000\d+\u0000)[ \t]*$/);
      const nextNonBlankIndex = (fromIdx) => {
        for (let k = fromIdx; k < lines.length; k++) {
          if (lines[k].trim()) return k;
        }
        return -1;
      };
      const renderTaskList = (items) =>
        `<ul class="md-task-list">${items.map((it) => `<li class="md-task-item${it.done ? " is-done" : ""}"${it.depth ? ` data-depth="${it.depth}"` : ""}><span class="md-task-box" role="img" aria-label="${esc(it.done ? tx("md.taskDone", "已完成") : tx("md.taskTodo", "未完成"))}">${it.done ? ICON_TASK_BOX_DONE : ICON_TASK_BOX_TODO}</span><span class="md-task-text">${inline(it.text)}</span></li>`).join("")}</ul>`;
      const renderListFrame = (frame) => {
        const startAttr = frame.tag === "ol" && frame.start > 1
          ? ` start="${frame.start}" style="--ol-start:${frame.start - 1}"`
          : "";
        const body = frame.items.map((it) => {
          const blocksArr = it.blocks || [];
          const hasParaAfterLead = blocksArr.length > 1 && blocksArr[0].type === "inline" && blocksArr[1].type === "para";
          let inner = "";
          for (let bi = 0; bi < blocksArr.length; bi++) {
            const b = blocksArr[bi];
            if (b.type === "inline") {
              const html = formatInlineRun(b.lines);
              inner += hasParaAfterLead ? `<p>${html}</p>` : html;
            } else if (b.type === "para") {
              inner += `<p>${formatInlineRun(b.lines)}</p>`;
            } else if (b.type === "list") {
              inner += renderListFrame(b.frame);
            } else if (b.type === "task") {
              inner += renderTaskList(b.items);
            } else if (b.type === "raw" || b.type === "html") {
              inner += b.html;
            }
          }
          return `<li>${inner}</li>`;
        }).join("");
        return `<${frame.tag}${startAttr}>${body}</${frame.tag}>`;
      };
      const makeListItem = (text, contentIndent) => ({
        contentIndent,
        blocks: text.trim() ? [{ type: "inline", lines: [text] }] : [],
      });
      const makeListFrame = (tag, indent, start, firstText, contentIndent) => ({
        tag,
        indent,
        start,
        hasAttachedZeroBlock: false,
        items: [makeListItem(firstText, contentIndent)],
      });
      const frameContThreshold = (frame) => {
        const active = frame.items[frame.items.length - 1];
        const ci = active ? active.contentIndent : frame.indent + 2;
        return Math.min(ci, frame.indent + 2);
      };
      const canLazyContinueItem = (it) => {
        if (!it || !it.blocks.length) return false;
        const last = it.blocks[it.blocks.length - 1];
        return last.type === "inline" || last.type === "para";
      };
      const findContOwner = (lineIndent, allowLazyOnTop) => {
        if (!list || list.kind !== "tree" || lineIndent < 2) return -1;
        const topIdx = list.stack.length - 1;
        const top = list.stack[topIdx];
        const topItem = top.items[top.items.length - 1];
        if (lineIndent >= frameContThreshold(top)) return topIdx;
        if (allowLazyOnTop && !list.pendingBlank && lineIndent > top.indent && canLazyContinueItem(topItem)) {
          return topIdx;
        }
        for (let idx = topIdx - 1; idx >= 0; idx--) {
          const f = list.stack[idx];
          if (lineIndent >= frameContThreshold(f)) return idx;
        }
        return -1;
      };
      const attachListBlock = (ownerIdx, block) => {
        while (list.stack.length - 1 > ownerIdx) list.stack.pop();
        const ownerFrame = list.stack[ownerIdx];
        ownerFrame.items[ownerFrame.items.length - 1].blocks.push(block);
        list.pendingBlank = false;
      };
      const flushPara = () => { if (para.length) { out.push(`<p>${formatInlineRun(para)}</p>`); para = []; } };
      const flushGallery = () => {
        if (galleryBuf.length) {
          out.push(renderMdGallery(galleryBuf, reader));
          galleryBuf = [];
        }
      };
      const flushList = () => {
        if (!list) return;
        if (list.kind === "task") {
          out.push(renderTaskList(list.items));
        } else {
          out.push(renderListFrame(list.root));
        }
        list = null;
      };
      for (let li = 0; li < lines.length; li++) {
        const line = lines[li];
        let m;
        if (depth < 2 && (m = line.match(DETAILS_INLINE_RE))) {
          const detIndent = measureLineIndent(line);
          const detOwner = (!para.length && detIndent >= 2) ? findContOwner(detIndent, false) : -1;
          flushPara(); flushGallery();
          if (detOwner < 0) flushList();
          const isOpen = !!m[1];
          const rawSum = (m[2] || "").trim().replace(/^#{1,6}\s+/, "");
          const sumHtml = rawSum ? inline(rawSum) : esc(tx("common.expandDetails", "展开详情"));
          const innerBody = (m[3] || "").trim();
          const bodyHtml = innerBody ? parseBlockLines([innerBody], depth + 1) : "";
          const detHtml = `<details class="md-fold"${isOpen ? " open" : ""}><summary>${sumHtml}</summary><div class="md-fold-body">${bodyHtml}</div></details>`;
          if (detOwner >= 0) attachListBlock(detOwner, { type: "html", html: detHtml });
          else out.push(detHtml);
          continue;
        }
        if (depth < 2 && (m = line.match(DETAILS_OPEN_RE)) && !(m[3] || "").includes("&lt;/details&gt;")) {
          const isOpen = !!m[1];
          const inlineSum = m[2];
          const inlineLead = (m[3] || "").trim();
          let nest = 1, closeIdx = -1;
          for (let j = li + 1; j < lines.length; j++) {
            if (DETAILS_INLINE_RE.test(lines[j])) continue;
            if (DETAILS_OPEN_RE.test(lines[j])) nest++;
            else if (DETAILS_CLOSE_RE.test(lines[j])) {
              nest--;
              if (nest === 0) { closeIdx = j; break; }
            }
          }
          if (closeIdx > li) {
            const detIndent = measureLineIndent(line);
            const detOwner = (!para.length && detIndent >= 2) ? findContOwner(detIndent, false) : -1;
            flushPara(); flushGallery();
            if (detOwner < 0) flushList();
            const rawInner = lines.slice(li + 1, closeIdx);
            const innerLines = detOwner >= 0 ? rawInner.map((il) => stripMdIndent(il, detIndent)) : rawInner;
            let sumHtml = esc(tx("common.expandDetails", "展开详情"));
            let bodyLines = innerLines;
            if (inlineSum !== undefined) {
              const rawSum = inlineSum.trim().replace(/^#{1,6}\s+/, "");
              if (rawSum) sumHtml = inline(rawSum);
              if (inlineLead) bodyLines = [inlineLead, ...innerLines];
            } else {
              let bodyStart = 0;
              while (bodyStart < innerLines.length && !innerLines[bodyStart].trim()) bodyStart++;
              if (bodyStart < innerLines.length) {
                const sm = innerLines[bodyStart].match(SUMMARY_LINE_RE);
                if (sm) {
                  const rawSum = (sm[1] || "").trim().replace(/^#{1,6}\s+/, "");
                  if (rawSum) sumHtml = inline(rawSum);
                  bodyStart++;
                }
              }
              bodyLines = innerLines.slice(bodyStart);
            }
            const bodyHtml = parseBlockLines(bodyLines, depth + 1);
            const detHtml = `<details class="md-fold"${isOpen ? " open" : ""}><summary>${sumHtml}</summary><div class="md-fold-body">${bodyHtml}</div></details>`;
            if (detOwner >= 0) attachListBlock(detOwner, { type: "html", html: detHtml });
            else out.push(detHtml);
            li = closeIdx;
            continue;
          }
        }
        const imgLineIndent = measureLineIndent(line);
        const imgItems = !(list && list.kind === "tree" && !para.length && imgLineIndent >= 2 && findContOwner(imgLineIndent, false) >= 0)
          ? parseImageOnlyLine(line, basePath)
          : null;
        if (opts?.output && !depth && imgLineIndent < 2) {
          const output = imgItems?.length === 1 && imgItems[0].path ? imgItems[0] : parseReplyOutputLine(line, basePath);
          if (output) {
            flushPara(); flushList(); flushGallery();
            out.push(renderReplyOutput(output, opts.output));
            continue;
          }
        }
        if (imgItems) {
          flushPara(); flushList();
          for (const it of imgItems) {
            if (it.path) mdImgPaths.add(it.path);
            galleryBuf.push(it);
          }
          continue;
        }
        if (galleryBuf.length) {
          if (!line.trim()) {
            let nextIdx = li + 1;
            while (nextIdx < lines.length && !lines[nextIdx].trim()) nextIdx++;
            if (nextIdx < lines.length && parseImageOnlyLine(lines[nextIdx], basePath)) continue;
            if (nextIdx >= lines.length && trailingImgs?.length) continue;
          }
          flushGallery();
        }
        if (line.includes("|") && li + 1 < lines.length && isSep(lines[li + 1]) && lines[li + 1].includes("|")) {
          const tblIndent = measureLineIndent(line);
          const tblOwner = (!para.length && tblIndent >= 2) ? findContOwner(tblIndent, false) : -1;
          flushPara();
          if (tblOwner < 0) flushList();
          const head = cells(line);
          const align = cells(lines[li + 1]).map((c) => c.endsWith(":") ? (c.startsWith(":") ? "center" : "right") : "");
          const bodyRows = [];
          li += 2;
          while (li < lines.length && lines[li].includes("|") && lines[li].trim()) {
            bodyRows.push(cells(lines[li]));
            li++;
          }
          li--;
          const colNumeric = head.map((_, k) => {
            if (k === 0 || !bodyRows.length) return false;
            let any = false;
            for (const r of bodyRows) {
              const v = (r[k] || "").trim();
              if (!v) continue;
              any = true;
              if (!isNumericTableCell(v)) return false;
            }
            return any;
          });
          const headPlain = head.map((c) => unesc(c)
            .replace(/`([^`\n]+)`/g, "$1")
            .replace(/(?<!!)\[!(?:ok|warn|danger|info):([^\[\]\n]{1,48})\]/gi, (_, lbl) => lbl.trim())
            .replace(MD_MARK_RE, "$1")
            .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
            .replace(/<br[ \t]*(?:\/[ \t]*)?>/gi, " ")
            .replace(/[*_~]+/g, "")
            .replace(/\s+/g, " ")
            .trim());
          const headHtml = head.map((c, k) => {
            const isNum = colNumeric[k];
            const al = align[k] || (isNum ? "right" : "");
            return `<th scope="col"${isNum ? ' class="is-num"' : ""}${al ? ` style="text-align:${al}"` : ""}>${inline(c)}</th>`;
          }).join("");
          let tableHasPrimaryStatus = false;
          const renderedRows = bodyRows.map((r) => {
            let primaryStatusCol = -1;
            const cellsData = head.map((_, k) => {
              const val = r[k] || "";
              const isNum = k > 0 && (colNumeric[k] || isNumericTableCell(val));
              const al = align[k] || (colNumeric[k] ? "right" : "");
              const tag = k === 0 ? "th" : "td";
              const cellHtml = inline(val);
              const hasCode = tag === "td" && cellHtml.includes("<code");
              const isStatus = tag === "td" && PURE_STATUS_HTML_RE.test(cellHtml.trim());
              if (isStatus && primaryStatusCol < 0) primaryStatusCol = k;
              return { val, isNum, al, tag, cellHtml, hasCode, isStatus };
            });
            if (primaryStatusCol >= 0) tableHasPrimaryStatus = true;
            return { cellsData, primaryStatusCol };
          });
          const rowCount = bodyRows.length, colCount = head.length;
          const canStackStatus = tableHasPrimaryStatus && colCount >= 2 && colCount <= 5;
          const bodyHtml = renderedRows.map(({ cellsData, primaryStatusCol }) => {
            const trCls = canStackStatus && primaryStatusCol < 0 ? ' class="no-primary-status"' : "";
            const tds = cellsData.map((cell, k) => {
              const scopeAttr = cell.tag === "th" ? ' scope="row"' : "";
              const cls = [];
              if (cell.isNum) cls.push("is-num");
              if (cell.hasCode) cls.push("has-code");
              if (cell.isStatus) cls.push("is-status");
              if (canStackStatus && k === primaryStatusCol) cls.push("is-status-primary");
              const cellCls = cls.length ? ` class="${cls.join(" ")}"` : "";
              const lblAttr = canStackStatus && cell.tag === "td" && k !== primaryStatusCol && cell.val.trim() && headPlain[k]
                ? ` data-label="${esc(headPlain[k])}"`
                : "";
              return `<${cell.tag}${scopeAttr}${cellCls}${lblAttr}${cell.al ? ` style="text-align:${cell.al}"` : ""}>${cell.cellHtml}</${cell.tag}>`;
            }).join("");
            return `<tr${trCls}>${tds}</tr>`;
          }).join("");
          const lastNumCls = colNumeric[colCount - 1] ? " is-last-num" : "";
          const stackCls = canStackStatus ? " has-status-stack" : "";
          const tblHtml = `<div class="md-table-card${lastNumCls}${stackCls}" data-table-card data-cols="${colCount}"><div class="md-float-acts md-table-acts"><button type="button" class="mini-btn" data-copy-table="tsv" aria-label="${esc(tx("md.copyTableTsvAria", "复制表格（TSV）"))}">${ICON_MD_COPY}<span class="md-copy-lbl">${esc(tx("md.copyTableBtn", "复制表格"))}</span></button><button type="button" class="mini-btn" data-copy-table="md" aria-label="${esc(tx("md.copyTableMdAria", "复制 Markdown 表格"))}"><span class="md-copy-lbl">MD</span></button></div><div class="md-table-vp" data-table-vp><div class="md-table" tabindex="0" role="region" aria-label="${esc(tx("md.tableAria", "数据表格（{rows} 行 × {cols} 列）", { rows: rowCount, cols: colCount }))}"><table><thead><tr>${headHtml}</tr></thead><tbody>${bodyHtml}</tbody></table></div></div></div>`;
          if (tblOwner >= 0) attachListBlock(tblOwner, { type: "html", html: tblHtml });
          else out.push(tblHtml);
          continue;
        }
        if ((m = matchPlaceholder(line))) {
          flushPara();
          const blockIndent = measureMdIndent(m[1]);
          const token = m[2];
          if (list && list.kind === "tree") {
            const hadBlankBefore = li > 0 && !lines[li - 1].trim();
            if (blockIndent >= 2) {
              while (list.stack.length > 1 && blockIndent < list.stack[list.stack.length - 1].indent) {
                list.stack.pop();
              }
              const top = list.stack[list.stack.length - 1];
              top.items[top.items.length - 1].blocks.push({ type: "raw", html: token });
              list.pendingBlank = false;
              continue;
            }
            if (list.stack.length > 1) {
              const nextIdx = nextNonBlankIndex(li + 1);
              const nextItem = nextIdx >= 0 ? matchListItem(lines[nextIdx]) : null;
              const nextContinuesNested = !!(nextItem && nextItem.indent >= list.stack[0].indent + 2);
              const top = list.stack[list.stack.length - 1];
              if (!hadBlankBefore || nextContinuesNested || top.hasAttachedZeroBlock) {
                top.items[top.items.length - 1].blocks.push({ type: "raw", html: token });
                top.hasAttachedZeroBlock = true;
                list.pendingBlank = false;
                continue;
              }
            }
          }
          flushList();
          out.push(token);
          continue;
        }
        if (/^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(line)) { flushPara(); flushList(); out.push("<hr>"); continue; }
        if ((m = line.match(/^(#{1,4})\s+(.*)$/))) { flushPara(); flushList(); const h = Math.min(m[1].length + 1, 4); out.push(`<h${h}>${inline(m[2])}</h${h}>`); continue; }
        if ((m = matchTaskItem(line))) {
          flushPara();
          const indent = measureMdIndent(m[1]);
          const done = m[2] !== " ";
          const itemText = m[3];
          if (list && list.kind === "tree") {
            while (list.stack.length > 1 && indent < list.stack[list.stack.length - 2].indent + 2) {
              list.stack.pop();
            }
            const top = list.stack[list.stack.length - 1];
            if (indent >= top.indent + 2 && top.items.length > 0) {
              const parentItem = top.items[top.items.length - 1];
              const lastBlock = parentItem.blocks[parentItem.blocks.length - 1];
              if (lastBlock && lastBlock.type === "task") {
                const relDepth = Math.min(2, Math.floor(Math.max(0, indent - lastBlock.baseIndent) / 2));
                lastBlock.items.push({ done, text: itemText, depth: relDepth });
              } else {
                parentItem.blocks.push({ type: "task", baseIndent: indent, items: [{ done, text: itemText, depth: 0 }] });
              }
              list.pendingBlank = false;
              continue;
            }
          }
          if (!list || list.kind !== "task") { flushList(); list = { kind: "task", tag: "ul", items: [], start: 1 }; }
          const indentLen = (m[1] || "").replace(/\t/g, "  ").length;
          list.items.push({ done, text: itemText, depth: Math.min(2, Math.floor(indentLen / 2)) });
          continue;
        }
        const listItem = matchListItem(line);
        if (listItem) {
          flushPara();
          if (!list || list.kind !== "tree") {
            flushList();
            const root = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            list = { kind: "tree", root, stack: [root], pendingBlank: false };
            continue;
          }
          list.pendingBlank = false;
          let top = list.stack[list.stack.length - 1];
          if (listItem.indent >= top.indent + 2 && top.items.length > 0 && list.stack.length - 1 < MAX_LIST_DEPTH) {
            const child = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            top.items[top.items.length - 1].blocks.push({ type: "list", frame: child });
            list.stack.push(child);
            continue;
          }
          while (list.stack.length > 1 && listItem.indent < list.stack[list.stack.length - 2].indent + 2) {
            list.stack.pop();
          }
          top = list.stack[list.stack.length - 1];
          if (top.tag === listItem.tag) {
            top.items.push(makeListItem(listItem.text, listItem.contentIndent));
          } else if (list.stack.length === 1) {
            flushList();
            const root = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            list = { kind: "tree", root, stack: [root], pendingBlank: false };
          } else {
            list.stack.pop();
            const parent = list.stack[list.stack.length - 1];
            const sibling = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            parent.items[parent.items.length - 1].blocks.push({ type: "list", frame: sibling });
            list.stack.push(sibling);
          }
          continue;
        }
        const qTrim = line.trimStart();
        if (list && list.kind === "tree" && !para.length && qTrim.startsWith("&gt;")) {
          const qIndent = measureLineIndent(line);
          const qOwner = findContOwner(qIndent, false);
          if (qOwner >= 0) {
            const ownerFrame = list.stack[qOwner];
            const ownerItem = ownerFrame.items[ownerFrame.items.length - 1];
            if (qIndent <= ownerItem.contentIndent + 3) {
              const qm = qTrim.match(/^&gt;[ \t]?(.*)$/);
              if (qm) {
                const qMinIndent = frameContThreshold(ownerFrame);
                const qMaxIndent = ownerItem.contentIndent + 3;
                const qLines = [qm[1]];
                while (li + 1 < lines.length) {
                  const nextLine = lines[li + 1];
                  const nextTrim = nextLine.trimStart();
                  if (!nextTrim.startsWith("&gt;")) break;
                  const nextInd = measureLineIndent(nextLine);
                  if (nextInd < qMinIndent || nextInd > qMaxIndent) break;
                  const nqm = nextTrim.match(/^&gt;[ \t]?(.*)$/);
                  if (!nqm) break;
                  qLines.push(nqm[1]);
                  li++;
                }
                attachListBlock(qOwner, { type: "html", html: renderQuoteBlock(qLines, depth) });
                continue;
              }
            }
          }
        }
        if ((m = line.match(/^ {0,3}&gt;\s?(.*)$/))) {
          flushPara(); flushList();
          const qLines = [m[1]];
          while (li + 1 < lines.length && (m = lines[li + 1].match(/^ {0,3}&gt;\s?(.*)$/))) {
            qLines.push(m[1]);
            li++;
          }
          out.push(renderQuoteBlock(qLines, depth));
          continue;
        }
        if (!line.trim()) {
          flushPara();
          if (list && list.kind === "tree") {
            const nextIdx = nextNonBlankIndex(li + 1);
            if (nextIdx >= 0) {
              const nextLn = lines[nextIdx];
              const nextItem = matchListItem(nextLn);
              if (nextItem && (nextItem.indent >= list.stack[0].indent + 2 || (nextItem.indent === list.root.indent && nextItem.tag === list.root.tag))) {
                list.pendingBlank = true;
                continue;
              }
              const nextTask = matchTaskItem(nextLn);
              if (nextTask && measureMdIndent(nextTask[1]) >= list.stack[0].indent + 2) {
                list.pendingBlank = true;
                continue;
              }
              const nextPh = matchPlaceholder(nextLn);
              if (nextPh) {
                const phIndent = measureMdIndent(nextPh[1]);
                if (phIndent >= 2) {
                  list.pendingBlank = true;
                  continue;
                }
                if (list.stack.length > 1) {
                  const afterPhIdx = nextNonBlankIndex(nextIdx + 1);
                  const afterPhItem = afterPhIdx >= 0 ? matchListItem(lines[afterPhIdx]) : null;
                  const top = list.stack[list.stack.length - 1];
                  if ((afterPhItem && afterPhItem.indent >= list.stack[0].indent + 2) || top.hasAttachedZeroBlock) {
                    list.pendingBlank = true;
                    continue;
                  }
                }
              }
              const nextIndent = measureLineIndent(nextLn);
              if (nextIndent >= 2 && !/^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(nextLn) && findContOwner(nextIndent, false) >= 0) {
                list.pendingBlank = true;
                continue;
              }
            }
          }
          flushList();
          continue;
        }
        if (list && list.kind === "tree" && !para.length) {
          const lineIndent = measureLineIndent(line);
          const ownerIdx = findContOwner(lineIndent, true);
          if (ownerIdx >= 0) {
            while (list.stack.length - 1 > ownerIdx) list.stack.pop();
            const ownerItem = list.stack[ownerIdx].items[list.stack[ownerIdx].items.length - 1];
            const contText = line.trim();
            const lastBlock = ownerItem.blocks[ownerItem.blocks.length - 1];
            if (!list.pendingBlank && lastBlock && (lastBlock.type === "inline" || lastBlock.type === "para")) {
              lastBlock.lines.push(contText);
            } else if (!ownerItem.blocks.length && !list.pendingBlank) {
              ownerItem.blocks.push({ type: "inline", lines: [contText] });
            } else {
              ownerItem.blocks.push({ type: "para", lines: [contText] });
            }
            list.pendingBlank = false;
            continue;
          }
        }
        flushList();
        para.push(line);
      }
      flushPara(); flushList();
      if (trailingImgs?.length) {
        for (const it of trailingImgs) {
          if (it.path && mdImgPaths.has(it.path)) continue;
          galleryBuf.push(it);
        }
      }
      flushGallery();
      return out.join("");
    };
    const excludeImgSet = opts?.excludePathImages;
    const trailingImgs = opts?.includePathImages
      ? extractImagePaths(rawSrc)
          .filter((p) => !(excludeImgSet && excludeImgSet.has(p.toLowerCase())))
          .map((p) => ({ path: p, alt: "" }))
      : null;
    const rendered = parseBlockLines(text.split("\n"), 0, trailingImgs);
    return rendered.replace(/\u0000(\d+)\u0000/g, (_, n) => blocks[+n]);
  }

