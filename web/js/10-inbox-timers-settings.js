  const PROVIDER_DISPLAY_NAMES = {
    github: "GitHub",
    gitlab: "GitLab",
    gitea: "Gitea",
    forgejo: "Forgejo",
    bitbucket: "Bitbucket",
    codeberg: "Codeberg",
    lark: "Lark",
    slack: "Slack",
    discord: "Discord",
    telegram: "Telegram",
    jira: "Jira",
    linear: "Linear",
    ci: "CI",
    webhook: "Webhook",
  };
  const PROVIDER_I18N_ZH = {
    feishu: ["src.feishu", "飞书"],
    wechat: ["src.wechat", "微信"],
    dingtalk: ["src.dingtalk", "钉钉"],
    wecom: ["src.wecom", "企业微信"],
  };
  const PROVIDER_UPPER_TOKENS = new Set(["ci", "cd", "pr", "mr", "qa", "ops", "api", "id", "ui", "ux", "db", "ai", "ml", "sdk", "cli"]);
  const FORGE_ITEM_RE = /^([a-z][a-z0-9_-]{0,31}):([A-Za-z0-9._-]+(?:\/[A-Za-z0-9._-]+)+)([#!])(\d+)$/i;
  const FORGE_REPO_RE = /^([a-z][a-z0-9_-]{0,31}):([A-Za-z0-9._-]+(?:\/[A-Za-z0-9._-]+)+)$/i;
  const OPAQUE_THREAD_TOKEN_RE = /^(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}|(?:oc|om|omt|ou)_[a-z0-9]{8,})$/i;
  const GENERIC_TOPIC_TOKENS = new Set(["default", "main", "general"]);

  function clipLabel(s, max = 36) {
    const str = String(s || "").replace(/\s+/g, " ").trim();
    if (!str) return "";
    const chars = Array.from(str);
    return chars.length > max ? chars.slice(0, max - 1).join("").trimEnd() + "…" : str;
  }
  function isOpaqueThreadToken(s) {
    const v = String(s || "").trim();
    return !v || OPAQUE_THREAD_TOKEN_RE.test(v);
  }
  function humanizeProviderName(kind, opts = {}) {
    const raw = String(kind || "").trim();
    if (!raw) return "";
    const k = raw.toLowerCase();
    if (Object.prototype.hasOwnProperty.call(PROVIDER_I18N_ZH, k)) {
      const [key, zh] = PROVIDER_I18N_ZH[k];
      return tx(key, zh);
    }
    if (Object.prototype.hasOwnProperty.call(PROVIDER_DISPLAY_NAMES, k)) {
      return PROVIDER_DISPLAY_NAMES[k];
    }
    const ints = opts.integrations || __S.intPayload?.integrations || autoCache.integrations?.intData?.integrations;
    if (Array.isArray(ints)) {
      const hit = ints.find((item) => String(item?.kind || "").toLowerCase() === k);
      if (hit?.name) return locInt(hit.name);
    }
    const words = raw.split(/[-_]+/).filter(Boolean);
    if (!words.length) return raw;
    return words.map((w) => {
      const lw = w.toLowerCase();
      if (PROVIDER_UPPER_TOKENS.has(lw)) return lw.toUpperCase();
      return /^[a-z]/.test(w) ? w[0].toUpperCase() + w.slice(1) : w;
    }).join(" ");
  }
  function humanizeThreadTopic(topicRaw, threadTitle = "") {
    const cleanTitle = clipLabel(threadTitle, 32);
    if (cleanTitle && !/^(?:peer|chat|webhook):/i.test(cleanTitle) && !isOpaqueThreadToken(cleanTitle)) {
      return cleanTitle;
    }
    const raw = String(topicRaw || "").trim().replace(/^#+/, "");
    if (!raw) return "";
    if (GENERIC_TOPIC_TOKENS.has(raw.toLowerCase()) || isOpaqueThreadToken(raw)) return "";
    const readable = raw.replace(/[:_-]+/g, " ").replace(/\s+/g, " ").trim();
    return clipLabel(readable, 32);
  }
  function buildInboxThreadFormatCtx(triggers = [], threads = [], opts = {}) {
    const ts = Array.isArray(triggers) ? triggers : [];
    const ths = Array.isArray(threads) ? threads : [];
    const threadById = new Map();
    for (const th of ths) {
      if (th && th.id) threadById.set(th.id, th);
    }
    return {
      integrations: opts.integrations,
      triggers: ts,
      threads: ths,
      threadById,
    };
  }
  function formatThreadSourceInfo(threadId, opts = {}) {
    const raw = String(threadId || "").trim();
    if (!raw || raw === "chat:main" || raw === "main") {
      return { label: tx("inbox.srcMain", "主会话"), kind: "main", topic: "", topicInLabel: false };
    }
    const threadObj = opts.thread || opts.threadById?.get?.(raw) || null;
    const threadTitle = opts.threadTitle ?? threadObj?.title ?? "";


    // 2. Feishu / Lark threads
    if (/^(?:feishu|lark):/i.test(raw)) {
      const isLark = /^lark:/i.test(raw);
      const provider = isLark ? "Lark" : tx("src.feishu", "飞书");
      const rest = raw.slice(raw.indexOf(":") + 1).trim();
      const lowerRest = rest.toLowerCase();
      if (!rest || lowerRest === "events") {
        return { label: tx("inbox.srcEvents", "{provider} 动态", { provider }), kind: isLark ? "lark" : "feishu", topic: "", topicInLabel: false };
      }
      const parts = rest.split(":").map((x) => x.trim()).filter(Boolean);
      const isFeedback = parts.some((p) => /^(?:feedback|group[-_]?feedback)$/i.test(p));
      if (isFeedback) {
        const extra = parts.filter((p) => !/^(?:feedback|group[-_]?feedback|group)$/i.test(p) && !isOpaqueThreadToken(p));
        const extraTopic = humanizeThreadTopic(extra.join(" "), threadTitle);
        const fbLabel = isLark ? tx("inbox.srcLarkFeedback", "Lark 群反馈") : tx("inbox.srcFeishuFeedback", "飞书群反馈");
        return { label: extraTopic ? `${fbLabel} · ${extraTopic}` : fbLabel, kind: isLark ? "lark" : "feishu", topic: extraTopic, topicInLabel: !!extraTopic };
      }
      const readableTitle = humanizeThreadTopic("", threadTitle);
      if (readableTitle) {
        return { label: `${provider} · ${readableTitle}`, kind: isLark ? "lark" : "feishu", topic: readableTitle, topicInLabel: true };
      }
      const nonOpaque = parts.filter((p) => !isOpaqueThreadToken(p));
      const topic = nonOpaque.length ? humanizeThreadTopic(nonOpaque.join(" "), "") : "";
      if (topic) {
        return { label: `${provider} · ${topic}`, kind: isLark ? "lark" : "feishu", topic, topicInLabel: true };
      }
      const chatLbl = isLark ? tx("inbox.srcLarkChat", "Lark 会话") : tx("inbox.srcFeishuChat", "飞书会话");
      return { label: chatLbl, kind: isLark ? "lark" : "feishu", topic: "", topicInLabel: false };
    }

    // 3. Group / Feedback threads
    if (/^(?:feedback|group[-_]?feedback|group):/i.test(raw)) {
      const colon = raw.indexOf(":");
      const prefix = raw.slice(0, colon).toLowerCase();
      const rest = raw.slice(colon + 1).trim();
      const parts = rest.split(":").map((x) => x.trim()).filter(Boolean);
      const isFeedback = prefix !== "group" || parts.some((p) => /^(?:feedback|group[-_]?feedback)$/i.test(p));
      if (isFeedback) {
        const extra = parts.filter((p) => !/^(?:feedback|group[-_]?feedback)$/i.test(p) && !isOpaqueThreadToken(p));
        const topic = humanizeThreadTopic(extra.join(" "), threadTitle);
        const base = tx("inbox.srcGroupFeedback", "群反馈");
        return { label: topic ? `${base} · ${topic}` : base, kind: "group", topic, topicInLabel: !!topic };
      }
      const nonOpaque = parts.filter((p) => !isOpaqueThreadToken(p));
      const topic = humanizeThreadTopic(nonOpaque.join(" "), threadTitle);
      const label = topic ? tx("inbox.srcGroupNamed", "群聊 · {name}", { name: topic }) : tx("inbox.srcGroup", "群聊");
      return { label, kind: "group", topic, topicInLabel: !!topic };
    }

    // 4. Other chat / timer / worker / webhook threads
    if (/^chat:/i.test(raw)) {
      const rest = raw.slice(5).trim();
      const topic = humanizeThreadTopic(rest, threadTitle);
      const base = tx("src.chat", "对话");
      return { label: topic ? `${base} · ${topic}` : base, kind: "chat", topic, topicInLabel: !!topic };
    }
    if (/^timers?:/i.test(raw)) {
      const rest = raw.slice(raw.indexOf(":") + 1).trim();
      const topic = humanizeThreadTopic(rest, threadTitle);
      const base = tx("src.timer", "定时");
      return { label: topic ? `${base} · ${topic}` : base, kind: "timer", topic, topicInLabel: !!topic };
    }
    if (/^worker:/i.test(raw)) {
      const rest = raw.slice(7).trim();
      const base = tx("src.worker", "派出的 agent");
      return { label: rest ? `${base} · ${rest}` : base, kind: "worker", topic: rest, topicInLabel: !!rest };
    }
    if (/^webhook:/i.test(raw)) {
      const inner = raw.slice(8).trim();
      if (!inner) return { label: tx("src.webhook", "Webhook"), kind: "webhook", topic: "", topicInLabel: false };
      if (inner.includes(":")) return formatThreadSourceInfo(inner, opts);
      if (inner.toLowerCase() === "events") {
        return { label: tx("inbox.srcEvents", "{provider} 动态", { provider: tx("src.webhook", "Webhook") }), kind: "webhook", topic: "", topicInLabel: false };
      }
      const name = humanizeProviderName(inner, opts);
      return { label: name === tx("src.webhook", "Webhook") ? name : `${tx("src.webhook", "Webhook")} · ${name}`, kind: "webhook", topic: name, topicInLabel: true };
    }

    // 5. Code hosting providers: github:owner/repo#12, gitlab:group/repo!18, custom-forge:org/repo#9
    const itemMatch = FORGE_ITEM_RE.exec(raw);
    if (itemMatch) {
      const provider = humanizeProviderName(itemMatch[1], opts);
      const repoSegs = itemMatch[2].split("/").filter(Boolean);
      const repo = repoSegs[repoSegs.length - 1] || itemMatch[2];
      const sep = itemMatch[3];
      const num = itemMatch[4];
      return { label: `${provider} · ${repo} ${sep}${num}`, kind: "forge", topic: `${repo} ${sep}${num}`, topicInLabel: true };
    }
    const repoMatch = FORGE_REPO_RE.exec(raw);
    if (repoMatch) {
      const provider = humanizeProviderName(repoMatch[1], opts);
      const repoSegs = repoMatch[2].split("/").filter(Boolean);
      const repo = repoSegs[repoSegs.length - 1] || repoMatch[2];
      return { label: `${provider} · ${repo}`, kind: "forge", topic: repo, topicInLabel: true };
    }

    // 6. Generic <prefix>:<rest> (strip raw colon prefix cleanly)
    const colonIdx = raw.indexOf(":");
    if (colonIdx > 0 && colonIdx < raw.length - 1) {
      const prefix = raw.slice(0, colonIdx).trim();
      const rest = raw.slice(colonIdx + 1).trim();
      const provider = humanizeProviderName(prefix, opts);
      if (rest.toLowerCase() === "events") {
        return { label: tx("inbox.srcEvents", "{provider} 动态", { provider }), kind: prefix.toLowerCase(), topic: "", topicInLabel: false };
      }
      if (rest.toLowerCase() === prefix.toLowerCase()) {
        return { label: provider, kind: prefix.toLowerCase(), topic: "", topicInLabel: false };
      }
      const topic = humanizeThreadTopic(rest, threadTitle);
      return { label: topic ? `${provider} · ${topic}` : provider, kind: prefix.toLowerCase(), topic, topicInLabel: !!topic };
    }

    const fallback = humanizeThreadTopic(raw, threadTitle) || raw;
    return { label: fallback, kind: "other", topic: "", topicInLabel: false };
  }
  function formatThreadSourceLabel(threadId, opts = {}) {
    return formatThreadSourceInfo(threadId, opts).label;
  }
  function formatEventSourceLabel(source, opts = {}) {
    const raw = String(source || "").trim();
    if (!raw) return "";
    if (Object.prototype.hasOwnProperty.call(SOURCE_ZH, raw)) return SOURCE_LABEL[raw];
    const lower = raw.toLowerCase();
    if (lower.startsWith("webhook:")) {
      const inner = raw.slice(8).trim();
      if (!inner) return tx("src.webhook", "Webhook");
      const il = inner.toLowerCase();
      if (Object.prototype.hasOwnProperty.call(SOURCE_ZH, il)) return SOURCE_LABEL[il];
      return humanizeProviderName(inner, opts);
    }
    if (raw.includes(":")) return formatThreadSourceLabel(raw, opts);
    return humanizeProviderName(raw, opts);
  }
  function formatEventFromLabel(from, opts = {}) {
    const raw = String(from || "").trim();
    if (!raw) return "";
    if (raw === ROUTER) return identityDisplayName();
    if (raw.toLowerCase() === "feishu") return tx("src.feishu", "飞书");
    if (raw.toLowerCase() === "lark") return "Lark";
    if (isOpaqueThreadToken(raw)) return "";
    return raw;
  }

  function inboxRowHTML(t, fmtCtx = null) {
    const id = String(t.id ?? "");
    const expanded = inboxExpanded.has(id);
    const textId = inboxTextId(id);
    const ctx = fmtCtx || buildInboxThreadFormatCtx(autoCache.inbox?.triggers, autoCache.inbox?.threads);
    const srcLabel = formatEventSourceLabel(t.source, ctx);
    const threadInfo = formatThreadSourceInfo(t.thread, { ...ctx, trigger: t, thread: ctx.threadById?.get?.(t.thread) });
    const threadLabel = threadInfo.label;
    const sameProviderAsThread = !!srcLabel && (
      threadLabel === srcLabel
      || threadLabel.startsWith(srcLabel + " · ")
      || threadLabel.startsWith(srcLabel + " ")
      || (srcLabel === tx("src.feishu", "飞书") && threadInfo.kind === "feishu")
      || (srcLabel === "Lark" && threadInfo.kind === "lark")
    );
    const showSrc = !!srcLabel && !sameProviderAsThread;
    const fromLabel = formatEventFromLabel(t.from, ctx);
    const showFrom = !!fromLabel && fromLabel !== srcLabel && fromLabel !== threadLabel;
    return `<li class="row inbox-row${expanded ? " is-expanded is-expandable" : ""}" data-inbox-id="${esc(id)}">
        <span class="badge ${esc(t.status === "queued" ? "queued" : t.status === "ignored" ? "ignored" : t.action === "candidate" ? "candidate" : "")}">${esc({ queued: tx("inbox.stQueued", "排队"), delivered: tx("inbox.stDelivered", "已投递"), ignored: tx("inbox.stIgnored", "已忽略") }[t.status] || t.status)}</span>
        <div class="inbox-main"><div class="meta"><b>#${esc(id)}</b>${showSrc ? `<span>${esc(srcLabel)}</span>` : ""}${threadLabel ? `<span>${esc(threadLabel)}</span>` : ""}${showFrom ? `<span>from ${esc(fromLabel)}</span>` : ""}${t.targets?.length ? `<span>→ ${esc(t.targets.map((x) => x === ROUTER ? "Calico" : x).join(", "))}</span>` : ""}${t.action === "candidate" ? "<span>candidate</span>" : ""}</div>
        <div class="text inbox-text" id="${esc(textId)}">${esc(t.text)}</div>
        <button type="button" class="inbox-toggle" data-inbox-toggle="${esc(id)}" aria-expanded="${expanded ? "true" : "false"}" aria-controls="${esc(textId)}" aria-label="${esc((expanded ? tx("common.collapse", "收起") : tx("common.expand", "展开")) + " #" + id)}"${expanded ? "" : " hidden"}><span class="inbox-toggle-lbl">${esc(expanded ? tx("common.collapse", "收起") : tx("common.expand", "展开"))}</span><svg class="inbox-toggle-ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M4.25 6.25L8 10l3.75-3.75"/></svg></button></div>
        <span class="right">${when(t.at)}</span></li>`;
  }

  function inboxHTML(ts, ths = []) {
    const multiThread = ths.length > 1;
    if (!multiThread || (__S.inboxThread && !ths.some((th) => th.id === __S.inboxThread))) {
      __S.inboxThread = "";
    }
    if (!multiThread) __S.inboxRoutesOpen = false;
    const shown = filteredInboxTriggers(ts);
    const activeWorkers = (__S.sup.workers || []).filter((w) => !w.ended).map((w) => w.name);
    const fmtCtx = buildInboxThreadFormatCtx(ts, ths);
    const threadLabelOf = (th) => formatThreadSourceInfo(th.id, { ...fmtCtx, thread: th }).label;
    const threadRouteOf = (th) => (th.subscribers?.length ? tx("inbox.subsLabel", "订阅：") + th.subscribers.join(", ") : "→ " + identityDisplayName());
    let threadBar = "";
    if (multiThread) {
      const selTh = __S.inboxThread ? ths.find((th) => th.id === __S.inboxThread) : null;
      const subsChips = (th) => {
        if (!th) return "";
        if (th.id === "chat:main") return `<div class="inbox-subs"><span class="muted">→ ${esc(identityDisplayName())}</span></div>`;
        const subs = th.subscribers || [];
        const pills = subs.length
          ? subs.map((w) => `<span class="sub-pill">${esc(w)}<button type="button" data-unsub-worker="${esc(w)}" data-unsub-thread="${esc(th.id)}" title="${esc(tx("inbox.unsubTitle", "取消订阅"))}" aria-label="${esc(tx("inbox.unsubAria", "取消 {worker} 订阅", { worker: w }))}">×</button></span>`).join("")
          : `<span class="muted">→ ${esc(identityDisplayName())}</span>`;
        const addOpts = activeWorkers.filter((w) => !subs.includes(w));
        const adder = addOpts.length
          ? `<select id="inbox-sub-add" data-thread="${esc(th.id)}" data-pick="compact" data-title="${esc(tx("inbox.addSubTitle", "添加订阅 agent"))}"><option value="">${esc(tx("inbox.addSubOpt", "+ 订阅 agent"))}</option>${addOpts.map((w) => `<option value="${esc(w)}">${esc(w)}</option>`).join("")}</select>`
          : "";
        return `<div class="inbox-subs"><span>${esc(tx("inbox.subsLabel", "订阅："))}</span>${pills}${adder}</div>`;
      };
      const routesToggle = !selTh
        ? `<button type="button" class="inbox-routes-btn${__S.inboxRoutesOpen ? " is-open" : ""}" data-act="inbox-routes-toggle" aria-expanded="${__S.inboxRoutesOpen ? "true" : "false"}" aria-controls="inbox-routes-panel"><span>${esc(tx("inbox.routesBtn", "订阅路由"))}</span><svg class="inbox-routes-ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M4.25 6.25L8 10l3.75-3.75"/></svg></button>`
        : "";
      const routesPanel = !selTh
        ? `<div class="inbox-routes-panel" id="inbox-routes-panel"${__S.inboxRoutesOpen ? "" : " hidden"}><div class="card inbox-routes-card"><ul class="rows">${ths.map((th) => `<li class="row inbox-route-row">
          <span class="badge">${th.triggers?.length || 0}</span>
          <div class="inbox-route-main"><div class="meta"><button type="button" class="inbox-route-id" data-inbox-pick-thread="${esc(th.id)}" title="${esc(tx("inbox.filterSourceTitle", "筛选该来源"))}">${esc(threadLabelOf(th))}</button>${th.id === "chat:main" ? `<span class="muted">→ ${esc(identityDisplayName())}</span>` : th.subscribers?.length ? `<span class="inbox-subs">${th.subscribers.map((w) => `<span class="sub-pill">${esc(w)}<button type="button" data-unsub-worker="${esc(w)}" data-unsub-thread="${esc(th.id)}" title="${esc(tx("inbox.unsubTitle", "取消订阅"))}" aria-label="${esc(tx("inbox.unsubAria", "取消 {worker} 订阅", { worker: w }))}">×</button></span>`).join("")}</span>` : `<span class="muted">→ ${esc(identityDisplayName())}</span>`}</div></div>
          <span class="right">${when(th.last_at)}</span></li>`).join("")}</ul></div></div>`
        : "";
      threadBar = `<div class="inbox-bar">
        <label class="inbox-filter"><span class="inbox-filter-lbl">${esc(tx("inbox.filterLabel", "事件来源"))}</span><select id="inbox-thread-filter" data-pick="compact" data-title="${esc(tx("inbox.filterSelectTitle", "按事件来源筛选"))}">
          <option value="" ${!__S.inboxThread ? "selected" : ""}>${esc(tx("inbox.filterAll", "全部来源（{n}）", { n: ths.length }))}</option>
          ${ths.map((th) => `<option value="${esc(th.id)}" data-sub="${esc(tx("inbox.filterSub", "{route} · {n} 条", { route: threadRouteOf(th), n: th.triggers?.length || 0 }))}" ${__S.inboxThread === th.id ? "selected" : ""}>${esc(threadLabelOf(th))}</option>`).join("")}
        </select></label>
        ${selTh ? subsChips(selTh) : routesToggle}
      </div>${routesPanel}`;
    }
    const visible = shown.slice(0, __S.inboxRenderLimit);
    const hasMore = shown.length > visible.length || !!autoCache.inbox?.nextBefore;
    const feedFoot = hasMore
      ? `<div class="inbox-feed-foot" id="inbox-feed-foot" data-inbox-sentinel="more" role="status" aria-live="polite"><span class="inbox-feed-status">${esc(tx("inbox.loadingMore", "正在加载更多…"))}</span></div>`
      : shown.length > 0
        ? `<div class="inbox-feed-foot is-done" id="inbox-feed-foot"><span class="inbox-feed-status">${esc(tx("inbox.allShown", "已显示全部 {n} 条", { n: shown.length }))}</span></div>`
        : "";
    return `${threadBar}
      <div class="card inbox-list-card"><ul class="rows" id="inbox-list">${visible.length ? visible.map((t) => inboxRowHTML(t, fmtCtx)).join("") : `<li class="empty-row">${esc(__S.inboxThread ? tx("inbox.emptyThread", "该来源里还没有事件") : tx("inbox.emptyAll", "收件箱是空的"))}</li>`}</ul></div>${feedFoot}`;
  }

  // ───────────────────────────── timers: picked, not typed
  const WEEK_META = [["mon", "timer.dayMon", "一"], ["tue", "timer.dayTue", "二"], ["wed", "timer.dayWed", "三"], ["thu", "timer.dayThu", "四"], ["fri", "timer.dayFri", "五"], ["sat", "timer.daySat", "六"], ["sun", "timer.daySun", "日"]];
  function describeSpec(spec) {
    const f = (spec || "").trim().split(/\s+/);
    const dur = (s) => {
      const m = /^(\d+(?:\.\d+)?)([mhs])$/.exec(s || "");
      if (!m) return s || "";
      const n = +m[1];
      if (m[2] === "h" && n >= 24 && n % 24 === 0) return tx("timer.durDays", "{n} 天", { n: n / 24 });
      if (m[2] === "m" && n >= 60 && n % 60 === 0) return tx("timer.durHours", "{n} 小时", { n: n / 60 });
      const unit = m[2] === "m" ? tx("timer.unitMin", "分钟") : m[2] === "h" ? tx("timer.unitHour", "小时") : tx("timer.unitSec", "秒");
      return tx("timer.durUnit", "{n} {unit}", { n, unit });
    };
    switch (f[0]) {
      case "daily": return tx("timer.specDaily", "每天 {clock}", { clock: f[1] || "" });
      case "weekdays": return tx("timer.specWeekdays", "工作日 {clock}", { clock: f[1] || "" });
      case "weekly": {
        const days = (f[1] || "").split(",").map((d) => {
          const hit = WEEK_META.find((w) => w[0] === d);
          return hit ? tx(hit[1], hit[2]) : d;
        }).join(tx("timer.specWeeklySep", "、"));
        return tx("timer.specWeekly", "每周{days} {clock}", { days, clock: f[2] || "" });
      }
      case "every": return tx("timer.specEvery", "每隔 {dur}", { dur: dur(f[1]) });
      case "in": return tx("timer.specIn", "{dur}后（一次）", { dur: dur(f[1]) });
      case "at": return tx("timer.specAt", "{date} {time}（一次）", { date: f[1] || "", time: f[2] || "" });
      default: return spec;
    }
  }
  const localStamp = (d) => `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  // The spec the timer form describes, or an error to show.
  function timerSpec(f) {
    const mode = f.dataset.mode, clock = f.clock.value;
    if (["daily", "weekdays", "weekly"].includes(mode) && !/^\d\d:\d\d$/.test(clock)) return { err: tx("timer.errClock", "选一个时间") };
    if (mode === "daily") return { spec: `daily ${clock}` };
    if (mode === "weekdays") return { spec: `weekdays ${clock}` };
    if (mode === "weekly") {
      const days = [...f.querySelectorAll(".tm-days button.on")].map((b) => b.dataset.day);
      return days.length ? { spec: `weekly ${days.join(",")} ${clock}` } : { err: tx("timer.errDays", "选至少一天") };
    }
    if (mode === "every") {
      const n = Math.floor(+f.every_n.value);
      if (!(n >= 1)) return { err: tx("timer.errEvery", "间隔至少 1") };
      const u = f.every_u.value;
      return { spec: u === "d" ? `every ${n * 24}h` : `every ${n}${u}` };
    }
    const at = f.at.value;
    if (!at) return { err: tx("timer.errAt", "选一个日期和时间") };
      if (new Date(at) <= new Date()) return { err: tx("timer.errPast", "这个时间已经过去了") };
    return { spec: `at ${at.replace("T", " ")}` };
  }
  // The 交给 option of a reminder: posted to the main chat when due, Calico is not woken. Never a worker name.
  const TIMER_REMIND = "@remind";
  function syncTimerForm(f) {
    const mode = f.dataset.mode;
    f.querySelectorAll(".tm-mode button").forEach((b) => b.classList.toggle("on", b.dataset.mode === mode));
    f.querySelectorAll("[data-show]").forEach((el) => { el.hidden = !el.dataset.show.split(" ").includes(mode); });
    const r = timerSpec(f), opt = f.target.selectedOptions[0];
    const target = opt?.value ? opt.textContent.replace(/（.*）/, "") : identityDisplayName();
    const sum = f.querySelector(".tm-sum");
    sum.textContent = r.err ? r.err
      : opt?.value === TIMER_REMIND ? tx("timer.sumRemind", "{spec} · 直接提醒你", { spec: describeSpec(r.spec) })
      : tx("timer.sumTo", "{spec} · 交给 {target}", { spec: describeSpec(r.spec), target });
    sum.classList.toggle("err", !!r.err);
  }

  async function closeTimerModal(reason = "cancel") {
    if (!timerModal?.open || timerModal.hasAttribute("data-closing")) return;
    if (__S.pickOpen && timerModal.contains(__S.pickOpen)) closePick();
    if (!supportsTopLayerExit()) {
      timerModal.setAttribute("data-closing", "");
      const anims = timerModal.getAnimations({ subtree: true });
      if (anims.length) {
        await Promise.race([
          Promise.allSettled(anims.map((a) => a.finished)),
          new Promise((r) => setTimeout(r, 240)),
        ]);
      }
      if (!timerModal.hasAttribute("data-closing")) return;
      timerModal.removeAttribute("data-closing");
    }
    if (timerModal.open) timerModal.close(reason);
  }
  // A session's 定时提醒… links it beside the plain text (timerLink): a reminder sends it apart as session_link,
  // any other target gets it after the text. Empty text is the default line.
  let timerLink = "";
  function timerPostBody(spec, text, target, link) {
    const remind = target === TIMER_REMIND;
    text = text || (link ? tx("remind.defaultText", "回来看看这个会话") : "");
    return {
      spec, text: link && !remind ? `${text} ${link}` : text, target: remind ? "" : target,
      kind: remind ? "reminder" : "", owner: "you", ...(link && remind && { session_link: link }),
    };
  }
  // pre: { link } opens a one-off reminder about that session; a form already open is left alone.
  function openTimerModal(pre = null) {
    if (!timerModal || !timerForm || (pre && timerModal.open)) return;
    const soon = new Date(Date.now() + 60 * 60 * 1000); soon.setMinutes(0, 0, 0);
    timerForm.reset();
    timerForm.dataset.mode = "weekdays";
    timerForm.clock.value = "09:00";
    timerForm.every_n.value = "2";
    timerForm.every_u.value = "h";
    timerForm.at.value = localStamp(soon);
    timerForm.text.value = "";
    timerForm.querySelectorAll(".tm-days button").forEach((b, i) => b.classList.toggle("on", i === 0));
    const liveWorkers = (__S.sup.workers || []).filter((w) => !w.ended);
    // data-i18n lets a late identity repaint this label in place (see CalicoI18n.setAssistantName).
    timerForm.target.innerHTML = `<option value="" data-i18n="timer.targetAssistant" data-sub="${esc(tx("timer.targetCalicoSub", "由它决定怎么处理"))}">${esc(tx("timer.targetAssistant", identityDisplayName()))}</option>`
      + `<option value="${TIMER_REMIND}" data-sub="${esc(tx("timer.targetRemindSub", "到点在主对话提醒你，不经过 {assistant}", { assistant: identityDisplayName() }))}">${esc(tx("timer.targetRemind", "直接提醒我"))}</option>`
      + liveWorkers.map((w) => {
        const lbl = workerLabelOf(w);
        const text = lbl && lbl !== w.name ? `${lbl} (${w.name})` : w.name;
        return `<option value="${esc(w.name)}" data-sub="${esc(KIND_LABEL[w.kind] || w.kind)}">${esc(text)}</option>`;
      }).join("");
    timerForm.target.value = "";
    timerLink = pre?.link || "";
    const linkField = $("#tm-link-field");
    if (linkField) linkField.hidden = !timerLink;
    const linkBox = $("#tm-link");
    if (linkBox) linkBox.innerHTML = timerLink ? refPillsHtml(timerLink) : "";
    timerForm.text.required = !timerLink;
    timerForm.text.placeholder = timerLink ? tx("remind.defaultText", "回来看看这个会话") : tx("timer.whatPlaceholder", "例如：检查各个任务的进展，有卡住的告诉我");
    if (pre) {
      timerForm.dataset.mode = "once";
      timerForm.target.value = TIMER_REMIND;
    }
    syncPick(timerForm.every_u);
    syncPick(timerForm.target);
    syncTimerForm(timerForm);
    timerModal.removeAttribute("data-closing");
    if (!timerModal.open) timerModal.showModal();
    const tmBody = timerModal.querySelector(".tm-sheet-body");
    if (tmBody) tmBody.scrollTop = 0;
  }
  if (timerModal && timerForm) {
    $("#tm-modal-close")?.addEventListener("click", () => closeTimerModal("cancel"));
    $("#tm-modal-cancel")?.addEventListener("click", () => closeTimerModal("cancel"));
    bindDrawerSheetDrag(
      timerModal,
      null,
      [timerModal.querySelector(".tm-sheet-head")],
      () => !!timerModal.open && !timerModal.hasAttribute("data-closing") && !__S.pickOpen && !__S.dirCtx,
      () => closeTimerModal("cancel"),
      {
        scrollAreas: [timerModal.querySelector(".tm-sheet-body")],
        isDialog: true,
        handleClickCloses: false,
        slideOutOnDismiss: true,
        fadeRatio: 0.65,
        fadeMin: 200,
      },
    );
    if (!("closedBy" in HTMLDialogElement.prototype)) {
      let pressedOutside = false;
      const outside = (ev) => {
        const r = timerModal.getBoundingClientRect();
        return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
      };
      timerModal.addEventListener("pointerdown", (ev) => { pressedOutside = !__S.pickOpen && !__S.dirCtx && ev.target === timerModal && outside(ev); });
      timerModal.addEventListener("pointerup", (ev) => { if (pressedOutside && !__S.pickOpen && !__S.dirCtx && outside(ev)) closeTimerModal("cancel"); pressedOutside = false; });
    }
    timerModal.addEventListener("cancel", (ev) => {
      if (__S.dirCtx && timerModal.contains(__S.dirCtx.input)) {
        ev.preventDefault();
        closeDirPick(!narrow());
        return;
      }
      if (__S.pickOpen && timerModal.contains(__S.pickOpen)) {
        ev.preventDefault();
        closePick(true);
        return;
      }
      if (!supportsTopLayerExit()) {
        ev.preventDefault();
        closeTimerModal("cancel");
      }
    });
    timerModal.addEventListener("close", () => {
      if (__S.pickOpen && timerModal.contains(__S.pickOpen)) closePick();
      if (__S.dirCtx && timerModal.contains(__S.dirCtx.input)) closeDirPick(false);
      timerModal.returnValue = "";
      timerModal.removeAttribute("data-closing");
    });
    // Timer form: mode, days and quick times are buttons; everything re-describes the spec.
    timerForm.addEventListener("click", (e) => {
      const b = e.target.closest("button[type=button]");
      if (!b || b.id === "tm-modal-close" || b.id === "tm-modal-cancel") return;
      if (b.dataset.mode) timerForm.dataset.mode = b.dataset.mode;
      if (b.dataset.day) b.classList.toggle("on");
      if (b.dataset.at) {
        let d = new Date();
        if (b.dataset.at === "am") { d.setDate(d.getDate() + 1); d.setHours(9, 0, 0, 0); }
        else d = new Date(d.getTime() + +b.dataset.at * 60000);
        timerForm.at.value = localStamp(d);
      }
      syncTimerForm(timerForm);
    });
    timerForm.addEventListener("input", () => syncTimerForm(timerForm));
    timerForm.addEventListener("change", () => syncTimerForm(timerForm));
    timerForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      const r = timerSpec(timerForm);
      if (r.err) { toast(r.err, "attn"); return; }
      const text = timerForm.text.value.trim();
      if (!text && !timerLink) { timerForm.text.focus(); return; }
      const btn = $("#tm-modal-submit");
      if (btn) btn.disabled = true;
      try {
        await api("/api/super/timers", { body: timerPostBody(r.spec, text, timerForm.target.value, timerLink), local: true });
        toast(tx("timer.addedToast", "已添加：{spec}", { spec: describeSpec(r.spec) }));
        await closeTimerModal("ok");
        if (__S.view === "auto") loadAuto();
      } catch (err) {
        toast(err.message, "attn");
      } finally {
        if (btn) btn.disabled = false;
      }
    });
  }

  const TIMERS_ENDED_PAGE = 40;
  let timersEndedLoading = false;
  let activeRenderRoutineRuns = null;
  const TIMER_RUN_STATUS_ZH = {
    running: "运行中",
    replied: "已汇报",
    dispatched: "已派单",
    silent: "静默",
    skipped: "跳过",
    failed: "失败",
    reminded: "已提醒",
  };
  function timerRunStatusLabel(st) {
    const k = String(st || "").trim().toLowerCase();
    return Object.prototype.hasOwnProperty.call(TIMER_RUN_STATUS_ZH, k)
      ? tx("timer.runSt." + k, TIMER_RUN_STATUS_ZH[k])
      : (k || tx("timer.runSt.silent", "静默"));
  }
  function formatTimerRunClock(iso) {
    const d = iso ? new Date(iso) : null;
    if (!d || isNaN(d.getTime())) return "";
    const hm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
    const now = new Date();
    const sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
    return sameDay ? hm : `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${hm}`;
  }
  function renderTimerRunsHTML(runs, key) {
    if (!Array.isArray(runs) || runs.length === 0) return "";
    const shown = runs.slice(0, 10);
    const latest = shown[0] || {};
    const latestSt = String(latest.status || "silent").trim().toLowerCase();
    const latestTime = formatTimerRunClock(latest.fired_at || latest.ended_at);
    const latestStLbl = timerRunStatusLabel(latestSt);
    const lastLabel = latestTime
      ? tx("timer.runLast", "上次 {time} · {status}", { time: latestTime, status: latestStLbl })
      : latestStLbl;
    const isOpen = !!key && timerRunsOpen.has(key);
    const itemsHTML = shown.map((run) => {
      const st = String(run?.status || "silent").trim().toLowerCase();
      const stLbl = timerRunStatusLabel(st);
      const tm = formatTimerRunClock(run?.fired_at || run?.ended_at);
      const entryId = String(run?.entry_id || "").trim();
      const worker = String(run?.worker || "").trim();
      const sumRaw = String(run?.summary || "").replace(/\s+/g, " ").trim();
      const sumText = sumRaw || (st === "dispatched" && worker ? worker : "");
      let linkHTML = "";
      if (entryId) {
        linkHTML = `<button type="button" class="tm-run-link" data-tm-jump-entry="${esc(entryId)}">${esc(tx("timer.runViewReply", "查看回复 ›"))}</button>`;
      } else if (worker && st !== "silent" && st !== "skipped" && st !== "failed") {
        linkHTML = `<button type="button" class="tm-run-link" data-tm-open-worker="${esc(worker)}">${esc(tx("timer.runViewWorker", "看任务 ›"))}</button>`;
      }
      return `<li class="tm-run-item">
        <span class="tm-run-dot is-${esc(st)}" aria-hidden="true"></span>
        <time class="tm-run-time"${run?.fired_at ? ` datetime="${esc(run.fired_at)}"` : ""}>${esc(tm)}</time>
        <span class="tm-run-st is-${esc(st)}">${esc(stLbl)}</span>${sumText ? `
        <span class="tm-run-sum" title="${esc(sumText)}">${esc(sumText)}</span>` : ""}${linkHTML ? `
        ${linkHTML}` : ""}
      </li>`;
    }).join("");
    return `<details class="tm-runs" data-tm-runs-key="${esc(key)}"${isOpen ? " open" : ""}>
      <summary class="tm-runs-sum">
        <span class="tm-run-dot is-${esc(latestSt)}" aria-hidden="true"></span>
        <span class="tm-runs-last">${esc(lastLabel)}</span>
        <span class="tm-runs-recent">${esc(tx("timer.runsRecent", "近 {n} 次", { n: shown.length }))}<span class="tm-runs-chev" aria-hidden="true"></span></span>
      </summary>
      <ul class="tm-runs-list">${itemsHTML}</ul>
    </details>`;
  }
  function openEntryFromAnywhere(entryId) {
    const eid = String(entryId || "").trim();
    if (!eid) return;
    if (__S.view === "calico") {
      jumpToEntry(eid);
      return;
    }
    __S.pendingJumpEntry = eid;
    if (location.hash === "#/calico") {
      route();
    } else {
      location.hash = "#/calico";
      if (__S.view !== "calico") route();
    }
  }
  function renderTimerRowHTML(t) {
    const meta = [
      t.enabled ? tx("timer.nextRun", "下次 {time}", { time: when(t.next_run) }) : t.last_run ? tx("timer.lastRun", "上次 {time}", { time: when(t.last_run) }) : tx("st.ended", "已结束"),
      t.owner ? (t.owner === "you" ? tx("timer.ownerYou", "你设的") : tx("timer.ownerOther", "{owner} 设的", { owner: t.owner === ROUTER ? identityDisplayName() : t.owner })) : "",
    ].filter(Boolean);
    const runsHTML = renderTimerRunsHTML(t.runs, "timer:" + t.id);
    return `<li class="tm-row${t.enabled ? "" : " is-ended"}" data-timer-id="${esc(t.id)}">
      <div class="tm-row-head">
        <span class="sdot ${t.enabled ? "connected" : "disabled"}" aria-hidden="true"></span>
        <b class="tm-spec" title="${esc(t.spec)}">${esc(describeSpec(t.spec))}</b>
        <span class="tm-target-tag">→ ${esc(t.kind === "reminder" ? tx("timer.targetRemind", "直接提醒我") : t.target && t.target !== ROUTER ? t.target : identityDisplayName())}</span>
        <button type="button" class="icon-btn tm-del" data-del-timer="${esc(t.id)}" title="${esc(tx("timer.deleteTitle", "删除定时"))}" aria-label="${esc(tx("timer.deleteTitle", "删除定时"))}">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 7h16M10 11v6M14 11v6M6 7l1 12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-12M9 7V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v3"/></svg>
        </button>
      </div>
      <div class="tm-row-meta">${meta.map((m) => `<span>${esc(m)}</span>`).join('<span class="tm-sep" aria-hidden="true">·</span>')}</div>
      <div class="tm-row-text">${refPillsHtml(t.text)}${t.session_link ? " " + refPillsHtml(t.session_link) : ""}</div>${runsHTML ? `\n      ${runsHTML}` : ""}
    </li>`;
  }
  function timersHTML(ts = [], opts = {}) {
    const idN = (id) => +(/\d+$/.exec(id || "")?.[0] || 0);
    const ms = (s) => { const n = s ? Date.parse(s) : NaN; return n > 0 ? n : NaN; };
    const endMs = (t) => { const l = ms(t.last_run); return isNaN(l) ? ms(t.next_run) : l; };
    const active = ts.filter((t) => t.enabled).sort((a, b) => {
      const ta = ms(a.next_run), tb = ms(b.next_run);
      if (isNaN(ta) !== isNaN(tb)) return isNaN(ta) ? 1 : -1;
      return (ta - tb) || (idN(a.id) - idN(b.id));
    });
    const inlineEnded = ts.filter((t) => !t.enabled).sort((a, b) => {
      const ta = endMs(a), tb = endMs(b);
      if (isNaN(ta) !== isNaN(tb)) return isNaN(ta) ? 1 : -1;
      return (tb - ta) || (idN(b.id) - idN(a.id));
    });
    const endedList = opts.endedLoaded && Array.isArray(opts.endedList) ? opts.endedList : inlineEnded;
    const endedTotal = typeof opts.endedCount === "number" ? Math.max(opts.endedCount, endedList.length) : endedList.length;
    const endedLazy = endedTotal > 0 && endedList.length === 0;
    const endedHasMore = opts.endedHasMore || endedTotal > endedList.length;
    const hasCustomTimers = active.length > 0;
    const recOpen = typeof opts.recommendedOpen === "boolean" ? opts.recommendedOpen : __S.recommendedFoldOpen;
    const prevRenderRoutineRuns = activeRenderRoutineRuns;
    activeRenderRoutineRuns = (opts.routineRuns && typeof opts.routineRuns === "object")
      ? opts.routineRuns
      : (opts.routine_runs && typeof opts.routine_runs === "object" ? opts.routine_runs : null);
    let recSection = "";
    try {
      recSection = recommendedRoutinesHTML(opts.routines, { collapsible: hasCustomTimers, open: recOpen });
    } finally {
      activeRenderRoutineRuns = prevRenderRoutineRuns;
    }
    const customSection = `<h4 class="tm-custom-title">${esc(tx("auto.timersCustomTitle", "自定义定时"))}</h4>
      <div class="tm-bar">
        <span class="tm-bar-stat">${esc(active.length ? tx("timer.activeStat", "启用中 · {n}", { n: active.length }) : tx("timer.barTitle", "定时任务"))}</span>
        <button type="button" class="btn primary small tm-new-btn" id="tm-open-btn" data-act="timer-open">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>
          <span>${esc(tx("timer.modalTitle", "新建定时"))}</span>
        </button>
      </div>
      <div class="card"><ul class="rows">${active.length ? active.map(renderTimerRowHTML).join("") : `<li class="empty-row">${esc(endedTotal ? tx("timer.emptyActiveOnly", "没有启用中的定时") : tx("timer.emptyAll", "还没有定时，点右上角新建"))}</li>`}</ul></div>`;
    const endedSection = endedTotal ? `<details class="mem-done" data-ended-timers${endedLazy ? ' data-ended-lazy="1"' : ""}><summary class="mem-h">${esc(tx("mem.doneTitle", "已结束"))}<span class="muted">${esc(tx("timer.endedCount", "{n} 个", { n: endedTotal }))}</span></summary>
      <div class="card"><ul class="rows tm-ended-list">${endedLazy ? `<li class="empty-row mem-lazy-hint">${esc(tx("timer.endedLazyHint", "展开后加载已结束定时…"))}</li>` : endedList.map(renderTimerRowHTML).join("")}</ul></div>${!endedLazy && endedHasMore ? `<div class="mem-more-row"><button type="button" class="btn small mem-more-btn" data-act="timers-ended-more">${esc(tx("timer.endedLoadMore", "加载更多（已显示 {shown} / {total} 个）", { shown: endedList.length, total: endedTotal }))}</button></div>` : ""}</details>` : "";
    return hasCustomTimers
      ? `${customSection}\n      ${recSection}\n      ${endedSection}`
      : `${recSection}\n      ${customSection}\n      ${endedSection}`;
  }
  async function loadMoreEndedTimers(detailsEl, { reset = false } = {}) {
    if (timersEndedLoading || !autoCache.timers) return;
    timersEndedLoading = true;
    const ul = detailsEl?.querySelector?.(".tm-ended-list");
    const moreBtn = detailsEl?.querySelector?.('[data-act="timers-ended-more"]');
    if (moreBtn) { moreBtn.disabled = true; moreBtn.textContent = tx("common.loading", "加载中…"); }
    else if (reset && ul) { ul.innerHTML = `<li class="empty-row mem-lazy-hint">${esc(tx("common.loading", "加载中…"))}</li>`; }
    const c = autoCache.timers;
    const offset = reset ? 0 : (c.endedList || []).length;
    try {
      const res = await api(`/api/super/timers?ended_only=1&ended_offset=${offset}&ended_limit=${TIMERS_ENDED_PAGE}`);
      const batch = Array.isArray(res?.ended) ? res.ended : [];
      if (reset) {
        c.endedList = batch;
      } else {
        const seen = new Set((c.endedList || []).map((x) => x.id));
        c.endedList = [...(c.endedList || [])];
        for (const it of batch) {
          if (!seen.has(it.id)) { seen.add(it.id); c.endedList.push(it); }
        }
      }
      c.endedCount = Math.max(Number(res?.ended_count) || 0, c.endedList.length);
      c.endedHasMore = !!res?.ended_has_more;
      c.endedLoaded = true;
      if (detailsEl?.isConnected && ul && __S.view === "auto" && __S.autoTab === "timers") {
        detailsEl.removeAttribute("data-ended-lazy");
        ul.innerHTML = c.endedList.map(renderTimerRowHTML).join("") || `<li class="empty-row">${esc(tx("common.empty", "空"))}</li>`;
        gmIn(ul, "is-gm-swap");
        const oldMore = detailsEl.querySelector(".mem-more-row");
        if (oldMore) oldMore.remove();
        if (c.endedHasMore && c.endedCount > c.endedList.length) {
          detailsEl.insertAdjacentHTML("beforeend", `<div class="mem-more-row"><button type="button" class="btn small mem-more-btn" data-act="timers-ended-more">${esc(tx("timer.endedLoadMore", "加载更多（已显示 {shown} / {total} 个）", { shown: c.endedList.length, total: c.endedCount }))}</button></div>`);
        }
        $("#auto-body")._timersSig = computeTimersSig(c);
      }
    } catch (err) {
      if (ul && reset && !(c.endedList || []).length) {
        ul.innerHTML = `<li class="empty-row mem-lazy-hint">${esc(err.message || tx("common.loadFailed", "加载失败"))}</li>`;
      } else {
        toast(err.message || tx("timer.loadFailed", "加载定时失败"), "attn");
      }
    } finally {
      timersEndedLoading = false;
      const btn = detailsEl?.querySelector?.('[data-act="timers-ended-more"]');
      if (btn && autoCache.timers) {
        btn.disabled = false;
        btn.textContent = tx("timer.endedLoadMore", "加载更多（已显示 {shown} / {total} 个）", { shown: (autoCache.timers.endedList || []).length, total: autoCache.timers.endedCount || 0 });
      }
    }
  }

  const RECOMMENDED_ROUTINE_NAMES = new Set([
    "morning_brief_enabled", "morning_brief_at",
    "weekly_review_enabled", "weekly_review_day", "weekly_review_at",
    "stale_follow_enabled", "stale_follow_at",
    "proactive_checkin_enabled", "proactive_checkin_interval",
    "proactive_checkin_start", "proactive_checkin_end", "proactive_checkin_prompt",
  ]);
  const PROACTIVE_INTERVAL_HOURS = [1, 2, 3, 4, 6];
  const RECOMMENDED_TIME_FALLBACK = {
    morning_brief_at: "09:00",
    weekly_review_at: "09:00",
    stale_follow_at: "17:30",
    proactive_checkin_start: "09:00",
    proactive_checkin_end: "22:00",
  };
  let proactiveExtraOpen = false;    // remembers user's session expand choice for proactive window/prompt
  let recommendedDraft = {};        // pending writes keyed by routine
  let recommendedSaveTimer = null;
  let recommendedStateTimer = null;
  let recommendedSaving = false;
  let recommendedQueued = false;

  function recommendedEnabledCount(routines) {
    const r = recommendedRoutinesFrom(routines);
    return (r.morning_brief.enabled ? 1 : 0)
      + (r.weekly_review.enabled ? 1 : 0)
      + (r.stale_follow.enabled ? 1 : 0)
      + (r.proactive_checkin.enabled ? 1 : 0);
  }
  function proactiveCustomizeSummaryText(pc) {
    const start = pc?.start_at || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.start_at;
    const end = pc?.end_at || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.end_at;
    const hasPrompt = String(pc?.prompt || "").trim().length > 0;
    return hasPrompt
      ? tx("set.proactiveCustomizeActive", "时段 {start}–{end} · 已自定义文案", { start, end })
      : tx("set.proactiveCustomize", "时段 {start}–{end} · 自定义时段与文案", { start, end });
  }
  function syncProactiveMeta(root, serverCfg = null) {
    if (!root) return;
    const startEl = root.querySelector?.('[name="proactive_checkin_start"]');
    const endEl = root.querySelector?.('[name="proactive_checkin_end"]');
    const promptEl = root.querySelector?.('[name="proactive_checkin_prompt"]');
    if (serverCfg) {
      if (startEl && document.activeElement !== startEl && serverCfg.start_at) startEl.value = serverCfg.start_at;
      if (endEl && document.activeElement !== endEl && serverCfg.end_at) endEl.value = serverCfg.end_at;
    }
    const metaEl = root.querySelector?.("#routine-proactive-meta");
    if (!metaEl) return;
    const pc = {
      start_at: startEl?.value || serverCfg?.start_at || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.start_at,
      end_at: endEl?.value || serverCfg?.end_at || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.end_at,
      prompt: promptEl ? promptEl.value : (serverCfg?.prompt || ""),
    };
    metaEl.textContent = proactiveCustomizeSummaryText(pc);
  }
  function recommendedMetaText(onCount) {
    return onCount > 0
      ? tx("auto.timersRecOnCount", "已开 {on}/{total}", { on: onCount, total: RECOMMENDED_ROUTINE_TOTAL })
      : tx("auto.timersRecPresets", "{n} 个预设", { n: RECOMMENDED_ROUTINE_TOTAL });
  }
  function syncRecommendedSummaryMeta(root) {
    const metaEl = root?.querySelector?.("#tm-rec-meta");
    if (!metaEl) return;
    const onCount = recommendedEnabledCount(recommendedReadDraft(root));
    metaEl.textContent = recommendedMetaText(onCount);
    metaEl.classList.toggle("is-active", onCount > 0);
  }
  function recommendedReadDraft(root) {
    const val = (name) => root?.querySelector?.(`[name="${name}"]`)?.value ?? "";
    const checked = (name) => !!root?.querySelector?.(`[name="${name}"]`)?.checked;
    const promptVal = String(val("proactive_checkin_prompt") || "").trim();
    const pc = {
      enabled: checked("proactive_checkin_enabled"),
      start_at: val("proactive_checkin_start") || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.start_at,
      end_at: val("proactive_checkin_end") || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.end_at,
      interval_hours: normalizeProactiveIntervalJS(val("proactive_checkin_interval")),
    };
    if (promptVal) pc.prompt = promptVal;
    return {
      morning_brief: { enabled: checked("morning_brief_enabled"), at: val("morning_brief_at") || RECOMMENDED_ROUTINE_DEFAULTS.morning_brief.at },
      weekly_review: {
        enabled: checked("weekly_review_enabled"),
        day: val("weekly_review_day") || RECOMMENDED_ROUTINE_DEFAULTS.weekly_review.day,
        at: val("weekly_review_at") || RECOMMENDED_ROUTINE_DEFAULTS.weekly_review.at,
      },
      stale_follow: { enabled: checked("stale_follow_enabled"), at: val("stale_follow_at") || RECOMMENDED_ROUTINE_DEFAULTS.stale_follow.at },
      proactive_checkin: pc,
    };
  }
  function recommendedSetState(mode, text) {
    const el = document.getElementById("tm-rec-state");
    if (!el) return;
    clearTimeout(recommendedStateTimer);
    if (!mode) {
      el.className = "tm-rec-state";
      el.textContent = "";
      el.hidden = true;
      return;
    }
    el.className = "tm-rec-state " + mode;
    el.textContent = text;
    el.hidden = false;
    if (mode === "saved") {
      recommendedStateTimer = setTimeout(() => {
        if (el.classList.contains("saved")) {
          el.className = "tm-rec-state";
          el.textContent = "";
          el.hidden = true;
        }
      }, 1800);
    }
  }
  function scheduleRecommendedSave(root, name, delayMs = 350) {
    const routine = name.slice(0, name.lastIndexOf("_"));
    recommendedDraft[routine] = recommendedReadDraft(root)[routine];
    clearTimeout(recommendedSaveTimer);
    recommendedSaveTimer = setTimeout(flushRecommendedRoutines, delayMs);
  }
  async function flushRecommendedRoutines() {
    clearTimeout(recommendedSaveTimer);
    if (!Object.keys(recommendedDraft).length) return;
    if (recommendedSaving) { recommendedQueued = true; return; }
    const patch = recommendedDraft;
    recommendedDraft = {};
    recommendedSaving = true;
    recommendedSetState("saving", tx("common.saving", "保存中…"));
    try {
      const res = await patchHubSettings(patch);
      if (res?.settings) {
        __S.recommendedBase = { ...res.settings };
        cacheSettingsData(res, true);
        if (autoCache.timers) autoCache.timers.routines = recommendedRoutinesFrom(res.settings);
        const recRoot = document.getElementById("tm-recommended");
        syncRecommendedSummaryMeta(recRoot);
        const savedProactive = patch.proactive_checkin && !recommendedDraft.proactive_checkin ? res.settings.proactive_checkin : null;
        syncProactiveMeta(recRoot, savedProactive);
      }
      recommendedSetState("saved", tx("common.savedCheck", "✓ 已保存"));
    } catch (err) {
      recommendedDraft = { ...patch, ...recommendedDraft };
      recommendedSetState("error", tx("set.saveErr", "保存失败：{msg}", { msg: err.message }));
      toast(err.message, "attn");
    } finally {
      recommendedSaving = false;
      if (recommendedQueued) {
        recommendedQueued = false;
        flushRecommendedRoutines();
      }
    }
  }

  function recommendedRoutinesHTML(routines, opts = {}) {
    const r = recommendedRoutinesFrom(routines);
    const mb = r.morning_brief, wr = r.weekly_review, sf = r.stale_follow, pc = r.proactive_checkin;
    const dayOpts = ROUTINE_DAYS.map(([k, dk, l]) => `<option value="${k}"${wr.day === k ? " selected" : ""}>${esc(tx(dk, l))}</option>`).join("");
    const intervalChoices = PROACTIVE_INTERVAL_HOURS.includes(pc.interval_hours)
      ? PROACTIVE_INTERVAL_HOURS
      : [...PROACTIVE_INTERVAL_HOURS, pc.interval_hours].sort((a, b) => a - b);
    const intervalOpts = intervalChoices.map((h) => `<option value="${h}"${pc.interval_hours === h ? " selected" : ""}>${esc(tx("set.proactiveEveryHours", "每 {n} 小时", { n: h }))}</option>`).join("");
    const routineRunsMap = (opts.routineRuns && typeof opts.routineRuns === "object")
      ? opts.routineRuns
      : (opts.routine_runs && typeof opts.routine_runs === "object" ? opts.routine_runs : activeRenderRoutineRuns);
    const mbRuns = renderTimerRunsHTML(routineRunsMap?.morning_brief, "routine:morning_brief");
    const wrRuns = renderTimerRunsHTML(routineRunsMap?.weekly_review, "routine:weekly_review");
    const sfRuns = renderTimerRunsHTML(routineRunsMap?.stale_follow, "routine:stale_follow");
    const pcRuns = renderTimerRunsHTML(routineRunsMap?.proactive_checkin, "routine:proactive_checkin");
    const rowsHTML = `<div class="set-routines" aria-label="${esc(tx("set.routinesAria", "官方定时"))}">
        <div class="set-routine-row${mb.enabled ? " is-on" : ""}${mbRuns ? " has-runs" : ""}">
          <div class="set-routine-copy">
            <label class="set-routine-title" for="routine-morning-enabled">${esc(tx("set.morningTitle", "每日晨报"))}</label>
            <small id="routine-morning-desc">${esc(tx("set.morningDesc", "大主线进度 + 近 24h 完工、在跑、待拍板与今日节点，无事零打扰"))}</small>
          </div>
          <div class="set-routine-ctls">
            <input type="time" class="set-routine-time" name="morning_brief_at" value="${esc(mb.at)}" aria-label="${esc(tx("set.morningTimeAria", "每日晨报时间"))}" aria-describedby="routine-morning-desc">
            <input type="checkbox" switch class="set-switch" id="routine-morning-enabled" name="morning_brief_enabled" aria-describedby="routine-morning-desc"${mb.enabled ? " checked" : ""}>
          </div>${mbRuns ? `\n          ${mbRuns}` : ""}
        </div>
        <div class="set-routine-row${wr.enabled ? " is-on" : ""}${wrRuns ? " has-runs" : ""}">
          <div class="set-routine-copy">
            <label class="set-routine-title" for="routine-weekly-enabled">${esc(tx("set.weeklyTitle", "每周复盘"))}</label>
            <small id="routine-weekly-desc">${esc(tx("set.weeklyDesc", "汇总本周主线跃迁、超一周搁置债与下周主攻；与晨报同点自动合并为一条"))}</small>
          </div>
          <div class="set-routine-ctls">
            <select class="set-routine-day" name="weekly_review_day" data-pick="compact" data-title="${esc(tx("set.weeklyDayTitle", "每周复盘日期"))}" aria-label="${esc(tx("set.weeklyDayAria", "每周复盘星期"))}">${dayOpts}</select>
            <input type="time" class="set-routine-time" name="weekly_review_at" value="${esc(wr.at)}" aria-label="${esc(tx("set.weeklyTimeAria", "每周复盘时间"))}" aria-describedby="routine-weekly-desc">
            <input type="checkbox" switch class="set-switch" id="routine-weekly-enabled" name="weekly_review_enabled" aria-describedby="routine-weekly-desc"${wr.enabled ? " checked" : ""}>
          </div>${wrRuns ? `\n          ${wrRuns}` : ""}
        </div>
        <div class="set-routine-row${sf.enabled ? " is-on" : ""}${sfRuns ? " has-runs" : ""}">
          <div class="set-routine-copy">
            <label class="set-routine-title" for="routine-stale-enabled">${esc(tx("set.staleTitle", "滞留事项轻提醒"))}</label>
            <small id="routine-stale-desc">${esc(tx("set.staleDesc", "工作日检查超 24h 待拍板或超 48h 未推进任务，无滞留静默跳过"))}</small>
          </div>
          <div class="set-routine-ctls">
            <span class="set-routine-cadence" aria-hidden="true">${esc(tx("timer.modeWeekdays", "工作日"))}</span>
            <input type="time" class="set-routine-time" name="stale_follow_at" value="${esc(sf.at)}" aria-label="${esc(tx("set.staleTimeAria", "滞留事项轻提醒时间"))}" aria-describedby="routine-stale-desc">
            <input type="checkbox" switch class="set-switch" id="routine-stale-enabled" name="stale_follow_enabled" aria-describedby="routine-stale-desc"${sf.enabled ? " checked" : ""}>
          </div>${sfRuns ? `\n          ${sfRuns}` : ""}
        </div>
        <div class="set-routine-row${pc.enabled ? " is-on" : ""} set-routine-proactive">
          <div class="set-routine-main">
            <div class="set-routine-copy">
              <label class="set-routine-title" for="routine-proactive-enabled">${esc(tx("set.proactiveTitle", "主动参谋"))}</label>
              <small id="routine-proactive-desc">${esc(tx("set.proactiveDesc", "白天定时对照目标与任务轻量巡盘，提炼 1–2 条高价值建议；零新增或刚提过严格静默"))}</small>
            </div>
            <div class="set-routine-ctls">
              <select class="set-routine-day" name="proactive_checkin_interval" data-pick="compact" data-title="${esc(tx("set.proactiveIntervalTitle", "主动参谋巡盘频率"))}" aria-label="${esc(tx("set.proactiveIntervalAria", "主动参谋巡盘频率"))}" aria-describedby="routine-proactive-desc">${intervalOpts}</select>
              <input type="checkbox" switch class="set-switch" id="routine-proactive-enabled" name="proactive_checkin_enabled" aria-describedby="routine-proactive-desc"${pc.enabled ? " checked" : ""}>
            </div>
          </div>
          <details class="set-routine-extra" id="routine-proactive-extra"${proactiveExtraOpen ? " open" : ""}>
            <summary class="set-routine-extra-sum">
              <span id="routine-proactive-meta">${esc(proactiveCustomizeSummaryText(pc))}</span>
            </summary>
            <div class="set-routine-extra-body">
              <div class="set-routine-window">
                <span class="set-routine-sub-lbl">${esc(tx("set.proactiveWindowLabel", "白天时段"))}</span>
                <div class="set-routine-window-ctls">
                  <input type="time" class="set-routine-time" name="proactive_checkin_start" value="${esc(pc.start_at)}" aria-label="${esc(tx("set.proactiveStartAria", "主动参谋开始时间"))}">
                  <span class="set-routine-dash" aria-hidden="true">–</span>
                  <input type="time" class="set-routine-time" name="proactive_checkin_end" value="${esc(pc.end_at)}" aria-label="${esc(tx("set.proactiveEndAria", "主动参谋结束时间"))}">
                </div>
              </div>
              <label class="set-routine-prompt-field">
                <span class="set-routine-sub-lbl">${esc(tx("set.proactivePromptLabel", "自定义巡盘文案（留空用官方模板）"))}</span>
                <textarea class="set-routine-prompt" name="proactive_checkin_prompt" rows="3" placeholder="${esc(tx("set.proactivePromptPh", "留空使用官方默认：对照 memory/okr.md 与 memory/tasks/ 检查就绪或闲置项，并结合近期进展提炼 1–2 条高价值建议；零新增严格静默。"))}" aria-label="${esc(tx("set.proactivePromptAria", "主动参谋自定义巡盘文案"))}">${esc(pc.prompt || "")}</textarea>
              </label>
            </div>
          </details>${pcRuns ? `\n          ${pcRuns}` : ""}
        </div>
      </div>`;
    if (opts.collapsible) {
      const onCount = recommendedEnabledCount(r);
      return `<section class="card set-sec tm-rec is-collapsible" id="tm-recommended" aria-labelledby="tm-rec-title">
      <details class="tm-rec-fold" id="tm-rec-fold"${opts.open ? " open" : ""}>
        <summary class="tm-rec-summary">
          <span class="tm-rec-sum-main">
            <span class="tm-rec-sum-title" id="tm-rec-title">${esc(tx("auto.timersRecTitle", "推荐定时"))}</span>
            <span class="tm-rec-sum-dot" aria-hidden="true">·</span>
            <span class="tm-rec-sum-meta${onCount > 0 ? " is-active" : ""}" id="tm-rec-meta">${esc(recommendedMetaText(onCount))}</span>
          </span>
          <span class="tm-rec-sum-right">
            <span class="tm-rec-state" id="tm-rec-state" role="status" aria-live="polite" hidden></span>
            <span class="tm-rec-sum-hint" aria-hidden="true">
              <span class="tm-rec-hint-open">${esc(tx("auto.timersRecExpand", "展开"))}</span>
              <span class="tm-rec-hint-close">${esc(tx("auto.timersRecCollapse", "收起"))}</span>
            </span>
          </span>
        </summary>
        <div class="tm-rec-body">
          <p class="tm-rec-desc">${esc(tx("auto.timersRecDesc", "官方预设的四条节奏：到点自动巡盘或汇总，没有值得说的事就静默跳过。"))}</p>
          ${rowsHTML}
        </div>
      </details>
    </section>`;
    }
    return `<section class="card set-sec tm-rec" id="tm-recommended" aria-labelledby="tm-rec-title">
      <header class="tm-rec-head">
        <div class="tm-rec-head-row">
          <h4 id="tm-rec-title">${esc(tx("auto.timersRecTitle", "推荐定时"))}</h4>
          <span class="tm-rec-state" id="tm-rec-state" role="status" aria-live="polite" hidden></span>
        </div>
        <p>${esc(tx("auto.timersRecDesc", "官方预设的四条节奏：到点自动巡盘或汇总，没有值得说的事就静默跳过。"))}</p>
      </header>
      ${rowsHTML}
    </section>`;
  }

  // ───────────────────────────── settings: grouped by what they are about
  // Fills a model picker and its effort picker from what that agent offers.
  async function fillModels(form, who) {
    const kindSel = form[who + "_kind"], modelSel = form[who + "_model"], effSel = form[who + "_effort"];
    const effField = effSel.closest("label");
    const machine = who === "worker" && form.worker_machine ? form.worker_machine.value : "";
    const seq = (modelSel._seq = (modelSel._seq || 0) + 1);
    const want = modelSel.dataset.value ?? modelSel.value;
    const key = normModelKind(kindSel.value) + "@" + (machine || "");
    const cachedInfo = modelInfoResolved[key];
    let info = cachedInfo;
    if (!info) {
      modelSel.dataset.loading = "1";
      modelSel.dataset.pendingValue = want || "";
      // Keep the current model label visible while fetching to prevent a "读取中…" flash.
      if (!modelSel.options?.length) {
        modelSel.innerHTML = `<option value="${esc(want || "")}" selected>${esc(want || tx("common.default", "默认"))}</option>`;
        syncPick(modelSel);
      }
      info = await modelsFor(kindSel.value, machine);
      if (seq !== modelSel._seq) return;
      delete modelSel.dataset.loading;
      delete modelSel.dataset.pendingValue;
    }
    const list = [...(info.models || [])];
    if (want && !list.some((m) => m.id === want)) list.unshift({ id: want });
    const dispOf = (m) => friendlyCatalogModelName(m) || m.id;
    const sub = (m, disp) => [disp && disp !== m.id ? m.id : "", m.note && m.note !== m.id && !(disp && m.note.startsWith(disp)) ? m.note : ""].filter(Boolean).join(" · ");
    const defName = defaultModelName(info);
    modelSel.innerHTML = `<option value="" data-sub="${esc(defName ? tx("calico.nowModel", "现在是 {name}", { name: defName }) : tx("calico.agentOwnSetting", "用 agent 自己的设置"))}">${esc(tx("common.default", "默认"))}</option>`
      + list.map((m) => {
        const disp = dispOf(m);
        return `<option value="${esc(m.id)}" data-sub="${esc(sub(m, disp))}" ${m.id === want ? "selected" : ""}>${esc(disp)}</option>`;
      }).join("")
      + `<option value="__custom" data-sub="${esc(tx("set.otherModelSub", "输入列表里没有的模型名"))}">${esc(tx("set.otherModel", "其他…"))}</option>`;
    modelSel.value = want || "";
    delete modelSel.dataset.value;
    syncPick(modelSel);
    const fillEffort = () => {
      const effs = effortsFor(info, kindSel.value, modelSel.value);
      const rawCur = effSel.dataset.value ?? effSel.value;
      const cur = effs.includes(rawCur) ? rawCur : "";
      const defE = effs.includes(info.default_effort) ? info.default_effort : "";
      effSel.innerHTML = `<option value="" data-sub="${esc(defE ? tx("calico.nowModel", "现在是 {name}", { name: EFFORT_LABEL[defE] || defE }) : tx("calico.agentOwnSetting", "用 agent 自己的设置"))}">${esc(tx("common.default", "默认"))}</option>`
        + effs.map((e) => `<option value="${esc(e)}" data-sub="${esc(e)}" ${e === cur ? "selected" : ""}>${esc(EFFORT_LABEL[e] || e)}</option>`).join("");
      effSel.value = cur;
      delete effSel.dataset.value;
      const hide = effs.length === 0;
      effSel.hidden = hide;
      effSel.disabled = hide;
      if (effField) effField.hidden = hide;
      if (hide && __S.pickOpen === effSel) closePick();
      syncPick(effSel);
    };
    fillEffort();
    let chosen = modelSel.value;
    modelSel.onchange = async () => {
      if (modelSel.value === "__custom") {
        // The choice before stays while the name is asked for: the autosave may read the form any time.
        modelSel.value = chosen;
        syncPick(modelSel);
        const kind = kindSel.value, v = await askUser({ icon: "edit", title: tx("set.customModelPrompt", "输入模型名"), text: [tx("set.customModelNote", "照 agent 的 --model 参数写。")],
          input: { placeholder: info.models?.[0]?.id }, ok: tx("set.customModelOk", "使用") });
        // The page may have drawn the form anew meanwhile: the name goes to the one it shows.
        const now = form.isConnected ? form : $("#" + form.id), sel = now?.[who + "_model"];
        if (!v || !sel || now[who + "_kind"].value !== kind) return;
        sel.dataset.value = v; // drawn again with it, as a saved one the list lacks; a list still on its way lands with it too
        await fillModels(now, who);
        now._autoSave?.flush();
        if (who === "router") fillRouterFallback(now);
        return;
      }
      chosen = modelSel.value;
      fillEffort();
      form._autoSave?.flush();
      if (who === "router") fillRouterFallback(form);
    };
  }
  const ROUTER_FALLBACK_SEP = "|";
  function normRouterFallbackKind(k) {
    const s = String(k || "").trim();
    if (s === "agy") return "antigravity";
    if (s === "cursor-agent") return "cursor";
    if (s === "oh-my-pi") return "omp";
    return s;
  }
  function encodeRouterFallback(kind, model) {
    const k = normRouterFallbackKind(kind);
    if (!k) return "";
    return k + ROUTER_FALLBACK_SEP + String(model || "").trim();
  }
  function parseRouterFallback(raw) {
    const s = String(raw || "").trim();
    if (!s) return { kind: "", model: "" };
    const idx = s.indexOf(ROUTER_FALLBACK_SEP);
    if (idx < 0) return { kind: normRouterFallbackKind(s), model: "" };
    const k = normRouterFallbackKind(s.slice(0, idx));
    const m = k ? s.slice(idx + 1).trim() : "";
    return { kind: k, model: m };
  }
  function routerFallbackEngineLabel(kind) {
    const k = normRouterFallbackKind(kind);
    const map = { claude: "Claude", codex: "Codex", antigravity: "Antigravity", cursor: "Cursor", pi: "Pi", omp: "Oh My Pi" };
    if (map[k]) return map[k];
    const eng = (__S.chpEngines || []).find((e) => e && normRouterFallbackKind(e.kind) === k);
    if (eng && eng.label) return eng.label;
    return pluginLabelOf(k) || k;
  }
  function routerFallbackGlyph(kind) {
    const k = normRouterFallbackKind(kind);
    if (k === "antigravity") return "agy";
    if (k === "claude" || k === "codex" || k === "cursor" || k === "pi" || k === "omp") return k;
    const p = standalonePluginsFor("").find((x) => x.id === k);
    return p ? pluginGlyphKey(p) : inferBrandGlyphKey(k) || "plugin";
  }
  function formatRouterFallbackLabel(kind, model) {
    const k = normRouterFallbackKind(kind);
    if (!k) return tx("set.routerFallbackOff", "不自动切换（问我再切）");
    const eng = routerFallbackEngineLabel(k);
    const m = String(model || "").trim();
    const dispM = m ? (typeof friendlyModelDisplay === "function" ? friendlyModelDisplay(m, { kind: k, keepEffortInName: true }).name || m : m) : "";
    return dispM ? `${eng} · ${dispM}` : `${eng} · ${tx("set.routerFallbackDefaultModel", "默认模型")}`;
  }
  function routerFallbackModelBaseKey(raw) {
    let s = String(raw || "").trim();
    if (!s) return "";
    if (s.includes("/") && !/\s\/\s/.test(s)) {
      const parts = s.split("/").filter(Boolean);
      if (parts.length >= 2) s = parts[parts.length - 1];
    }
    s = s.replace(/\[[^\]]*\]/g, " ").trim();
    for (let i = 0; i < 6; i++) {
      const prev = s;
      s = s.replace(/\s*\((off|none|minimal|low|medium|high|xhigh|max|ultra|auto|thinking)\)\s*$/i, "").trim();
      const tm = s.match(/[-:_](off|none|minimal|low|medium|high|xhigh|max|ultra|auto|thinking)$/i);
      if (tm && tm.index > 0) s = s.slice(0, tm.index).trim();
      if (s === prev) break;
    }
    return s
      .toLowerCase()
      .replace(/[\s._:]+/g, "-")
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/-+/g, "-")
      .replace(/^-|-$/g, "");
  }
  async function fillRouterFallback(form) {
    const fbSel = form && form.router_fallback;
    if (!fbSel) return;
    const seq = (fbSel._seq = (fbSel._seq || 0) + 1);
    const wantRaw = fbSel.dataset.value !== undefined ? fbSel.dataset.value : fbSel.value;
    const want = String(wantRaw || "");
    const curKind = normRouterFallbackKind(form.router_kind ? form.router_kind.value : (__S.latestSettingsBase?.router_kind || "claude"));
    const curModel = form.router_model && form.router_model.dataset.loading !== "1"
      ? (form.router_model.value === "__custom" ? "" : String(form.router_model.value || "").trim())
      : String(form.router_model?.dataset.pendingValue ?? __S.latestSettingsBase?.router_model ?? "").trim();

    const curInfoCached = modelInfoResolved[normModelKind(curKind) + "@"];
    let enginesRes, curModelsInfo;
    if (__S.chpEnginesLoaded && Array.isArray(__S.chpEngines) && curInfoCached) {
      enginesRes = __S.chpEngines;
      curModelsInfo = curInfoCached;
    } else {
      fbSel.dataset.loading = "1";
      fbSel.dataset.pendingValue = want;
      [enginesRes, curModelsInfo] = await Promise.all([
        (__S.chpEnginesLoaded && Array.isArray(__S.chpEngines) ? Promise.resolve(__S.chpEngines) : api("/api/super/engines").then((d) => {
          if (d && Array.isArray(d.engines)) { __S.chpEngines = d.engines; __S.chpEnginesLoaded = true; }
          return __S.chpEngines || [];
        }).catch(() => __S.chpEngines || [])),
        modelsFor(curKind, "").catch(() => ({ models: [] })),
      ]);
      if (seq !== fbSel._seq || !fbSel.isConnected) return;
      delete fbSel.dataset.loading;
      delete fbSel.dataset.pendingValue;
    }

    const seenVals = new Set([""]);
    const offLabel = tx("set.routerFallbackOff", "不自动切换（问我再切）");
    const offSub = tx("set.routerFallbackOffSub", "额度用完时在对话里给出 2–3 个一键切换选项");
    const defModelText = tx("set.routerFallbackDefaultModel", "默认模型");
    let html = `<option value="" data-sub="${esc(offSub)}" ${want === "" ? "selected" : ""}>${esc(offLabel)}</option>`;

    // Group 1: same-engine alternative models (excluding same-baseModel thinking variants).
    const sameOpts = [];
    const curGlyph = routerFallbackGlyph(curKind);
    const curEngLabel = routerFallbackEngineLabel(curKind);
    const curDefaultModel = String(curModelsInfo?.default || "").trim();
    const curDefaultBase = routerFallbackModelBaseKey(curDefaultModel);
    const curBase = routerFallbackModelBaseKey(curModel || curDefaultModel);
    const seenBaseModels = new Set();
    if (curBase) seenBaseModels.add(curBase);
    if (curModel && (!curDefaultBase || curDefaultBase !== curBase)) {
      const defVal = encodeRouterFallback(curKind, "");
      if (!seenVals.has(defVal)) {
        seenVals.add(defVal);
        sameOpts.push(`<option value="${esc(defVal)}" data-glyph="${esc(curGlyph)}" data-sub="${esc(tx("set.routerFallbackEngineSub", "切至 {engine} 的默认模型", { engine: curEngLabel }))}" ${want === defVal ? "selected" : ""}>${esc(curEngLabel)} · ${esc(defModelText)}</option>`);
      }
    }
    const curList = Array.isArray(curModelsInfo?.models) ? curModelsInfo.models : [];
    for (const m of curList) {
      const mid = String(m && m.id || "").trim();
      if (!mid || mid === curModel) continue;
      const mBase = routerFallbackModelBaseKey(mid) || routerFallbackModelBaseKey(m && m.label);
      if (mBase && seenBaseModels.has(mBase)) continue;
      const val = encodeRouterFallback(curKind, mid);
      if (seenVals.has(val)) continue;
      seenVals.add(val);
      if (mBase) seenBaseModels.add(mBase);
      const disp = friendlyCatalogModelName(m) || mid;
      const sub = disp && disp !== mid ? mid : "";
      sameOpts.push(`<option value="${esc(val)}" data-glyph="${esc(curGlyph)}"${sub ? ` data-sub="${esc(sub)}"` : ""} ${want === val ? "selected" : ""}>${esc(curEngLabel)} · ${esc(disp)}</option>`);
      if (sameOpts.length >= 6) break;
    }
    if (sameOpts.length) {
      html += `<optgroup label="${esc(tx("set.routerFallbackSameGroup", "同引擎其他模型（{engine}）", { engine: curEngLabel }))}">${sameOpts.join("")}</optgroup>`;
    }

    // Group 2: other installed router engines.
    const otherOpts = [];
    const engines = Array.isArray(enginesRes) ? enginesRes : [];
    for (const eng of engines) {
      const ek = normRouterFallbackKind(eng && eng.kind);
      if (!ek || ek === curKind) continue;
      const val = encodeRouterFallback(ek, "");
      if (seenVals.has(val)) continue;
      seenVals.add(val);
      const elbl = (eng.label || routerFallbackEngineLabel(ek));
      otherOpts.push(`<option value="${esc(val)}" data-glyph="${esc(routerFallbackGlyph(ek))}" data-sub="${esc(tx("set.routerFallbackEngineSub", "切至 {engine} 的默认模型", { engine: elbl }))}" ${want === val ? "selected" : ""}>${esc(elbl)} · ${esc(defModelText)}</option>`);
    }
    if (otherOpts.length) {
      html += `<optgroup label="${esc(tx("set.routerFallbackOtherGroup", "其他已装引擎"))}">${otherOpts.join("")}</optgroup>`;
    }

    // Preserve any previously saved custom or cross-engine model selection.
    if (want && !seenVals.has(want)) {
      const parsed = parseRouterFallback(want);
      if (parsed.kind) {
        html += `<option value="${esc(want)}" data-glyph="${esc(routerFallbackGlyph(parsed.kind))}" selected>${esc(formatRouterFallbackLabel(parsed.kind, parsed.model))}</option>`;
      }
    }

    fbSel.innerHTML = html;
    fbSel.value = want;
    delete fbSel.dataset.value;
    syncPick(fbSel);
  }
  function routerFallbackFieldHTML(s) {
    const curKind = normRouterFallbackKind(s.router_fallback_kind || "");
    const curModel = curKind ? String(s.router_fallback_model || "").trim() : "";
    const curVal = encodeRouterFallback(curKind, curModel);
    const curLabel = formatRouterFallbackLabel(curKind, curModel);
    return `<div class="set-fallback-row">
      <div class="set-fallback-copy">
        <label class="set-fallback-label" for="set-router-fallback">${esc(tx("set.routerFallbackLabel", "备用模型"))}</label>
        <small id="set-router-fallback-help">${esc(tx("set.routerFallbackHelp", "额度用完时自动无损切换并续跑，不改主模型"))}</small>
      </div>
      <div class="set-fallback-ctl">
        <select id="set-router-fallback" name="router_fallback" data-pick="compact" data-title="${esc(tx("set.routerFallbackTitle", "额度耗尽时的备用模型"))}" data-value="${esc(curVal)}" aria-describedby="set-router-fallback-help"><option value="${esc(curVal)}" selected>${esc(curLabel)}</option></select>
      </div>
    </div>`;
  }
  const ENGINE_CMD_TOKEN_RE = /^[A-Za-z0-9._/~+@:-]{1,240}$/;
  const ENGINE_ENV_KEY_RE = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;
  function formatOverrideEnvLines(env) {
    if (!env || typeof env !== "object") return "";
    return Object.keys(env).sort().map((k) => `${k}=${env[k] ?? ""}`).join("\n");
  }
  function parseOverrideEnvLines(raw) {
    const out = {};
    const lines = String(raw || "").split(/\r?\n/);
    for (const line of lines) {
      const t = line.trim();
      if (!t || t.startsWith("#")) continue;
      const idx = t.indexOf("=");
      if (idx <= 0) return { env: null, error: tx("set.engineOverrideEnvErr", "环境变量请按每行 KEY=VALUE 填写") };
      const k = t.slice(0, idx).trim();
      const v = t.slice(idx + 1);
      if (!ENGINE_ENV_KEY_RE.test(k)) {
        return { env: null, error: tx("set.engineOverrideEnvKeyErr", "环境变量名不合法：{key}", { key: k }) };
      }
      out[k] = v;
    }
    return { env: Object.keys(out).length ? out : undefined, error: "" };
  }
  function validateOverrideCommandInput(raw) {
    const cmd = String(raw || "").trim();
    if (!cmd) return "";
    if (!ENGINE_CMD_TOKEN_RE.test(cmd)) {
      return tx("set.engineOverrideCmdErr", "命令需为单个可执行名或路径（不含空格或 shell 特殊符号），固定参数请填在下方参数栏");
    }
    return "";
  }
  function syncOverrideFieldError(el, errMsg) {
    if (!el) return;
    const errId = el.dataset?.error || "";
    const errEl = errId ? document.getElementById(errId) : null;
    const ids = (el.getAttribute("aria-describedby") || "").split(/\s+/).filter((id) => id && id !== errId);
    if (errMsg) {
      el.setAttribute("aria-invalid", "true");
      if (errId) ids.push(errId);
      if (errEl) { errEl.textContent = errMsg; errEl.hidden = false; }
    } else {
      el.setAttribute("aria-invalid", "false");
      if (errEl) { errEl.textContent = ""; errEl.hidden = true; }
    }
    if (ids.length) el.setAttribute("aria-describedby", ids.join(" "));
    else el.removeAttribute("aria-describedby");
  }
  function readEngineOverridesFromForm(form, fallback) {
    let hasAnyControl = false;
    for (const [k] of ENGINE_OVERRIDE_ROWS) {
      if (form && form["engine_override_cmd_" + k]) { hasAnyControl = true; break; }
    }
    if (!hasAnyControl) return { value: fallback, valid: true };
    const out = {};
    // Preserve overrides for non-UI built-in kinds (e.g. set via API) cleanly.
    const uiKeys = new Set(ENGINE_OVERRIDE_ROWS.map(([k]) => k));
    if (fallback && typeof fallback === "object") {
      for (const [k, v] of Object.entries(fallback)) {
        if (!uiKeys.has(k) && v && v.command) out[k] = v;
      }
    }
    let valid = true;
    for (const [k] of ENGINE_OVERRIDE_ROWS) {
      const cmdEl = form["engine_override_cmd_" + k];
      const argsEl = form["engine_override_args_" + k];
      const envEl = form["engine_override_env_" + k];
      const detEl = form["engine_override_detect_" + k];
      const cmd = String(cmdEl?.value || "").trim();
      const args = String(argsEl?.value || "").split(/\s+/).filter(Boolean);
      const envParsed = parseOverrideEnvLines(envEl?.value || "");
      const detectAs = String(detEl?.value || "").trim();
      if (!cmd && !args.length && !envParsed.env && !envParsed.error) continue;
      if (!cmd) {
        valid = false;
        continue;
      }
      if (validateOverrideCommandInput(cmd)) {
        valid = false;
        continue;
      }
      if (envParsed.error) {
        valid = false;
        continue;
      }
      const entry = { command: cmd };
      if (args.length) entry.args = args;
      if (envParsed.env) entry.env = envParsed.env;
      if (detectAs) entry.detect_as = detectAs;
      out[k] = entry;
    }
    return { value: Object.keys(out).length ? out : undefined, valid };
  }
  function localPluginsListHTML() {
    const rec = pluginCatalogByMachine.get("") || { dir: "~/.calico/agents", plugins: [], errors: [] };
    const plugins = Array.isArray(rec.plugins) ? rec.plugins : [];
    const errs = Array.isArray(rec.errors) ? rec.errors : [];
    const rowsHtml = plugins.length
      ? `<ul class="eng-plugin-list">${plugins.map((p) => {
        const proto = String(p.protocol || "acp").toUpperCase();
        const roleTag = p.builtin_override ? tx("set.enginePluginOverrideTag", "命令覆盖") : proto;
        const metaParts = [p.command];
        if (p.default_model) metaParts.push(p.default_model);
        if (p.source_file) metaParts.push(p.source_file);
        const statusTitle = p.installed
          ? tx("set.enginePluginReady", "已就绪：{bin}", { bin: p.resolved_bin || p.command })
          : tx("set.enginePluginMissing", "未找到命令：{cmd}", { cmd: p.command });
        return `<li class="eng-plugin-row${p.installed ? "" : " is-missing"}">
          <span class="dot sm ${p.installed ? "online" : "offline"}" title="${esc(statusTitle)}" aria-hidden="true"></span>
          <div class="eng-plugin-copy">
            <div class="eng-plugin-head">
              <span class="eng-plugin-name">${esc(p.label || p.id)}</span>
              <code class="eng-plugin-id">${esc(p.id)}</code>
              <span class="eng-plugin-tag">${esc(roleTag)}</span>
            </div>
            <small class="eng-plugin-meta mono">${esc(metaParts.filter(Boolean).join(" · "))}</small>
          </div>
          <span class="eng-plugin-state">${esc(p.installed ? tx("set.enginePluginStatusOk", "可用") : tx("set.enginePluginStatusMissing", "未找到命令"))}</span>
        </li>`;
      }).join("")}</ul>`
      : `<p class="eng-plugin-empty">${tx("set.enginePluginEmptyHtml", "将 <code>*.json</code> 放入 <code>{dir}</code> 即可接入本地 ACP / TUI 引擎。", { dir: esc(rec.dir || "~/.calico/agents") })}</p>`;
    const errHtml = errs.length
      ? `<div class="eng-plugin-errs" role="alert">${errs.map((e) => `<div><code>${esc(e.file)}</code>：${esc(e.error)}</div>`).join("")}</div>`
      : "";
    return rowsHtml + errHtml;
  }

  function createSettingsAutoSaver(form, initial) {
    const base = initial || {};
    let saving = false, queued = false, debounceTimer = null, statusTimer = null;
    const statusEl = () => form.querySelector?.(".set-save-state") || $("#settings-save-state", form);
    const setStatus = (mode, text) => {
      const el = statusEl();
      if (!el) return;
      clearTimeout(statusTimer);
      if (!mode) {
        el.className = "set-save-state";
        el.textContent = "";
        el.hidden = true;
        return;
      }
      el.className = "toast set-save-state " + mode;
      el.innerHTML = (mode === "saving" ? "" : `<span class="toast-ic" aria-hidden="true">${mode === "saved" ? TOAST_OK : TOAST_WARN}</span>`) + `<span class="toast-msg">${esc(text)}</span>`;
      el.hidden = false;
      if (mode === "saved") {
        statusTimer = setTimeout(() => {
          if (el.classList.contains("saved")) {
            el.className = "set-save-state";
            el.textContent = "";
            el.hidden = true;
          }
        }, 1800);
      }
    };
    const readModel = (sel, fallback) => {
      if (!sel) return fallback || "";
      if (sel.dataset.loading === "1") return sel.dataset.pendingValue ?? (fallback || "");
      return sel.value === "__custom" ? "" : sel.value;
    };
    const readEffort = (sel, fallback) => {
      if (!sel) return fallback || "";
      if (sel.disabled) return "";
      return sel.dataset.value ?? sel.value;
    };
    const readNum = (input, fallback, minVal) => {
      const raw = input?.value?.trim();
      if (raw === "" || raw == null) return fallback;
      const n = Number(raw);
      return Number.isFinite(n) && n >= minVal ? n : fallback;
    };
    const readFallback = (sel, baseKind, baseModel) => {
      if (!sel) return { kind: normRouterFallbackKind(baseKind || ""), model: String(baseModel || "").trim() };
      const raw = sel.dataset.loading === "1" ? (sel.dataset.pendingValue ?? "") : sel.value;
      return parseRouterFallback(raw);
    };
    const collect = (engineOverrides) => {
      const fb = readFallback(form.router_fallback, base.router_fallback_kind, base.router_fallback_model);
      return {
        router_kind: form.router_kind.value,
        router_args: form.router_args.value.split(/\s+/).filter(Boolean),
        router_model: readModel(form.router_model, base.router_model),
        router_effort: readEffort(form.router_effort, base.router_effort),
        router_fallback_kind: fb.kind,
        router_fallback_model: fb.model,
        worker_kind: form.worker_kind.value,
        worker_cwd: form.worker_cwd.value.trim() || "~",
        worker_model: readModel(form.worker_model, base.worker_model),
        worker_effort: readEffort(form.worker_effort, base.worker_effort),
        worker_machine: form.worker_machine ? form.worker_machine.value : (base.worker_machine || ""),
        reply_chars: readNum(form.reply_chars, base.reply_chars || 0, 0),
        stall_minutes: readNum(form.stall_minutes, base.stall_minutes || 0, 0),
        ...(form.off_duty_h ? { off_duty_minutes: Number(form.off_duty_h.value) * 60 + Number(form.off_duty_m.value) } : {}),
        rotate_pct: Number(form.rotate_pct.value),
        dream_at: form.dream_at.value,
        ...(form.notify_level ? { notify_level: form.notify_level.value } : {}),
        default_web_plugin: form.default_web_plugin ? form.default_web_plugin.value : (base.default_web_plugin || ""),
        paused: form.paused ? form.paused.checked : !!base.paused,
        ask_permissions: form.bypass ? !form.bypass.checked : !!base.ask_permissions,
        engine_overrides: engineOverrides || {},
      };
    };
    let lastSaved = collect(readEngineOverridesFromForm(form, base.engine_overrides).value);

    async function run() {
      if (!form.isConnected) return;
      if (saving) { queued = true; return; }
      const overrides = readEngineOverridesFromForm(form, base.engine_overrides);
      if (!overrides.valid) return;
      const draft = collect(overrides.value);
      // Compare with what this form last displayed or saved, even when another
      // panel has changed the corresponding server values in the meantime.
      const patch = Object.fromEntries(Object.entries(draft).filter(([key, val]) => JSON.stringify(val) !== JSON.stringify(lastSaved[key])));
      if (!Object.keys(patch).length) return;
      for (const who of ["router", "worker"]) {
        if (Object.hasOwn(patch, who + "_kind")) {
          patch[who + "_model"] = draft[who + "_model"];
          patch[who + "_effort"] = draft[who + "_effort"];
        }
      }
      if (Object.hasOwn(patch, "router_fallback_kind") || Object.hasOwn(patch, "router_fallback_model")) {
        patch.router_fallback_kind = draft.router_fallback_kind;
        patch.router_fallback_model = draft.router_fallback_model;
      }
      if (Object.hasOwn(patch, "worker_machine")) patch.worker_cwd = draft.worker_cwd;
      const routerChanged = ["router_kind", "router_model", "router_effort", "ask_permissions", "router_args"]
        .some((key) => Object.hasOwn(patch, key));
      saving = true;
      setStatus("saving", tx("common.saving", "保存中…"));
      try {
        const res = await patchHubSettings(patch);
        lastSaved = draft;
        if (res?.settings) {
          __S.latestSettingsBase = res.settings;
          const merged = cacheSettingsData(res, true);
          const ab = $("#auto-body");
          if (ab && __S.view === "auto" && __S.autoTab === "settings" && ab._renderedTab === "settings") {
            ab._settingsSig = computeSettingsSig(merged);
          }
          const pb = $("#prefs-body");
          if (pb && __S.view === "prefs") {
            pb._prefsSettingsSig = computeSettingsSig(merged);
          }
          chpCancelSettingsRefresh();
          chpSyncSettingsBase(res.settings, __S.sup.router);
          __S.chpPopSig = "";
        }
        __S.chpEnginesLoaded = false;
        __S.chpPendingModelName = "";
        renderTarget(true);
        setStatus("saved", tx("common.saved", "已保存"));
        if (routerChanged && __S.sup.router?.alive) {
          toast(tx("set.savedAutoHandover", "配置已保存，本轮空闲后自动无感生效"));
        }
        // Refresh router state immediately so subtle header status reflects pending auto-handover.
        api("/api/super").then((d) => {
          __S.sup = normSup(d);
          chpHandleLiveRouter(__S.sup.router);
          renderSide();
          renderCalicoHead();
          renderRouterPendingBars();
          if (__S.view === "calico") renderSuper();
        }).catch(() => {});
      } catch (err) {
        setStatus("error", tx("set.saveErr", "保存失败：{msg}", { msg: err.message }));
        toast(err.message, "attn");
      } finally {
        saving = false;
        if (queued) {
          queued = false;
          run();
        }
      }
    }
    return {
      flush() { clearTimeout(debounceTimer); run(); },
      schedule(ms = 500) {
        clearTimeout(debounceTimer);
        debounceTimer = setTimeout(() => run(), ms);
      },
    };
  }
  function bindSettings(form) {
    if (!form || form._bound || !form.router_kind || !form.worker_kind) return;
    form._bound = true;
    const saver = (form._autoSave = createSettingsAutoSaver(form, __S.latestSettingsBase));
    renderRouterPendingBars();
    for (const who of ["router", "worker"]) {
      fillModels(form, who);
      form[who + "_kind"].addEventListener("change", () => {
        delete form[who + "_model"].dataset.value;
        delete form[who + "_effort"].dataset.value;
        form[who + "_model"].value = "";
        form[who + "_effort"].value = "";
        fillModels(form, who);
        if (who === "router") fillRouterFallback(form);
        saver.flush();
      });
      form[who + "_effort"].addEventListener("change", () => saver.flush());
    }
    fillRouterFallback(form);
    form.router_fallback?.addEventListener("change", () => saver.flush());
    let prevWorkerMachine = form.worker_machine?.value || "";
    const dirCtrl = enhanceDirInput(form.worker_cwd, {
      getMachine: () => form.worker_machine?.value || "",
      onPick: () => saver.flush(),
    });
    form.worker_machine?.addEventListener("change", () => {
      const nextMachine = form.worker_machine.value;
      const oldInfo = (__S.state.machines || []).find((m) => m.id === prevWorkerMachine);
      const curCwd = form.worker_cwd.value.trim(), rel = oldInfo?.home ? tildeForMachine(curCwd, prevWorkerMachine) : "";
      if (rel.startsWith("~")) { // under the old computer's home, by whole path parts
        form.worker_cwd.value = rel;
      } else if (prevWorkerMachine !== nextMachine && (/^\/Users\//.test(curCwd) || /^\/home\//.test(curCwd) || /^\/data\d+\/home\//.test(curCwd))) {
        form.worker_cwd.value = "~";
      }
      prevWorkerMachine = nextMachine;
      loadAgentPlugins(nextMachine).then(() => {
        if (!form.isConnected || !form.worker_kind) return;
        const curKind = form.worker_kind.value;
        form.worker_kind.innerHTML = settingsWorkerKindOptsHTML(curKind, nextMachine);
        if (![...form.worker_kind.options].some((o) => o.value === curKind)) form.worker_kind.value = "claude";
        syncPick(form.worker_kind);
      }).catch(() => {});
      fillModels(form, "worker");
      dirCtrl?.refresh();
      saver.flush();
    });

    for (const name of ["rotate_pct", "dream_at", "notify_level", "default_web_plugin", "bypass", "paused"]) {
      form[name]?.addEventListener("change", () => saver.flush());
    }
    // 30 minutes to 24 hours: the hour picked says which minutes there are.
    form.off_duty_h?.addEventListener("change", () => {
      form.off_duty_m.innerHTML = offDutyMinuteOpts(Number(form.off_duty_h.value), Number(form.off_duty_m.value));
      syncPick(form.off_duty_m);
      saver.flush();
    });
    form.off_duty_m?.addEventListener("change", () => saver.flush());
    if (form.default_web_plugin && !__S.pluginsPayload && typeof fetchAutoPlugins === "function") {
      fetchAutoPlugins().then((plg) => {
        if (!form.isConnected || !form.default_web_plugin || !Array.isArray(plg?.plugins)) return;
        if (__S.pickOpen === form.default_web_plugin) return;
        const cur = form.default_web_plugin.value;
        form.default_web_plugin.innerHTML = settingsDefaultWebPluginOptsHTML(cur);
        form.default_web_plugin.value = cur;
        syncPick(form.default_web_plugin);
      }).catch(() => {});
    }
    // Auto-save text/number inputs (500ms debounce or blur/Enter).
    for (const name of ["router_args", "worker_cwd", "reply_chars", "stall_minutes"]) {
      const el = form[name];
      if (!el) continue;
      el.addEventListener("input", () => saver.schedule(500));
      el.addEventListener("blur", () => {
        if (name === "reply_chars" && (!el.value.trim() || Number(el.value) < 0)) el.value = "0";
        if (name === "stall_minutes" && (!el.value.trim() || Number(el.value) < 0)) el.value = "0";
        saver.flush();
      });
      const elIme = trackIME(el);
      el.addEventListener("keydown", (e) => {
        if (e.key === "Enter") {
          if (isIMEComposing(e, elIme)) return;
          if (isPostCompositionSafariEnter(e, elIme)) { e.preventDefault(); return; }
          e.preventDefault();
          saver.flush();
        }
      });
    }
    form.worker_cwd.addEventListener("change", () => saver.flush());

    // Built-in engine command overrides: validate on blur, auto-save.
    for (const [k] of ENGINE_OVERRIDE_ROWS) {
      const cmdEl = form["engine_override_cmd_" + k];
      const argsEl = form["engine_override_args_" + k];
      const envEl = form["engine_override_env_" + k];
      const detEl = form["engine_override_detect_" + k];
      const validateRow = (announce) => {
        const cmdVal = String(cmdEl?.value || "").trim();
        const hasExtra = !!(String(argsEl?.value || "").trim() || String(envEl?.value || "").trim());
        let cmdErr = validateOverrideCommandInput(cmdVal);
        if (!cmdErr && !cmdVal && hasExtra) {
          cmdErr = tx("set.engineOverrideCmdRequired", "配置参数或环境变量时请先填写启动命令");
        }
        const envErr = parseOverrideEnvLines(envEl?.value || "").error;
        if (announce || !cmdErr) syncOverrideFieldError(cmdEl, cmdErr);
        if (announce || !envErr) syncOverrideFieldError(envEl, envErr);
        return !cmdErr && !envErr;
      };
      for (const el of [cmdEl, argsEl, envEl, detEl]) {
        if (!el) continue;
        el.addEventListener("input", () => {
          if (validateRow(false)) saver.schedule(600);
        });
        el.addEventListener("blur", () => {
          if (validateRow(true)) saver.flush();
        });
        if (el.tagName === "INPUT") {
          const elIme = trackIME(el);
          el.addEventListener("keydown", (e) => {
            if (e.key === "Enter") {
              if (isIMEComposing(e, elIme)) return;
              if (isPostCompositionSafariEnter(e, elIme)) { e.preventDefault(); return; }
              e.preventDefault();
              if (validateRow(true)) saver.flush();
            }
          });
        }
      }
    }
    form.querySelector('[data-act="plugins-reload"]')?.addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true;
      try {
        await loadAgentPlugins("", true);
        __S.chpEnginesLoaded = false;
        const box = form.querySelector("#eng-plugins-box");
        if (box) box.innerHTML = localPluginsListHTML();
        if (form.router_kind) {
          const cur = form.router_kind.value;
          form.router_kind.innerHTML = settingsRouterKindOptsHTML(cur);
          syncPick(form.router_kind);
        }
        fillRouterFallback(form);
        if (form.worker_kind) {
          const cur = form.worker_kind.value;
          const wm = form.worker_machine?.value || "";
          if (wm) await loadAgentPlugins(wm, true);
          form.worker_kind.innerHTML = settingsWorkerKindOptsHTML(cur, wm);
          syncPick(form.worker_kind);
        }
        const ab = $("#auto-body");
        if (ab && autoCache.settings?.data && ab._renderedTab === "settings") {
          ab._settingsPlgSig = computeSettingsPlgSig(autoCache.settings.data);
        }
        renderTarget(true);
        toast(tx("set.enginePluginReloaded", "已刷新本地引擎列表"));
      } finally {
        btn.disabled = false;
      }
    });
  }

  const ROUTINE_DAYS = [
    ["mon", "timer.weekdayMon", "周一"], ["tue", "timer.weekdayTue", "周二"], ["wed", "timer.weekdayWed", "周三"],
    ["thu", "timer.weekdayThu", "周四"], ["fri", "timer.weekdayFri", "周五"], ["sat", "timer.weekdaySat", "周六"], ["sun", "timer.weekdaySun", "周日"],
  ];

  function isEligibleDefaultWebPlugin(p) {
    if (!p || p.readonly || !p.id) return false;
    return Boolean(parseSafePluginProxyUrl(p.web_proxy_url));
  }

  function settingsDefaultWebPluginOptsHTML(curVal) {
    const cur = String(curVal || "").trim().toLowerCase();
    const list = Array.isArray(__S.pluginsPayload?.plugins) ? __S.pluginsPayload.plugins.filter(isEligibleDefaultWebPlugin) : [];
    const opts = [`<option value="" ${!cur ? "selected" : ""}>${esc(tx("set.defaultWebPluginNative", "原生 Calico 界面（默认）"))}</option>`];
    let seenCur = !cur;
    for (const p of list) {
      if (p.id === cur) seenCur = true;
      const proxyPath = parseSafePluginProxyUrl(p.web_proxy_url);
      const stLbl = pluginStateLabel(p);
      const sub = proxyPath ? `${stLbl} · ${proxyPath}` : stLbl;
      const label = p.name && p.name !== p.id ? `${p.name} (${p.id})` : p.id;
      opts.push(`<option value="${esc(p.id)}" data-sub="${esc(sub)}" ${p.id === cur ? "selected" : ""}>${esc(label)}</option>`);
    }
    if (!seenCur && cur) {
      opts.push(`<option value="${esc(cur)}" selected>${esc(tx("set.defaultWebPluginUnavailable", "{id}（当前不可用）", { id: cur }))}</option>`);
    }
    return opts.join("");
  }

  function settingsRouterKindOptsHTML(v) {
    const cur = v === "oh-my-pi" ? "omp" : v === "cursor-agent" ? "cursor" : v;
    const builtins = [["claude", "Claude", "claude"], ["codex", "Codex", "codex"], ["antigravity", "Antigravity", "agy"], ["cursor", "Cursor", "cursor"], ["pi", "Pi", "pi"], ["omp", "Oh My Pi", "omp"]];
    const plugins = standalonePluginsFor("").filter((p) => p.installed || p.id === cur);
    const out = builtins.map(([k, l, g]) => `<option value="${k}" data-glyph="${g}" ${cur === k ? "selected" : ""}>${l}</option>`);
    for (const p of plugins) {
      out.push(`<option value="${esc(p.id)}" data-glyph="${esc(pluginGlyphKey(p))}" ${cur === p.id ? "selected" : ""}>${esc(p.label || p.id)}</option>`);
    }
    return out.join("");
  }
  function settingsWorkerKindOptsHTML(v, machine = "") {
    const cur = v === "oh-my-pi" ? "omp" : v === "cursor-agent" ? "cursor" : v;
    const builtins = [["claude", "Claude", "claude"], ["codex", "Codex", "codex"], ["windows-codex", "Windows Codex", "windows-codex"], ["antigravity", "Antigravity", "agy"], ["doubao", "Doubao", "doubao"], ["cursor", "Cursor", "cursor"], ["pi", "Pi", "pi"], ["omp", "Oh My Pi", "omp"]];
    const plugins = standalonePluginsFor(machine || "");
    const out = builtins.map(([k, l, g]) => `<option value="${k}" data-glyph="${g}" ${cur === k ? "selected" : ""}>${l}</option>`);
    for (const p of plugins) {
      out.push(`<option value="${esc(p.id)}" data-glyph="${esc(pluginGlyphKey(p))}" ${cur === p.id ? "selected" : ""}>${esc(p.label || p.id)}</option>`);
    }
    if (cur && !builtins.some(([k]) => k === cur) && !plugins.some((p) => p.id === cur)) {
      out.push(`<option value="${esc(cur)}" data-glyph="${esc(inferBrandGlyphKey(cur) || "plugin")}" selected>${esc(pluginLabelOf(cur))}</option>`);
    }
    return out.join("");
  }
  function engineOverridesSectionHTML(s) {
    const ovMap = (s && s.engine_overrides && typeof s.engine_overrides === "object") ? s.engine_overrides : {};
    const rows = ENGINE_OVERRIDE_ROWS.map(([k, label, defaultCmd]) => {
      const ov = ovMap[k] || {};
      const fileOv = builtinFileOverrideFor(k, "");
      const cmdVal = ov.command || "";
      const argsVal = Array.isArray(ov.args) ? ov.args.join(" ") : "";
      const envVal = formatOverrideEnvLines(ov.env);
      const detVal = ov.detect_as || "";
      const hasAdv = !!(argsVal || envVal || detVal);
      const badge = cmdVal
        ? `<span class="eng-ov-badge is-custom">${esc(tx("set.engineOverrideCustomTag", "已覆盖"))}</span>`
        : (fileOv ? `<span class="eng-ov-badge">${esc(tx("set.engineOverrideFileTag", "文件：{file}", { file: fileOv.source_file || (k + ".json") }))}</span>` : `<span class="eng-ov-badge">${esc(tx("common.default", "默认"))}</span>`);
      const ph = fileOv
        ? tx("set.engineOverrideFilePh", "当前由文件覆盖：{cmd}（输入可在此接管）", { cmd: fileOv.command })
        : defaultCmd;
      return `<div class="eng-ov-row">
        <div class="eng-ov-main">
          <div class="eng-ov-label-row">
            <label for="eng-ov-cmd-${k}">${esc(label)}</label>
            ${badge}
          </div>
          <input id="eng-ov-cmd-${k}" name="engine_override_cmd_${k}" type="text" class="mono" value="${esc(cmdVal)}" placeholder="${esc(ph)}" aria-invalid="false" data-error="eng-ov-err-${k}" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false">
          <small id="eng-ov-err-${k}" class="eng-ov-err" hidden></small>
        </div>
        <details class="set-adv eng-ov-adv"${hasAdv ? " open" : ""}>
          <summary>${esc(tx("set.engineOverrideAdv", "参数与环境变量"))}</summary>
          <div class="eng-ov-adv-grid">
            <label for="eng-ov-args-${k}">${esc(tx("set.engineOverrideArgs", "固定参数"))}
              <input id="eng-ov-args-${k}" name="engine_override_args_${k}" type="text" class="mono" value="${esc(argsVal)}" placeholder="${esc(tx("set.engineOverrideArgsPh", "例如 --profile team"))}" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false">
            </label>
            <label for="eng-ov-detect-${k}">${esc(tx("set.engineOverrideDetect", "识别提示 (HERDR_AGENT)"))}
              <input id="eng-ov-detect-${k}" name="engine_override_detect_${k}" type="text" class="mono" value="${esc(detVal)}" placeholder="${esc(tx("set.engineOverrideDetectPh", "默认 {kind}，填 none 关闭", { kind: k }))}" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false">
            </label>
            <label class="eng-ov-env-field" for="eng-ov-env-${k}">${esc(tx("set.engineOverrideEnv", "环境变量（每行 KEY=VALUE）"))}
              <textarea id="eng-ov-env-${k}" name="engine_override_env_${k}" rows="2" class="mono" placeholder="API_GATEWAY_URL=https://gateway.example.com" aria-invalid="false" data-error="eng-ov-env-err-${k}" autocomplete="off" autocorrect="off" autocapitalize="none" spellcheck="false">${esc(envVal)}</textarea>
              <small id="eng-ov-env-err-${k}" class="eng-ov-err" hidden></small>
            </label>
          </div>
        </details>
      </div>`;
    }).join("");
    const rec = pluginCatalogByMachine.get("") || { dir: "~/.calico/agents" };
    return `<section class="card set-sec" data-engine-plugins-sec>
        <header>
          <div class="set-head-row">
            <h4>${esc(tx("set.enginesTitle", "本地引擎与命令覆盖"))}</h4>
            <button type="button" class="btn small set-restart-btn" data-act="plugins-reload">${esc(tx("set.enginePluginReload", "刷新"))}</button>
          </div>
          <p>${esc(tx("set.enginesDesc", "为内置引擎指定自定义启动命令或包装脚本，并查看本机已加载的外部插件引擎。"))}</p>
        </header>
        <div class="eng-subsec">
          <div class="eng-subsec-title">${esc(tx("set.engineOverridesTitle", "内置引擎命令覆盖"))}</div>
          <div class="eng-ov-list">${rows}</div>
        </div>
        <div class="eng-subsec eng-subsec-plugins">
          <div class="eng-subsec-head">
            <span class="eng-subsec-title">${esc(tx("set.enginePluginsTitle", "已加载的本地插件"))}</span>
            <code class="eng-dir-pill">${esc(rec.dir || "~/.calico/agents")}</code>
          </div>
          <div id="eng-plugins-box">${localPluginsListHTML()}</div>
        </div>
      </section>`;
  }

  function offDutyMinuteOpts(h, m) {
    const opts = h === 0 ? [30, 45] : h === 24 ? [0] : [0, 15, 30, 45];
    const cur = opts.includes(m) ? m : opts[0];
    return opts.map((v) => `<option value="${v}" ${v === cur ? "selected" : ""}>${v} ${esc(tx("timer.unitMin", "分钟"))}</option>`).join("");
  }
  function offDutyFieldHTML(s) {
    const cur = s.off_duty_minutes || 30, h = Math.floor(cur / 60);
    const hours = Array.from({ length: 25 }, (_, v) => `<option value="${v}" ${v === h ? "selected" : ""}>${v} ${esc(tx("timer.unitHour", "小时"))}</option>`).join("");
    const pick = (name, title, opts) => `<select name="${name}" data-pick="compact" data-title="${esc(title)}" title="${esc(title)}">${opts}</select>`;
    return `<div class="set-field" role="group" aria-label="${esc(tx("set.offDuty", "自动下班时间"))}">${esc(tx("set.offDuty", "自动下班时间"))}<span class="set-dur">`
      + pick("off_duty_h", tx("set.offDutyHours", "自动下班时间：小时"), hours)
      + pick("off_duty_m", tx("set.offDutyMins", "自动下班时间：分钟"), offDutyMinuteOpts(h, cur % 60))
      + `</span><small>${esc(tx("set.offDutyHelp", "看过的会话闲置这么久后移到「下班喵」"))}</small></div>`;
  }
  function settingsCoreSectionsHTML(r) {
    const s = r.settings;
    __S.latestSettingsBase = s;
    const routerKindOpts = (v) => settingsRouterKindOptsHTML(v);
    const workerKindOpts = (v) => settingsWorkerKindOptsHTML(v, s.worker_machine || "");
    const modelPick = (who, kind, model, effort) => {
      const hideEff = kind === "cursor" || kind === "cursor-agent" || ((kind === "antigravity" || kind === "agy") && agyRejectsEffort(model)) || ((kind === "pi" || kind === "omp" || kind === "oh-my-pi") && PI_THINKING_SUFFIX_RE.test((model || "").trim()));
      const eff = hideEff ? "" : (effort || "");
      return `
          <label>${esc(tx("set.model", "模型"))}<select name="${who}_model" data-title="${esc(tx("set.model", "模型"))}" data-value="${esc(model || "")}"><option value="${esc(model || "")}" selected>${esc(model ? (friendlyModelDisplay(model, { kind, keepEffortInName: true }).name || model) : tx("common.default", "默认"))}</option></select></label>
          <label${hideEff ? " hidden" : ""}>${esc(tx("effort.title", "思考强度"))}<select name="${who}_effort" data-pick="compact" data-title="${esc(tx("effort.title", "思考强度"))}" data-value="${esc(eff)}"${hideEff ? " hidden disabled" : ""}><option value="${esc(eff)}" selected>${esc(EFFORT_LABEL[eff] || eff || tx("common.default", "默认"))}</option></select></label>`;
    };
    const localMs = (__S.state.machines || []).filter((m) => !m.hub);
    const many = localMs.length > 1;
    const cwdDisp = tildeForMachine(s.worker_cwd, s.worker_machine || "");
    return {
      routerAndWorker: `
      <section class="card set-sec">
        <header>
          <div class="set-head-row">
            <h4>${esc(tx("set.routerTitle", "Calico 自己"))}</h4>
            <button type="button" class="btn small set-restart-btn" data-act="router-restart" title="${esc(tx("set.routerRestartTitle", "手动重启 Calico（保留记忆与排队消息）"))}">${esc(tx("calico.menuRestart", "重启 Calico"))}</button>
          </div>
          <p>${esc(tx("set.routerDesc", "负责理解、分派与回复，选轻量快速的模型即可。"))}</p>
        </header>
        <div class="set-grid three">
          <label>Agent<select name="router_kind" data-title="${esc(tx("set.routerKindTitle", "Calico 自己用的 agent"))}">${routerKindOpts(s.router_kind)}</select></label>
          ${modelPick("router", s.router_kind, s.router_model, s.router_effort)}
        </div>
        ${routerFallbackFieldHTML(s)}
        <details class="set-adv" ${(s.router_args || []).length ? "open" : ""}><summary>${esc(tx("set.moreArgs", "更多启动参数"))}</summary>
          <label><input name="router_args" class="mono" value="${esc((s.router_args || []).join(" "))}" placeholder="${esc(tx("set.argsPh", "例如 --permission-mode plan"))}" autocorrect="off" autocapitalize="off" spellcheck="false"><small>${tx("set.argsHelpHtml", "原样加在启动命令后面；工作目录 <code>{dir}</code>", { dir: esc(tilde(r.router_dir)) })}</small></label>
        </details>
      </section>

      <section class="card set-sec">
        <header><h4>${esc(tx("set.workerTitle", "派活默认"))}</h4><p>${esc(tx("set.workerDesc", "未特别指定时的默认兜底配置。"))}</p></header>
        <div class="set-grid three">
          <label>Agent<select name="worker_kind" data-title="${esc(tx("set.workerKindTitle", "派活默认用"))}">${workerKindOpts(s.worker_kind)}</select></label>
          ${modelPick("worker", s.worker_kind, s.worker_model, s.worker_effort)}
        </div>
        <div class="set-grid three">
          ${many ? `<label>${esc(tx("set.machine", "电脑"))}<select name="worker_machine" data-title="${esc(tx("set.machineTitle", "派活默认在哪台电脑"))}">${localMs.map((m) => { const alias = String(m.alias || "").trim(); const raw = String(m.name || "").trim(); const sub = alias && raw && raw !== alias ? raw : ""; const suffix = m.local ? tx("common.hubSuffix", "（hub）") : m.online ? "" : tx("common.offlineSuffix", "（离线）"); return `<option value="${esc(m.id)}" data-dot="${m.local || m.online ? "online" : "offline"}"${sub ? ` data-sub="${esc(sub)}"` : ""} ${m.id === (s.worker_machine || "") ? "selected" : ""}>${esc(machineDisplay(m))}${esc(suffix)}</option>`; }).join("")}</select></label>` : ""}
          <label class="${many ? "span2" : "span3"}">${esc(tx("set.cwd", "目录"))}<input name="worker_cwd" class="mono" value="${esc(cwdDisp)}" placeholder="${esc(tx("set.cwdPh", "~ 或输入任意目录路径"))}" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false"></label>
        </div>
        <p class="int-set-note set-worker-chat-hint">${esc(tx("set.workerChatHint", "不同任务想用不同模型？直接在对话里告诉 Calico，说一遍就能记住。"))}</p>
      </section>

      ${engineOverridesSectionHTML(s)}

      <section class="card set-sec">
        <header><h4>${esc(tx("set.memSecTitle", "记忆与会话"))}</h4><p>${esc(tx("set.memSecDesc", "对话超限时自动交接新会话，每天自动整理记忆。"))}</p></header>
        <div class="set-grid">
          <label>${esc(tx("set.rotateLabel", "上下文用到多少时换新会话"))}<select name="rotate_pct" data-pick="compact" data-title="${esc(tx("set.rotateLabel", "上下文用到多少时换新会话"))}">${(() => { const cur = s.rotate_pct || 75; const opts = [50, 60, 70, 75, 80]; if (cur > 0 && !opts.includes(cur)) { opts.push(cur); opts.sort((a, b) => a - b); } opts.push(-1); return opts.map((p) => `<option value="${p}" ${cur === p ? "selected" : ""}>${p < 0 ? esc(tx("common.never", "从不")) : p + "%"}</option>`).join(""); })()}</select><small>${esc(tx("set.rotateHelp", "按当前模型的窗口计算，默认最多用到 272K"))}</small></label>
          <label>${esc(tx("set.dreamLabel", "每天做梦"))}<select name="dream_at" data-pick="compact" data-title="${esc(tx("set.dreamLabel", "每天做梦"))}">${(() => { const cur = s.dream_at || "04:00"; const opts = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, "0") + ":00"); if (cur !== "off" && !opts.includes(cur)) { opts.push(cur); opts.sort(); } opts.push("off"); return opts.map((t) => `<option value="${esc(t)}" ${cur === t ? "selected" : ""}>${t === "off" ? esc(tx("common.off", "不做")) : esc(t)}</option>`).join(""); })()}</select><small>${esc(tx("set.dreamHelp", "当天没有新对话就跳过"))}</small></label>
        </div>
        <p class="int-set-note set-routines-moved">${tx("set.routinesMovedNoteHtml", '每日晨报、每周复盘、滞留事项轻提醒、主动参谋已统一到 <button type="button" data-go-tab="timers">自动化 → 定时</button> 的「推荐定时」分区。')}</p>
        <div class="set-mem-io">
          <div class="set-mem-io-copy">
            <span class="set-mem-io-title">${esc(tx("set.memBackupTitle", "记忆备份与迁移"))}</span>
            <small>${tx("set.memBackupDescHtml", "打包下载全部 <code>.md</code> 记忆，或从 <code>.zip</code> 备份恢复；导入前会自动备份当前记忆。")}</small>
          </div>
          <div class="set-mem-io-acts">
            <button type="button" class="btn small" data-act="mem-export">${esc(tx("set.memExport", "导出记忆"))}</button>
            <button type="button" class="btn small" data-act="mem-import">${esc(tx("set.memImport", "导入记忆"))}</button>
          </div>
        </div>
      </section>`,
      notify: `
      <section class="card set-sec">
        <header><h4>${esc(tx("set.notifyTitle", "通知"))}</h4></header>
        <div class="set-grid">
          <label>${esc(tx("set.notifyWhenLabel", "什么时候推送"))}<select name="notify_level" data-pick="compact" data-title="${esc(tx("set.notifyWhenLabel", "什么时候推送"))}"><option value="quiet" ${s.notify_level === "quiet" ? "selected" : ""} data-sub="${esc(tx("set.notifyQuietSub", "卡住、要你确认、出错"))}">${esc(tx("set.notifyQuiet", "只在需要你时"))}</option><option value="normal" ${s.notify_level === "normal" ? "selected" : ""} data-sub="${esc(tx("set.notifyNormalSub", "外加 Calico 的回复，比如做完事的汇报"))}">${esc(tx("set.notifyNormal", "也推送 Calico 的回复"))}</option></select><small>${esc(tx("set.notifyWhenHelp", "你正开着 Calico 的网页时不推"))}</small></label>
        </div>
        <p class="int-set-note set-notify-channels">${tx("set.notifyChannelsNoteHtml", '飞书 / Webhook 推送渠道统一在 <button type="button" data-go-tab="integrations" data-go-adv="1">自动化 → 接入</button> 的「自定义通知与本地脚本（高级）」中管理。')}</p>
      </section>`,
      other: `
      <section class="card set-sec">
        <header><h4>${esc(tx("set.otherTitle", "其他"))}</h4></header>
        <div class="set-grid">
          <label>${esc(tx("set.replyChars", "聊天回复长度"))}<input name="reply_chars" type="number" min="0" step="20" value="${s.reply_chars > 0 ? s.reply_chars : 0}"><small>${esc(tx("set.replyCharsHelp", "0 表示不设上限（默认简洁，要求详述时自动展开）"))}</small></label>
          <label>${esc(tx("set.stallMins", "多久没进展算卡住"))}<input name="stall_minutes" type="number" min="0" value="${s.stall_minutes}"><small>${esc(tx("set.stallMinsHelp", "分钟；0 表示不检查"))}</small></label>
          ${offDutyFieldHTML(s)}
          <label class="span2">${esc(tx("set.defaultWebPluginLabel", "默认 Web 插件首页"))}<select name="default_web_plugin" data-title="${esc(tx("set.defaultWebPluginLabel", "默认 Web 插件首页"))}">${settingsDefaultWebPluginOptsHTML(s.default_web_plugin)}</select><small>${tx("set.defaultWebPluginHelpHtml", "已登录访问 <code>/</code> 时自动跳转至所选插件；选为默认首页会在 Hub 启动时自动拉起该服务；插件停止或不可达时自动回退原生界面，随时可访问 <code>/?native=1</code> 直达原生首页。")}</small></label>
        </div>
        <label class="check"><input type="checkbox" name="bypass" ${s.ask_permissions ? "" : "checked"}> ${esc(tx("set.bypassLabel", "跳过权限确认：自动执行命令与改文件（新会话与新派 agent 生效）"))}</label>
        <label class="check"><input type="checkbox" name="paused" ${s.paused ? "checked" : ""}> ${esc(tx("set.pausedLabel", "暂停投递：事件照收，先不交给 agent"))}</label>
      </section>`,
    };
  }
  function settingsCalicoHTML(r) {
    const parts = settingsCoreSectionsHTML(r);
    return `<form class="settings" id="prefs-settings-form">
      <span class="set-save-state" role="status" aria-live="polite" hidden></span>
      ${parts.routerAndWorker}
      ${parts.other}
      <details class="card set-sec prefs-maint-card">
        <summary>${esc(tx("calico.head.maintFold", "排障与维护"))}</summary>
        <div class="prefs-maint-acts">
          <button type="button" class="btn small" data-act="router-open">${esc(tx("calico.menuRouterTerm", "查看 Calico 的终端"))}</button>
          <button type="button" class="btn small" data-act="router-restart">${esc(tx("calico.menuRestart", "重启 Calico"))}</button>
          <button type="button" class="btn small" data-act="quota">${esc(tx("calico.menuQuota", "订阅额度"))}</button>
        </div>
      </details>
    </form>`;
  }
  function settingsHTML(r) {
    const parts = settingsCoreSectionsHTML(r);
    return `<form class="settings" id="settings-form">
      <span class="set-save-state" id="settings-save-state" role="status" aria-live="polite" hidden></span>
      ${parts.routerAndWorker}
      ${parts.notify}
      ${parts.other}
      <p class="panel-intro">${tx("set.localPrefsHintHtml", '界面语言、主题、通知渠道与设备连接已统一收进 <a href="#/prefs">设置</a>。')}</p>
    </form>`;
  }

  $("#auto-body").addEventListener("toggle", (e) => {
    const d = e.target;
    if (!d || d.tagName !== "DETAILS") return;
    if (d.id === "tm-rec-fold") {
      __S.recommendedFoldOpen = !!d.open;
      return;
    }
    if (d.id === "routine-proactive-extra") {
      proactiveExtraOpen = !!d.open;
      return;
    }
    if (d.hasAttribute("data-tm-runs-key")) {
      const rk = d.dataset?.tmRunsKey;
      if (rk) {
        if (d.open) timerRunsOpen.add(rk);
        else timerRunsOpen.delete(rk);
      }
      return;
    }
    if (!d.open) return;
    if (d.classList.contains("mem-done") && d.hasAttribute("data-done-lazy")) {
      loadMoreDoneMemory(d, { reset: true });
      return;
    }
    if (d.classList.contains("mem-fold")) {
      hydrateMemoryFold(d);
      return;
    }
    if (d.hasAttribute("data-ended-timers") && d.hasAttribute("data-ended-lazy")) {
      loadMoreEndedTimers(d, { reset: true });
      return;
    }
    if (d.id === "int-adv-fold") {
      loadLarkStatus("#int-adv-lark-who", "integrations", false);
    }
  }, true);

  $("#auto-body").addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target;
    try {
      if (f.classList.contains("mem-edit")) {
        const path = f.closest("[data-path]").dataset.path;
        const text = f.text.value;
        await api("/api/super/memory", { body: { path, text } });
        const byteSize = typeof Blob === "function" ? new Blob([text]).size : text.length;
        memFileCache.set(path, { text, size: byteSize, mod: new Date().toISOString(), title: memTitleFromText(text), preview: memFirstLine(text, "") });
        __S.memEditing = false;
        $("#auto-body")._memSig = "";
        toast(tx("common.saved", "已保存"));
        loadAuto();
      } else if (f.id === "settings-form") {
        f._autoSave?.flush();
      }
    } catch (err) { toast(err.message, "attn"); }
  });

  $("#auto-body").addEventListener("change", async (e) => {
    const recRoot = e.target.closest?.("#tm-recommended");
    if (recRoot && RECOMMENDED_ROUTINE_NAMES.has(e.target.name)) {
      if (e.target.type === "checkbox" && e.target.classList.contains("set-switch")) {
        e.target.closest(".set-routine-row")?.classList.toggle("is-on", e.target.checked);
      }
      syncRecommendedSummaryMeta(recRoot);
      syncProactiveMeta(recRoot);
      scheduleRecommendedSave(recRoot, e.target.name);
      return;
    }
    if (e.target.id === "inbox-thread-filter") {
      selectInboxThread(e.target.value);
      return;
    }
    if (e.target.id === "inbox-sub-add") {
      const worker = e.target.value, thread = e.target.dataset.thread;
      if (!worker || !thread) return;
      try {
        await api("/api/super/subscribe", { body: { worker, thread, off: false } });
        const threadLabel = formatThreadSourceLabel(thread, buildInboxThreadFormatCtx(autoCache.inbox?.triggers, autoCache.inbox?.threads));
        toast(tx("inbox.subbedToast", "已订阅 {worker} → {thread}", { worker, thread: threadLabel }));
        $("#auto-body")._inboxRendered = false;
        loadAuto();
      } catch (err) { toast(err.message, "attn"); }
    }
  });

  // Debounced auto-save when typing custom proactive check-in prompt copy.
  $("#auto-body").addEventListener("input", (e) => {
    if (e.target?.name !== "proactive_checkin_prompt") return;
    const recRoot = e.target.closest?.("#tm-recommended");
    if (!recRoot) return;
    syncProactiveMeta(recRoot);
    scheduleRecommendedSave(recRoot, e.target.name, 600);
  });

  // Empty time fields fall back to routine default clock.
  $("#auto-body").addEventListener("focusout", (e) => {
    const el = e.target;
    if (!el || el.classList?.contains("set-routine-time") !== true) return;
    const root = el.closest?.("#tm-recommended");
    if (!root) return;
    if (!el.value) {
      el.value = RECOMMENDED_TIME_FALLBACK[el.name] || "09:00";
      syncProactiveMeta(root);
      scheduleRecommendedSave(root, el.name);
    }
  });

  $("#auto-body").addEventListener("click", async (e) => {
    const wkLink = e.target.closest('.mem-crew a, a[data-open-worker], a[href^="#/w/"], a[href^="#/p/"], a[href^="#/h/"]');
    if (wkLink && openWorkerFromLink(wkLink, e, "", { allowAnyView: true })) return;
    const inboxBtn = e.target.closest("button[data-inbox-toggle]");
    if (inboxBtn) {
      const row = inboxBtn.closest(".inbox-row");
      if (row) toggleInboxRow(row, inboxBtn.dataset.inboxToggle, { animate: true });
      return;
    }
    const inboxText = e.target.closest(".inbox-row.is-expandable .inbox-text");
    if (inboxText) {
      if (e.target.closest("a, button, input, select, textarea, summary, label")) return;
      if (String(window.getSelection?.()?.toString() || "").length > 0) return;
      const row = inboxText.closest(".inbox-row");
      if (row?.dataset.inboxId) toggleInboxRow(row, row.dataset.inboxId, { animate: true });
      return;
    }
    const t = e.target.closest("button");
    if (!t) return;
    if (t.dataset.goTab) {
      __S.autoTab = normalizeAutoTab(t.dataset.goTab);
      store.set("autoTab", __S.autoTab);
      if (location.hash.startsWith("#/auto?")) replaceHash("#/auto");
      openAuto();
      // Expand and hydrate advanced notifications on Settings jump.
      if (t.dataset.goAdv) {
        const openAdvFold = (tries) => {
          const d = $("#int-adv-fold");
          if (d) {
            d.open = true;
            loadLarkStatus("#int-adv-lark-who", "integrations", false);
          } else if (tries < 25) {
            setTimeout(() => openAdvFold(tries + 1), 100);
          }
        };
        setTimeout(() => openAdvFold(0), 0);
      }
      return;
    }
    if (t.hasAttribute("data-int-cli-hint")) {
      openCliGuideModal();
      return;
    }
    if (t.hasAttribute("data-plugin-install-open")) {
      openPluginInstallModal();
      return;
    }
    if (t.hasAttribute("data-plugin-safe-auto-update")) {
      togglePluginSafeAutoUpdate(t);
      return;
    }
    if (t.hasAttribute("data-plugin-check-updates")) {
      checkAllPluginUpdates();
      return;
    }
    if (t.hasAttribute("data-plugin-update-all")) {
      if (t.getAttribute("aria-disabled") === "true" || t.disabled) return;
      openPluginBatchUpdateModal();
      return;
    }
    if (t.dataset.pluginOpen) {
      openPluginModal(t.dataset.pluginOpen, "overview");
      return;
    }
    if (t.dataset.pluginToggle) {
      e.stopPropagation();
      togglePluginCard(t.dataset.pluginToggle, t);
      return;
    }
    if (t.hasAttribute("data-copy-hook-ai")) {
      const hookOrigin = resolveHookOrigin(__S.intPayload || autoCache.integrations?.intData);
      const prompt = tx("int.advScriptPrompt", "帮我把本地脚本 / CI 事件接入 Calico Webhook（密钥通过环境变量 CALICO_HOOK_KEY 注入）：POST {origin}/hooks/<source>?key=$CALICO_HOOK_KEY", { origin: hookOrigin });
      const ok = await copyText(prompt);
      toast(ok ? tx("int.advScriptPromptCopied", "已复制 AI 接入提示词（密钥已用占位符保护）") : tx("common.copyFailed", "复制失败"), ok ? "ok" : "attn");
      return;
    }
    if (t.dataset.intOpen) {
      openIntModal(t.dataset.intOpen);
      return;
    }
    if (t.dataset.intToggle) {
      e.stopPropagation();
      const kind = t.dataset.intToggle;
      const item = (__S.intPayload?.integrations || []).find((x) => x.kind === kind);
      if (!item) return;
      if (!item.enabled && !item.configured) {
        openIntModal(kind);
        toast(tx("int.needConfigFirst", "请先完成必要配置再开启"));
        return;
      }
      const next = !item.enabled;
      gmSw(t, next, 1);
      try {
        await api(`/api/super/integrations/${encodeURIComponent(kind)}`, { body: { enabled: next } });
        toast(next ? tx("int.enabledToast", "已开启 {name}", { name: locInt(item.name) }) : tx("int.pausedToast", "已暂停 {name}", { name: locInt(item.name) }));
        await loadAuto();
      } catch (err) { gmSw(t, !next, 0); toast(err.message, "attn"); }
      return;
    }
    if (t.hasAttribute("data-int-adv-save")) {
      const url = ($("#int-adv-webhook")?.value || "").trim();
      try {
        const res = await patchHubSettings({ notify_webhook: url });
        cacheSettingsData(res, true);
        toast(url ? tx("int.advWebhookSaved", "已保存通用单向推送地址") : tx("int.advWebhookCleared", "已清空通用单向推送地址"));
        loadAuto();
      } catch (err) { toast(err.message, "attn"); }
      return;
    }
    if (t.hasAttribute("data-int-adv-test")) {
      const url = ($("#int-adv-webhook")?.value || "").trim();
      if (!url) { toast(tx("int.advWebhookEmptyErr", "请先填写推送地址再测试"), "attn"); $("#int-adv-webhook")?.focus(); return; }
      t.disabled = true;
      try {
        const res = await api("/api/super/notify/test", { body: { url } });
        toast(res.message || tx("int.advWebhookTestSent", "测试提醒已发送"));
      } catch (err) { toast(err.message, "attn"); }
      finally { t.disabled = false; }
      return;
    }
    if (t.hasAttribute("data-int-adv-lark")) {
      const next = t.getAttribute("aria-checked") !== "true";
      gmSw(t, next, 1);
      try {
        const res = await patchHubSettings({ notify_lark: next });
        cacheSettingsData(res, true);
        toast(next ? tx("int.advLarkOn", "已开启本机 lark-cli 兜底提醒") : tx("int.advLarkOff", "已关闭本机 lark-cli 兜底提醒"));
        await loadAuto();
      } catch (err) { gmSw(t, !next, 0); toast(err.message, "attn"); }
      return;
    }
    if (t.hasAttribute("data-int-adv-always")) {
      const next = t.getAttribute("aria-checked") !== "true";
      gmSw(t, next, 1);
      try {
        const res = await patchHubSettings({ always_notify: next });
        cacheSettingsData(res, true);
        toast(next ? tx("int.advAlwaysOn", "已开启始终推送") : tx("int.advAlwaysOff", "已关闭始终推送"));
        await loadAuto();
      } catch (err) { gmSw(t, !next, 0); toast(err.message, "attn"); }
      return;
    }
    if (t.dataset.unsubWorker && t.dataset.unsubThread) {
      try {
        await api("/api/super/subscribe", { body: { worker: t.dataset.unsubWorker, thread: t.dataset.unsubThread, off: true } });
        toast(tx("inbox.unsubbedToast", "已取消 {worker} 订阅", { worker: t.dataset.unsubWorker }));
        loadAuto();
      } catch (err) { toast(err.message, "attn"); }
      return;
    }
    if (t.dataset.act === "mem-done-more") {
      const box = t.closest("details.mem-done");
      if (box) loadMoreDoneMemory(box, { reset: false });
      return;
    }
    if (t.dataset.act === "mem-task-state") {
      const path = t.dataset.path || t.closest?.("[data-path]")?.dataset?.path || "";
      const state = t.dataset.targetState || "";
      if (!path || (state !== "active" && state !== "done") || t.disabled) return;
      t.disabled = true;
      try {
        const res = await api("/api/super/memory/task-state", { body: { path, state } });
        const nextPath = res?.path || path;
        memFileCache.delete(path);
        if (nextPath !== path) memFileCache.delete(nextPath);
        if (memDoneState.loaded) {
          if (state === "active") {
            const beforeLen = memDoneState.files.length;
            memDoneState.files = memDoneState.files.filter((x) => x.name !== path);
            if (memDoneState.files.length < beforeLen) {
              memDoneState.total = Math.max(memDoneState.files.length, (Number(memDoneState.total) || 1) - 1);
            }
            if (memDoneState.total <= 0) {
              memDoneState.loaded = false;
              memDoneState.hasMore = false;
            }
          }
          memDoneState.version = "";
        }
        if (__S.memSearchRemote && Array.isArray(__S.memSearchRemote.files)) {
          const hitFile = __S.memSearchRemote.files.find((x) => x.name === path);
          if (hitFile) {
            hitFile.name = nextPath;
            hitFile.mod = new Date().toISOString();
          }
        }
        const autoBody = $("#auto-body");
        if (autoBody) autoBody._memSig = "";
        const nextLabel = nextPath.replace(/^tasks\/(?:done\/)?/, "");
        if (state === "active") {
          toast(res?.renamed
            ? tx("mem.taskRestoredRenamedToast", "已恢复到进行中（重命名为 {name}）", { name: nextLabel })
            : tx("mem.taskRestoredToast", "已恢复到进行中"));
        } else {
          toast(res?.renamed
            ? tx("mem.taskArchivedRenamedToast", "已归档（重命名为 {name}）", { name: nextLabel })
            : tx("mem.taskArchivedToast", "已归档到已结束"));
        }
        await loadAuto();
        if (typeof loadNotebook === "function") loadNotebook(true);
      } catch (err) {
        t.disabled = false;
        toast(err?.message || tx("mem.taskMoveFailed", "切换任务状态失败"), "attn");
      }
      return;
    }
    if (t.dataset.act === "timers-ended-more") {
      const box = t.closest("details[data-ended-timers]");
      if (box) loadMoreEndedTimers(box, { reset: false });
      return;
    }
    if (t.dataset.act === "inbox-routes-toggle") {
      __S.inboxRoutesOpen = !__S.inboxRoutesOpen;
      t.classList.toggle("is-open", __S.inboxRoutesOpen);
      t.setAttribute("aria-expanded", __S.inboxRoutesOpen ? "true" : "false");
      const panel = $("#auto-body")?.querySelector?.("#inbox-routes-panel");
      if (panel) { panel.hidden = !__S.inboxRoutesOpen; if (__S.inboxRoutesOpen) gmIn(panel); }
      return;
    }
    if (t.dataset.inboxPickThread) {
      selectInboxThread(t.dataset.inboxPickThread);
      return;
    }
    if (t.dataset.openFile) {
      openFile(t.dataset.openFile);
      return;
    }
    if (t.dataset.act === "mem-search-clear") {
      setMemoryQuery("", { syncInput: true, focus: true });
      return;
    }
    if (t.dataset.act === "dream-sum-toggle") {
      memDreamExpanded = !memDreamExpanded;
      if (__S.memData) renderMemoryView($("#auto-body"), __S.memData, { preserveOpen: true });
      return;
    }
    if (t.dataset.act === "mem-ins-edit") {
      const box = t.closest("[data-path]");
      if (!box) return;
      const path = box.dataset.path || "instructions.md";
      let file = resolveCachedMemFile(path, "file");
      if (!file || file.summary_only) {
        try { file = await ensureMemFileText(path, "file"); } catch (err) { toast(err.message, "attn"); return; }
      }
      clearMemInsUndo();
      box.open = true;
      __S.memEditing = true;
      const form = ensureMemoryEditForm(box, file?.text || "");
      if (form) { form.hidden = false; gmIn(form); }
      const viewEl = box.querySelector("[data-view]");
      if (viewEl) viewEl.hidden = true;
      const toolsEl = box.querySelector(".mem-tools");
      if (toolsEl) toolsEl.hidden = true;
      const ta = form?.querySelector("textarea") || box.querySelector("textarea");
      if (ta) {
        const sLine = Number(t.dataset.line);
        const eLine = Number(t.dataset.endLine ?? t.dataset.line);
        ta.focus();
        if (Number.isInteger(sLine) && sLine >= 0) {
          const { start, end } = lineRangeOffsets(ta.value, sLine, Number.isInteger(eLine) ? eLine : sLine);
          ta.setSelectionRange?.(start, end);
          const lineH = parseFloat(getComputedStyle(ta).lineHeight) || 21;
          ta.scrollTop = Math.max(0, (sLine - 3) * lineH);
        }
      }
      return;
    }
    if (t.dataset.act === "mem-ins-del") {
      const box = t.closest("[data-path]");
      const path = box?.dataset.path || "instructions.md";
      let file = resolveCachedMemFile(path, "file");
      if (!file || file.summary_only) {
        try { file = await ensureMemFileText(path, "file"); } catch (err) { toast(err.message, "attn"); return; }
      }
      if (!file) return;
      const sLine = Number(t.dataset.line);
      const eLine = Number(t.dataset.endLine ?? t.dataset.line);
      const prevText = file.text || "";
      const nextText = removeInstructionLines(prevText, sLine, eLine);
      if (nextText === prevText) return;
      const rowText = (t.closest(".mem-ins-item")?.querySelector(".mem-ins-text")?.textContent || "").trim();
      const label = rowText.length > 26 ? rowText.slice(0, 26) + "…" : (rowText || tx("mem.insInferredFallback", "该条推断"));
      t.disabled = true;
      try {
        await api("/api/super/memory", { body: { path, text: nextText } });
        clearMemInsUndo();
        memInsUndo = {
          prevText,
          label,
          timer: setTimeout(() => {
            memInsUndo = null;
            if (__S.view === "auto" && __S.autoTab === "memory" && !__S.memEditing && __S.memData) {
              renderMemoryView($("#auto-body"), __S.memData, { preserveOpen: true });
            }
          }, 12000),
        };
        const nextBytes = typeof Blob === "function" ? new Blob([nextText]).size : nextText.length;
        memFileCache.set(path, { text: nextText, size: nextBytes, mod: new Date().toISOString(), title: memTitleFromText(nextText), preview: memFirstLine(nextText, "") });
        const rawEntry = (__S.memData?.files || []).find((x) => x.name === path);
        if (rawEntry) { rawEntry.text = nextText; rawEntry.summary_only = false; }
        file.text = nextText;
        $("#auto-body")._memSig = "";
        toast(tx("common.deletedAndSaved", "已删掉并保存"));
        await loadAuto();
      } catch (err) {
        t.disabled = false;
        toast(err.message, "attn");
      }
      return;
    }
    if (t.dataset.act === "mem-ins-undo") {
      if (!memInsUndo) return;
      const prevText = memInsUndo.prevText;
      t.disabled = true;
      try {
        await api("/api/super/memory", { body: { path: "instructions.md", text: prevText } });
        const prevBytes = typeof Blob === "function" ? new Blob([prevText]).size : prevText.length;
        memFileCache.set("instructions.md", { text: prevText, size: prevBytes, mod: new Date().toISOString(), title: memTitleFromText(prevText), preview: memFirstLine(prevText, "") });
        clearMemInsUndo();
        $("#auto-body")._memSig = "";
        toast(tx("common.restored", "已恢复"));
        await loadAuto();
      } catch (err) {
        t.disabled = false;
        toast(err.message, "attn");
      }
      return;
    }
    if (t.dataset.act === "mem-edit" || t.dataset.act === "mem-cancel") {
      const box = t.closest("[data-path]");
      if (!box) return;
      __S.memEditing = t.dataset.act === "mem-edit";
      if (__S.memEditing) {
        clearMemInsUndo();
        const path = box.dataset.path;
        let file = resolveCachedMemFile(path, "file");
        if (!file || file.summary_only) {
          try { file = await ensureMemFileText(path, "file"); } catch (err) { __S.memEditing = false; toast(err.message, "attn"); return; }
        }
        const form = ensureMemoryEditForm(box, file?.text || "");
        if (form) { form.hidden = false; gmIn(form); }
        const viewEl = box.querySelector("[data-view]");
        if (viewEl) viewEl.hidden = true;
        const toolsEl = box.querySelector(".mem-tools");
        if (toolsEl) toolsEl.hidden = true;
        form?.querySelector("textarea")?.focus();
      } else {
        const form = box.querySelector(".mem-edit");
        if (form) form.hidden = true;
        const viewEl = box.querySelector("[data-view]");
        if (viewEl) { viewEl.hidden = false; gmIn(viewEl); }
        const toolsEl = box.querySelector(".mem-tools");
        if (toolsEl) toolsEl.hidden = false;
        $("#auto-body")._memSig = "";
        loadAuto();
      }
      return;
    }
    if (t.dataset.act === "timer-open") {
      openTimerModal();
      return;
    }
    if (t.dataset.act === "dream-now") {
      t.disabled = true; t.textContent = tx("mem.dreamStarting", "开始中…");
      try { await api("/api/super/dream", { body: {} }); toast(tx("mem.dreamStartedToast", "Calico 去做梦了")); }
      catch (err) { toast(err.message, "attn"); }
      loadAuto();
      return;
    }
    if (t.dataset.act === "mem-export") {
      exportMemoryZipUI(t);
      return;
    }
    if (t.dataset.act === "mem-import") {
      if (memImportFile) {
        memImportFile.value = "";
        memImportFile.click();
      }
      return;
    }
    if (t.dataset.tmJumpEntry) {
      openEntryFromAnywhere(t.dataset.tmJumpEntry);
      return;
    }
    if (t.dataset.tmOpenWorker) {
      openWorkerFromAnywhere({ worker: t.dataset.tmOpenWorker });
      return;
    }
    if (t.dataset.delTimer) {
      await api(`/api/super/timers/${t.dataset.delTimer}/delete`, { method: "POST", body: {} }).catch((err) => toast(err.message));
      loadAuto();
    } else if (t.dataset.copy) {
      await copy(t.dataset.copy); flashCopyButtonOk(t, 1500); toast(tx("common.copied", "已复制"), "ok");
    }
  });

  // ───────────────────────────── memory export / import (ZIP + auto-backup)
  const MEM_IMPORT_MAX = 20 * (1 << 20);
  const memImportModal = $("#mem-import-modal");
  const memImportForm = $("#mem-import-form");
  let memImportPending = null;
  let memImportBusy = false;

  function fmtMemBytes(n) {
    if (!(n >= 0)) return "";
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
    return `${(n / (1024 * 1024)).toFixed(2)} MB`;
  }
  function memZipStamp() {
    const d = new Date();
    const p = (n) => String(n).padStart(2, "0");
    return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`;
  }
  async function exportMemoryZipUI(btn) {
    if (!btn || btn.disabled) return;
    const orig = btn.textContent;
    btn.disabled = true;
    btn.textContent = tx("mem.exporting", "导出中…");
    try {
      const res = await authFetch("/api/memory/export", { credentials: "same-origin", cache: "no-store" });
      if (res.status === 401) {
        showLogin();
        return;
      }
      if (!res.ok) {
        let msg = "";
        try { msg = (await res.json())?.error || ""; } catch {}
        throw new Error(msg || tx("mem.exportFailedHttp", "导出失败（HTTP {status}）", { status: res.status }));
      }
      const cd = res.headers?.get?.("Content-Disposition") || "";
      const m = /filename="([^"]+)"/i.exec(cd);
      const fileName = m?.[1] || `calico-memory-${memZipStamp()}.zip`;
      const cntHdr = res.headers?.get?.("X-Memory-Files");
      const cnt = cntHdr !== null && cntHdr !== "" ? Number(cntHdr) : NaN;
      const blob = await res.blob();
      triggerBlobDownload(blob, fileName);
      toast(Number.isFinite(cnt) ? tx("mem.exportedCount", "已导出 {n} 个记忆文件", { n: cnt }) : tx("mem.exported", "已导出记忆"));
    } catch (err) {
      toast(err.message || tx("mem.exportFailed", "导出失败"), "attn");
    } finally {
      btn.disabled = false;
      btn.textContent = orig;
    }
  }
  function syncMemImportModeUI() {
    if (!memImportForm) return;
    const mode = memImportForm.querySelector('input[name="mode"]:checked')?.value || "merge";
    const sub = $("#mem-io-submit");
    if (sub && !memImportBusy) {
      sub.textContent = mode === "replace" ? tx("mem.importReplaceStart", "覆盖并导入") : tx("mem.importStart", "开始导入");
      sub.classList.toggle("is-danger", mode === "replace");
    }
  }
  function setMemImportError(msg) {
    const el = $("#mem-io-error");
    if (!el) return;
    el.textContent = msg || "";
    el.hidden = !msg;
  }
  async function closeMemImportModal(reason = "cancel") {
    if (!memImportModal?.open || memImportModal.hasAttribute("data-closing")) return;
    if (!supportsTopLayerExit()) {
      memImportModal.setAttribute("data-closing", "");
      const anims = memImportModal.getAnimations({ subtree: true });
      if (anims.length) {
        await Promise.race([
          Promise.allSettled(anims.map((a) => a.finished)),
          new Promise((r) => setTimeout(r, 240)),
        ]);
      }
      if (!memImportModal.hasAttribute("data-closing")) return;
      memImportModal.removeAttribute("data-closing");
    }
    if (memImportModal.open) memImportModal.close(reason);
  }
  function openMemImportModal(file) {
    if (!memImportModal || !memImportForm || !file) return;
    memImportPending = file;
    $("#mem-io-file-name").textContent = file.name;
    $("#mem-io-file-meta").textContent = fmtMemBytes(file.size);
    const mergeRadio = memImportForm.querySelector('input[name="mode"][value="merge"]');
    if (mergeRadio) mergeRadio.checked = true;
    setMemImportError("");
    syncMemImportModeUI();
    memImportModal.removeAttribute("data-closing");
    if (!memImportModal.open) memImportModal.showModal();
    const memBody = memImportModal.querySelector(".mem-io-body");
    if (memBody) memBody.scrollTop = 0;
  }
  if (memImportFile) {
    memImportFile.addEventListener("change", () => {
      const file = memImportFile.files?.[0];
      memImportFile.value = "";
      if (!file) return;
      if (file.size > MEM_IMPORT_MAX) {
        toast(tx("mem.importTooLarge", "压缩包太大了（最多 20 MiB）"), "attn");
        return;
      }
      if (!/\.zip$/i.test(file.name)) {
        toast(tx("mem.importBadType", "请选择 .zip 格式的记忆备份文件"), "attn");
        return;
      }
      openMemImportModal(file);
    });
  }
  if (memImportModal && memImportForm) {
    $("#mem-io-close")?.addEventListener("click", () => { if (!memImportBusy) closeMemImportModal("cancel"); });
    $("#mem-io-cancel")?.addEventListener("click", () => { if (!memImportBusy) closeMemImportModal("cancel"); });
    bindDrawerSheetDrag(
      memImportModal,
      null,
      [memImportModal.querySelector(".mem-io-head")],
      () => !!memImportModal.open && !memImportModal.hasAttribute("data-closing") && !memImportBusy,
      () => { if (!memImportBusy) closeMemImportModal("cancel"); },
      {
        scrollAreas: [memImportModal.querySelector(".mem-io-body")],
        isDialog: true,
        handleClickCloses: false,
        slideOutOnDismiss: true,
        fadeRatio: 0.65,
        fadeMin: 200,
      },
    );
    $("#mem-io-repick")?.addEventListener("click", () => {
      if (memImportBusy || !memImportFile) return;
      memImportFile.value = "";
      memImportFile.click();
    });
    memImportForm.addEventListener("change", (e) => {
      if (e.target?.name === "mode") {
        setMemImportError("");
        syncMemImportModeUI();
      }
    });
    if (!("closedBy" in HTMLDialogElement.prototype)) {
      let pressedOutside = false;
      const outside = (ev) => {
        const r = memImportModal.getBoundingClientRect();
        return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
      };
      memImportModal.addEventListener("pointerdown", (ev) => { pressedOutside = !memImportBusy && ev.target === memImportModal && outside(ev); });
      memImportModal.addEventListener("pointerup", (ev) => { if (pressedOutside && !memImportBusy && outside(ev)) closeMemImportModal("cancel"); pressedOutside = false; });
    }
    memImportModal.addEventListener("cancel", (ev) => {
      if (memImportBusy) {
        ev.preventDefault();
        return;
      }
      if (!supportsTopLayerExit()) {
        ev.preventDefault();
        closeMemImportModal("cancel");
      }
    });
    memImportModal.addEventListener("close", () => {
      memImportModal.returnValue = "";
      memImportModal.removeAttribute("data-closing");
      memImportPending = null;
      setMemImportError("");
    });
    memImportForm.addEventListener("submit", async (e) => {
      e.preventDefault();
      if (memImportBusy || !memImportPending) return;
      const mode = memImportForm.querySelector('input[name="mode"]:checked')?.value === "replace" ? "replace" : "merge";
      const sub = $("#mem-io-submit"), cancel = $("#mem-io-cancel"), closeBtn = $("#mem-io-close"), repick = $("#mem-io-repick");
      memImportBusy = true;
      setMemImportError("");
      if (sub) { sub.disabled = true; sub.textContent = tx("mem.importing", "导入中…"); }
      if (cancel) cancel.disabled = true;
      if (closeBtn) closeBtn.disabled = true;
      if (repick) repick.disabled = true;
      try {
        const fd = new FormData();
        fd.append("file", memImportPending);
        fd.append("mode", mode);
        const res = await authFetch(`/api/memory/import?mode=${encodeURIComponent(mode)}`, {
          method: "POST",
          body: fd,
          credentials: "same-origin",
        });
        if (res.status === 401) {
          memImportBusy = false;
          await closeMemImportModal("cancel");
          showLogin();
          return;
        }
        let data = {};
        let raw = "";
        try {
          raw = await res.text();
          if (raw) data = JSON.parse(raw);
        } catch {}
        if (!res.ok) {
          const msg = data.error || (raw && !/^\s*</.test(raw) ? raw.trim().slice(0, 200) : "") || tx("mem.importFailedHttp", "导入失败（HTTP {status}）", { status: res.status });
          setMemImportError(msg);
          return;
        }
        memImportBusy = false;
        await closeMemImportModal("ok");
        $("#auto-body")._memSig = "";
        const modeLbl = (data.mode || mode) === "replace" ? tx("mem.importModeReplace", "覆盖导入") : tx("mem.importModeMerge", "合并导入");
        const n = Number(data.imported || 0);
        const bak = data.backup ? tx("mem.importBackupSuffix", "（原记忆已备份为 {backup}）", { backup: data.backup }) : "";
        toast(tx("mem.importSuccess", "已{mode} {n} 个记忆文件{backup}", { mode: modeLbl, n, backup: bak }));
        if (__S.view === "auto" && (__S.autoTab === "memory" || __S.autoTab === "integrations")) loadAuto();
      } catch (err) {
        setMemImportError(err.message || tx("mem.importNetErr", "网络异常，请稍后重试"));
      } finally {
        memImportBusy = false;
        if (sub) sub.disabled = false;
        if (cancel) cancel.disabled = false;
        if (closeBtn) closeBtn.disabled = false;
        if (repick) repick.disabled = false;
        syncMemImportModeUI();
      }
    });
  }

  // ───────────────────────────── the inbox list as it scrolls, folds and refreshes
  let inboxObserver = null;
  let inboxObserverGen = 0;
  let inboxLoadingMore = false;
  let inboxLoadMoreRAF = 0;
  let inboxScrollFallbackCleanup = null;
  function hasSelectionInside(root) {
    try {
      const sel = window.getSelection?.();
      if (!sel || !sel.toString()) return false;
      return !!(
        (sel.anchorNode && root.contains(sel.anchorNode))
        || (sel.focusNode && root.contains(sel.focusNode))
      );
    } catch { return false; }
  }
  function captureInboxScrollAnchor(body) {
    if (!body || body.clientHeight <= 0) return null;
    const scrollTop = body.scrollTop;
    if (scrollTop <= 0) return { scrollTop: 0, id: "", offset: 0 };
    const bodyTop = body.getBoundingClientRect().top;
    for (const row of body.querySelectorAll(".inbox-row")) {
      const rect = row.getBoundingClientRect();
      if (rect.bottom > bodyTop + 1) {
        return { scrollTop, id: row.dataset.inboxId || "", offset: rect.top - bodyTop };
      }
    }
    return { scrollTop, id: "", offset: 0 };
  }
  function restoreInboxScrollAnchor(body, anchor) {
    if (!body || !anchor || body.clientHeight <= 0) return;
    if (anchor.id) {
      const row = [...body.querySelectorAll(".inbox-row")].find((el) => el.dataset.inboxId === anchor.id);
      if (row) {
        const bodyTop = body.getBoundingClientRect().top;
        const rowTop = row.getBoundingClientRect().top;
        const target = Math.max(0, body.scrollTop + (rowTop - bodyTop) - anchor.offset);
        markProgrammaticScroll();
        body.scrollTop = target;
        return;
      }
    }
    if (anchor.scrollTop > 0) {
      markProgrammaticScroll();
      body.scrollTop = anchor.scrollTop;
    }
  }
  function syncInboxRow(row) {
    if (!row) return false;
    const id = String(row.dataset?.inboxId || "");
    const textEl = row.querySelector(".inbox-text");
    const btn = row.querySelector(".inbox-toggle");
    if (!id || !textEl || !btn) return false;
    const expanded = inboxExpanded.has(id);
    row.classList.toggle("is-expanded", expanded);
    const truncated = !expanded && textEl.clientHeight > 0 && textEl.scrollHeight > textEl.clientHeight + 1;
    const expandable = expanded || truncated;
    row.classList.toggle("is-expandable", expandable);
    btn.hidden = !expandable;
    btn.setAttribute("aria-expanded", expanded ? "true" : "false");
    const togTxt = expanded ? tx("common.collapse", "收起") : tx("common.expand", "展开");
    btn.setAttribute("aria-label", `${togTxt} #${id}`);
    const lbl = btn.querySelector(".inbox-toggle-lbl");
    if (lbl) lbl.textContent = togTxt;
    return expandable;
  }
  function syncInboxRows(rows) {
    if (!rows || !rows.length) return;
    // Two-phase read-then-write batching prevents O(N) forced synchronous layout thrashing.
    const measured = [];
    for (const row of rows) {
      const id = String(row.dataset?.inboxId || "");
      const textEl = row.querySelector(".inbox-text");
      const btn = row.querySelector(".inbox-toggle");
      if (!id || !textEl || !btn) continue;
      const expanded = inboxExpanded.has(id);
      const truncated = !expanded && textEl.clientHeight > 0 && textEl.scrollHeight > textEl.clientHeight + 1;
      measured.push({ row, id, btn, expanded, expandable: expanded || truncated });
    }
    for (const m of measured) {
      m.row.classList.toggle("is-expanded", m.expanded);
      m.row.classList.toggle("is-expandable", m.expandable);
      m.btn.hidden = !m.expandable;
      m.btn.setAttribute("aria-expanded", m.expanded ? "true" : "false");
      const togTxt = m.expanded ? tx("common.collapse", "收起") : tx("common.expand", "展开");
      m.btn.setAttribute("aria-label", `${togTxt} #${m.id}`);
      const lbl = m.btn.querySelector(".inbox-toggle-lbl");
      if (lbl) lbl.textContent = togTxt;
    }
  }
  function syncInboxOverflow(root = $("#auto-body")) {
    if (!root) return;
    syncInboxRows([...root.querySelectorAll(".inbox-row")]);
  }
  let inboxOverflowRAF = 0;
  function cancelInboxOverflowSync() {
    if (inboxOverflowRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(inboxOverflowRAF);
      inboxOverflowRAF = 0;
    }
  }
  function scheduleInboxOverflowSync(root = $("#auto-body")) {
    if (!root) return;
    cancelInboxOverflowSync();
    const run = () => {
      inboxOverflowRAF = 0;
      if (__S.view === "auto" && __S.autoTab === "inbox") syncInboxOverflow(root);
    };
    if (typeof requestAnimationFrame === "function") {
      inboxOverflowRAF = requestAnimationFrame(run);
    } else {
      run();
    }
  }
  function disconnectInboxObserver() {
    inboxObserverGen++;
    inboxLoadingMore = false;
    cancelInboxOverflowSync();
    if (inboxLoadMoreRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(inboxLoadMoreRAF);
      inboxLoadMoreRAF = 0;
    }
    if (inboxObserver) {
      try { inboxObserver.disconnect(); } catch {}
      inboxObserver = null;
    }
    if (inboxScrollFallbackCleanup) {
      try { inboxScrollFallbackCleanup(); } catch {}
      inboxScrollFallbackCleanup = null;
    }
  }
  function loadMoreInboxRows(body = $("#auto-body")) {
    if (inboxLoadingMore) return false;
    if (!body || __S.view !== "auto" || __S.autoTab !== "inbox" || !autoCache.inbox) return false;
    const shown = filteredInboxTriggers(autoCache.inbox.triggers);
    const gen = inboxObserverGen;
    if (__S.inboxRenderLimit >= shown.length) {
      if (autoCache.inbox.nextBefore) {
        __S.inboxRenderLimit += INBOX_PAGE_SIZE;
        inboxLoadingMore = true;
        loadAuto().finally(() => {
          if (gen === inboxObserverGen) inboxLoadingMore = false;
        });
        return true;
      }
      disconnectInboxObserver();
      return false;
    }
    inboxLoadingMore = true;
    const foot = body.querySelector?.("#inbox-feed-foot");
    if (inboxObserver && foot && typeof inboxObserver.unobserve === "function") {
      try { inboxObserver.unobserve(foot); } catch {}
    }
    const commit = () => {
      inboxLoadMoreRAF = 0;
      if (gen !== inboxObserverGen || __S.view !== "auto" || __S.autoTab !== "inbox" || !autoCache.inbox) {
        inboxLoadingMore = false;
        return;
      }
      const curShown = filteredInboxTriggers(autoCache.inbox.triggers);
      const prevLimit = Math.min(__S.inboxRenderLimit, curShown.length);
      const nextLimit = Math.min(curShown.length, prevLimit + INBOX_PAGE_SIZE);
      if (nextLimit <= prevLimit) {
        inboxLoadingMore = false;
        disconnectInboxObserver();
        return;
      }
      __S.inboxRenderLimit = nextLimit;
      const batch = curShown.slice(prevLimit, nextLimit);
      const ul = body.querySelector?.("#inbox-list");
      if (ul && typeof ul.insertAdjacentHTML === "function" && batch.length) {
        const beforeCount = ul.children ? ul.children.length : 0;
        const fmtCtx = buildInboxThreadFormatCtx(autoCache.inbox.triggers, autoCache.inbox.threads);
        ul.insertAdjacentHTML("beforeend", batch.map((t) => inboxRowHTML(t, fmtCtx)).join(""));
        const added = ul.children ? [...ul.children].slice(beforeCount) : [];
        if (added.length) syncInboxRows(added);
        else syncInboxOverflow(body);
      } else {
        const prevTop = body.scrollTop;
        body.innerHTML = inboxHTML(autoCache.inbox.triggers, autoCache.inbox.threads);
        syncInboxOverflow(body);
        markProgrammaticScroll();
        body.scrollTop = prevTop;
      }
      body._inboxSig = computeInboxSig(autoCache.inbox.triggers, autoCache.inbox.threads);
      const curFoot = body.querySelector?.("#inbox-feed-foot");
      const hasMore = curShown.length > __S.inboxRenderLimit || !!autoCache.inbox.nextBefore;
      if (curFoot) {
        if (hasMore) {
          curFoot.setAttribute?.("data-inbox-sentinel", "more");
          curFoot.dataset.inboxSentinel = "more";
          curFoot.classList.remove("is-done");
          const st = curFoot.querySelector?.(".inbox-feed-status");
          if (st) st.textContent = tx("inbox.loadingMore", "正在加载更多…");
        } else {
          curFoot.removeAttribute?.("data-inbox-sentinel");
          delete curFoot.dataset.inboxSentinel;
          curFoot.classList.add("is-done");
          const st = curFoot.querySelector?.(".inbox-feed-status");
          if (st) st.textContent = tx("inbox.allShown", "已显示全部 {n} 条", { n: curShown.length });
        }
      }
      inboxLoadingMore = false;
      if (hasMore) {
        if (inboxObserver && curFoot && typeof inboxObserver.observe === "function") {
          try { inboxObserver.observe(curFoot); } catch {}
        } else {
          setupInboxInfiniteScroll(body);
        }
      } else {
        disconnectInboxObserver();
      }
    };
    if (typeof requestAnimationFrame === "function") {
      inboxLoadMoreRAF = requestAnimationFrame(commit);
    } else {
      commit();
    }
    return true;
  }
  function setupInboxInfiniteScroll(body = $("#auto-body")) {
    disconnectInboxObserver();
    if (!body || __S.view !== "auto" || __S.autoTab !== "inbox") return;
    const sentinel = body.querySelector?.('[data-inbox-sentinel="more"]');
    if (!sentinel) return;
    const gen = inboxObserverGen;
    if (typeof IntersectionObserver === "function") {
      inboxObserver = new IntersectionObserver((entries) => {
        if (gen !== inboxObserverGen) return;
        if (entries.some((e) => e.isIntersecting)) {
          loadMoreInboxRows(body);
        }
      }, {
        root: body,
        rootMargin: "0px 0px 240px 0px",
        threshold: 0,
      });
      inboxObserver.observe(sentinel);
    } else if (typeof body.addEventListener === "function") {
      const onScroll = () => {
        if (gen !== inboxObserverGen || inboxLoadingMore) return;
        if (body.scrollHeight - body.scrollTop - body.clientHeight <= 240) {
          loadMoreInboxRows(body);
        }
      };
      body.addEventListener("scroll", onScroll, { passive: true });
      inboxScrollFallbackCleanup = () => body.removeEventListener("scroll", onScroll);
      onScroll();
    }
  }
  function selectInboxThread(nextThread) {
    __S.inboxLoadSeq++;
    __S.inboxThread = String(nextThread || "");
    __S.inboxRenderLimit = INBOX_PAGE_SIZE;
    if (__S.inboxThread) __S.inboxRoutesOpen = false;
    const body = $("#auto-body");
    if (!body) return;
    disconnectInboxObserver();
    body._inboxRendered = false;
    if (autoCache.inbox) {
      if (body.scrollTop) {
        markProgrammaticScroll();
        body.scrollTop = 0;
      }
      body._inboxSig = computeInboxSig(autoCache.inbox.triggers, autoCache.inbox.threads);
      body._inboxRendered = true;
      body._renderedTab = "inbox";
      body._tabRendered = true;
      body.innerHTML = inboxHTML(autoCache.inbox.triggers, autoCache.inbox.threads);
      scheduleInboxOverflowSync(body);
      setupInboxInfiniteScroll(body);
    } else {
      loadAuto();
    }
  }
  function toggleInboxRow(row, id, { animate = true } = {}) {
    const key = String(id ?? row?.dataset?.inboxId ?? "");
    if (!row || !key) return false;
    const textEl = row.querySelector(".inbox-text");
    const wasExpanded = inboxExpanded.has(key);
    if (textEl?._inboxAnim) {
      try { textEl._inboxAnim.cancel(); } catch {}
      textEl._inboxAnim = null;
      textEl.style.overflow = "";
    }
    row.classList.remove("is-collapsing");
    const reduceMotion = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const canAnim = animate && !reduceMotion && textEl && typeof textEl.animate === "function";
    const startH = canAnim ? textEl.getBoundingClientRect().height : 0;
    if (wasExpanded) {
      inboxExpanded.delete(key);
    } else {
      inboxExpanded.add(key);
      if (inboxExpanded.size > 200) inboxExpanded.delete(inboxExpanded.values().next().value);
    }
    syncInboxRow(row);
    if (canAnim && startH > 0) {
      const endH = textEl.getBoundingClientRect().height;
      if (Math.abs(endH - startH) > 1) {
        if (wasExpanded) row.classList.add("is-collapsing");
        else textEl.style.overflow = "hidden";
        const anim = textEl.animate(
          [{ height: startH + "px" }, { height: endH + "px" }],
          { duration: wasExpanded ? 160 : 190, easing: "cubic-bezier(.22, 1, .36, 1)" },
        );
        textEl._inboxAnim = anim;
        const done = () => {
          if (textEl._inboxAnim !== anim) return;
          textEl._inboxAnim = null;
          textEl.style.overflow = "";
          row.classList.remove("is-collapsing");
        };
        anim.finished.then(done, done);
      }
    }
    return !wasExpanded;
  }
  if (typeof ResizeObserver === "function" && $("#auto-body")) {
    let lastAutoW = 0, autoResizeRAF = 0;
    new ResizeObserver(() => {
      const body = $("#auto-body");
      if (!body || __S.view !== "auto" || __S.autoTab !== "inbox") return;
      const w = Math.round(body.clientWidth);
      if (w <= 0 || w === lastAutoW) return;
      lastAutoW = w;
      if (autoResizeRAF) return;
      autoResizeRAF = requestAnimationFrame(() => {
        autoResizeRAF = 0;
        if (__S.view === "auto" && __S.autoTab === "inbox") syncInboxOverflow(body);
      });
    }).observe($("#auto-body"));
  }

  function refreshInboxIfStale() {
    const body = $("#auto-body");
    if (!body || !isAppPanelsLoaded() || __S.view !== "auto" || __S.autoTab !== "inbox" || !autoCache.inbox) return;
    if (__S.pickOpen && body.contains(__S.pickOpen)) return;
    const { triggers, threads } = autoCache.inbox;
    const sig = computeInboxSig(triggers, threads);
    if (sig === body._inboxSig && body._inboxRendered && body._renderedTab === "inbox") return;
    if (hasSelectionInside(body)) return;
    const anchor = body._inboxRendered ? captureInboxScrollAnchor(body) : null;
    disconnectInboxObserver();
    applyAutoBodyMode(body, "inbox");
    body._inboxSig = sig;
    body._inboxRendered = true;
    body._renderedTab = "inbox";
    body._tabRendered = true;
    body.innerHTML = inboxHTML(triggers, threads);
    scheduleInboxOverflowSync(body);
    restoreInboxScrollAnchor(body, anchor);
    setupInboxInfiniteScroll(body);
  }
