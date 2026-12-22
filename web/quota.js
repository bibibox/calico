/* Calico — Account Subscription Quota Badge & Popover/Sheet Controller
   Standalone module bridged with app.js via window.__calicoQuota to avoid merge conflicts. */
(() => {
  "use strict";

  const $ = (s, el = document) => el.querySelector(s);
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[c]));
  const interp = (tpl, vars) => (!vars ? String(tpl ?? "") : String(tpl ?? "").replace(/\{([a-zA-Z0-9_]+)\}/g, (m, k) => (vars[k] !== undefined && vars[k] !== null ? String(vars[k]) : m)));
  const tr = (key, fallback, vars) => (window.CalicoI18n ? window.CalicoI18n.t(key, vars, fallback) : interp(fallback, vars));
  const locQ = (s) => (window.CalicoI18n?.localizeQuotaText ? window.CalicoI18n.localizeQuotaText(s) : String(s ?? ""));

  const CACHE_TTL_MS = 3 * 60 * 1000;
  const AGENT_STALE_MS = 10 * 60 * 1000;
  const RECENT_WORKER_WINDOW_MS = 7 * 24 * 60 * 60 * 1000;
  const LOW_THRESHOLD = 20;
  const REMOTE_REFRESH_POLL_MS = 3000;
  const MAX_REMOTE_REFRESH_POLLS = 3;
  const STALE_NOTE_RE = /超时.*保留.*缓存|保留上次缓存|kept previous cache|refresh timed out|cached quota/i;
  const ERROR_NOTE_RE = /(?:\b(?:http\s*[45]\d\d|50[0-9]|429|40[134]|timeout|timed?\s*out|econn\w*|enotfound|unreachable|service unavailable|bad gateway|gateway timeout|fetch failed|request failed|network error|upstream error|api error)\b|超时|服务不可用|接口不可用|接口异常|接口报错|接口错误|请求失败|读取.*失败|获取.*失败|拉取.*失败|解析.*失败|未获取到|无法读取|连接失败|网络异常|暂不可用)/i;
  const getClaudeOptinGuide = () => tr("quota.claudeGuide", "Calico 绝不修改 ~/.claude/settings.json，也不抓取私有 OAuth 接口；若你自行配置了 Claude Code 官方 statusLine 写入本地缓存，Calico 会自动读取并展示 5 小时与 7 天余量。");

  function isNarrow() {
    return typeof matchMedia === "function" && matchMedia("(max-width: 760px)").matches;
  }

  function isSafeHttpsURL(raw) {
    try {
      const u = new URL(String(raw || ""));
      return u.protocol === "https:";
    } catch {
      return false;
    }
  }

  function isSafeUsageLinkURL(raw) {
    const s = String(raw || "").trim();
    if (!s) return false;
    if (/^\/plugins\/[a-z0-9][a-z0-9_-]{0,31}\/$/.test(s)) return true;
    return isSafeHttpsURL(s);
  }

  function formatCompactTokens(raw) {
    const n = Number(raw);
    if (!Number.isFinite(n) || n <= 0) return "";
    if (n < 999.5) return String(Math.round(n));
    const fmt = (val, unit) => {
      if (val >= 100) return `${Math.round(val)}${unit}`;
      const rounded = Math.round(val * 10) / 10;
      if (rounded >= 100) return `${Math.round(rounded)}${unit}`;
      const s = Number.isInteger(rounded) ? String(rounded) : rounded.toFixed(1).replace(/\.0$/, "");
      return `${s}${unit}`;
    };
    if (n < 1e6) {
      const k = n / 1e3;
      if (k >= 999.5) return "1M";
      return fmt(k, "K");
    }
    if (n < 1e9) {
      const m = n / 1e6;
      if (m >= 999.5) return "1B";
      return fmt(m, "M");
    }
    return fmt(n / 1e9, "B");
  }

  function normalizeTokenUsage(raw) {
    if (!raw || typeof raw !== "object") return null;
    const today = Number(raw.today_tokens);
    const week = Number(raw.week_tokens);
    const t = Number.isFinite(today) && today > 0 ? Math.round(today) : 0;
    const w = Number.isFinite(week) && week > 0 ? Math.round(week) : 0;
    if (t <= 0 && w <= 0) return null;
    return { today_tokens: t, week_tokens: w };
  }

  function mergeMachineTokenUsage(machines) {
    if (!Array.isArray(machines) || !machines.length) return null;
    let today = 0;
    let week = 0;
    for (const m of machines) {
      if (!m || m.online === false || !m.token_usage) continue;
      const u = normalizeTokenUsage(m.token_usage);
      if (!u) continue;
      today += u.today_tokens;
      week += u.week_tokens;
    }
    if (today <= 0 && week <= 0) return null;
    return { today_tokens: today, week_tokens: week };
  }

  function formatTokenUsageSummary(usage) {
    const norm = normalizeTokenUsage(usage);
    if (!norm) return "";
    const today = formatCompactTokens(norm.today_tokens);
    const week = formatCompactTokens(norm.week_tokens);
    if (today && week) {
      return tr("quota.usageBoth", "今天 {today} · 近 7 天 {week} tok", { today, week });
    }
    if (week) {
      return tr("quota.usageWeek", "近 7 天 {week} tok", { week });
    }
    if (today) {
      return tr("quota.usageToday", "今天 {today} tok", { today });
    }
    return "";
  }

  function resolveUsageLink(snap) {
    const link = snap?.usage_link;
    if (!link || typeof link !== "object") return null;
    const name = String(link.name || "").trim();
    const url = String(link.url || "").trim();
    if (!name || !isSafeUsageLinkURL(url)) return null;
    return {
      plugin_id: String(link.plugin_id || "").trim(),
      name,
      url,
    };
  }

  function isWindowExpired(win, nowMs) {
    if (!win?.resets_at) return false;
    const t = Date.parse(win.resets_at);
    return Number.isFinite(t) && t <= nowMs;
  }

  function isWindowOver(win) {
    if (!win || typeof win !== "object") return false;
    if (win.over === true) return true;
    return typeof win.remaining_pct === "number" && Number.isFinite(win.remaining_pct) && win.remaining_pct <= 0;
  }

  const PACING_ON_TRACK_TOLERANCE = 2;

  function quotaPacing(win, nowMs = Date.now()) {
    if (!win || typeof win !== "object") return null;
    const duration = win.duration_mins * 60_000;
    const left = Date.parse(win.resets_at) - nowMs;
    if (!Number.isSafeInteger(win.duration_mins) || duration <= 0 ||
        !Number.isFinite(left) || left <= 0 || left > duration ||
        typeof win.remaining_pct !== "number" || !Number.isFinite(win.remaining_pct)) return null;
    const remaining = isWindowOver(win) ? 0 : Math.max(0, Math.min(100, win.remaining_pct));
    const expected = 100 * (left / duration);
    const expectedPct = Math.round(expected);
    const rawDelta = (Math.round(remaining) - expectedPct) || 0;
    const delta = Math.abs(rawDelta) <= PACING_ON_TRACK_TOLERANCE ? 0 : rawDelta;
    return {
      expected,
      expectedPct,
      delta,
      daily: left >= 86_400_000 ? remaining / (left / 86_400_000) : null,
    };
  }

  function quotaPacingTitle(pace) {
    const shift = { points: Math.abs(pace.delta) };
    const status = pace.delta < 0
      ? tr("quota.pacingFaster", "消耗偏快 {points} 个百分点", shift)
      : pace.delta > 0
        ? tr("quota.pacingSlower", "消耗偏慢 {points} 个百分点", shift)
        : tr("quota.pacingOnTrack", "符合预期");
    const parts = [
      status,
      tr("quota.pacingExpected", "预期余量 {pct}%", { pct: pace.expectedPct }),
    ];
    if (pace.daily !== null) {
      parts.push(tr("quota.pacingDaily", "日均可用 {pct}%", { pct: Number(pace.daily.toFixed(1)) }));
    }
    return parts.join(" · ");
  }

  function hasAnyExpiredWindow(ag, nowMs = Date.now()) {
    if (!ag || !Array.isArray(ag.pools)) return false;
    for (const p of ag.pools) {
      for (const w of (p?.windows || [])) {
        if (isWindowExpired(w, nowMs)) return true;
      }
    }
    return false;
  }

  // classifyUnavailableAgent distinguishes fetch/API failures ("error") from
  // non-rolling billing plans ("no-rolling"), passive opt-in ("optin"), external
  // consoles ("external"), and expired windows awaiting refresh ("expired").
  // Returns "" when the agent currently exposes at least one valid active window.
  function classifyUnavailableAgent(ag, nowMs = Date.now()) {
    if (!ag || typeof ag !== "object") return "untracked";
    const st = String(ag.status || "").trim().toLowerCase();
    if (st === "error" || st === "unavailable") return "error";
    if (st === "optin") return "optin";
    if (st === "external") return "external";
    if (st === "ok") {
      if (selectAgentBottleneck(ag, "", nowMs)) return "";
      return hasAnyExpiredWindow(ag, nowMs) ? "expired" : "error";
    }
    if (typeof ag.note === "string" && ERROR_NOTE_RE.test(ag.note)) return "error";
    return "no-rolling";
  }

  function isAgentStale(ag, nowMs = Date.now(), fallbackUpdatedAt = "") {
    if (!ag || typeof ag !== "object") return false;
    if (ag.stale === true) return true;
    if (typeof ag.note === "string" && STALE_NOTE_RE.test(ag.note)) return true;
    const ts = ag.updated_at || fallbackUpdatedAt || "";
    if (ts) {
      const t = Date.parse(ts);
      if (Number.isFinite(t) && nowMs - t >= AGENT_STALE_MS) return true;
    }
    return false;
  }

  function getMachineGroups(snap) {
    if (Array.isArray(snap?.machines) && snap.machines.length > 0) {
      return snap.machines.map((m) => ({
        machine: String(m?.machine || ""),
        name: String(m?.name || m?.machine || ""),
        local: !!m?.local || !m?.machine,
        online: m?.online !== false,
        updated_at: m?.updated_at || "",
        stale: !!m?.stale,
        refreshing: !!m?.refreshing,
        refresh_cooldown_sec: Number(m?.refresh_cooldown_sec) || 0,
        error: String(m?.error || ""),
        agents: Array.isArray(m?.agents) ? m.agents : [],
        magpies: Array.isArray(m?.magpies) ? m.magpies : [],
      }));
    }
    return [{
      machine: "",
      name: "",
      local: true,
      online: true,
      updated_at: snap?.updated_at || "",
      stale: !!snap?.stale,
      refreshing: !!snap?.refreshing,
      refresh_cooldown_sec: Number(snap?.refresh_cooldown_sec) || 0,
      error: "",
      agents: Array.isArray(snap?.agents) ? snap.agents : [],
      magpies: Array.isArray(snap?.magpies) ? snap.magpies : [],
    }];
  }

  // Magpie gateway sources are display-only: they never enter `agents`, so
  // routing, fallback, global bottleneck and over-limit alerts ignore them.
  function tsMs(ts) {
    const t = Date.parse(ts || "");
    return Number.isFinite(t) ? t : -Infinity;
  }

  // fetched_at is only when Calico read Magpie; the accounts' own updated_at is
  // the upstream sample time, so only that advancing counts as a new sample.
  function magpieSampleMs(mp) {
    return Math.max(...(mp?.accounts || []).map((ag) => tsMs(ag?.updated_at)));
  }

  // Same Magpie view (several local entries or machines) merges only when both
  // instance_id and view_id match; otherwise each (machine, source) stays apart.
  function magpieId(mp) {
    const enc = (s) => encodeURIComponent(String(s || "").trim());
    const inst = enc(mp?.instance_id);
    const view = enc(mp?.view_id);
    return inst && view ? `i:${inst}|${view}` : `s:${enc(mp?.machine)}|${enc(mp?.source_id)}`;
  }

  function normalizeMagpies(raw, machine) {
    if (!Array.isArray(raw)) return [];
    return raw.filter((mp) => mp && typeof mp === "object" && mp.source_id)
      .map((mp) => ({ ...mp, machine, accounts: Array.isArray(mp.accounts) ? mp.accounts : [] }));
  }

  // keepNewerMagpies replaces a machine's Magpie list but never lets an older
  // sample of the same source/view overwrite a newer one already shown (e.g. a
  // slow normal read racing an explicit Magpie refresh or SSE push).
  // A failed refresh keeps the old fetched_at, so ties go to the incoming copy.
  function keepNewerMagpies(previous, incoming) {
    return incoming.map((mp) => {
      const old = previous.find((p) => p.source_id === mp.source_id && magpieId(p) === magpieId(mp));
      return old && tsMs(old.fetched_at) > tsMs(mp.fetched_at) ? old : mp;
    });
  }

  // Mirrors Go mergeMagpieQuotas: a copy without error or stale wins, then the
  // newer fetched_at. Map keeps each view at its first position.
  function dedupeMagpies(list) {
    const healthy = (mp) => !mp.error && !mp.stale;
    const byId = new Map();
    for (const mp of list) {
      const id = magpieId(mp);
      const cur = byId.get(id);
      if (!cur || (healthy(mp) !== healthy(cur) ? healthy(mp) : tsMs(mp.fetched_at) > tsMs(cur.fetched_at))) {
        byId.set(id, mp);
      }
    }
    return [...byId.values()];
  }

  function machinesMagpies(machines) {
    return dedupeMagpies(machines.flatMap((m) => m?.magpies || []));
  }

  // magpieLabels names the shown (deduped) Magpie sources in order. Colliding
  // labels gain, only where it tells them apart, the machine, then Claude Code /
  // Codex, then :port, then a short stable id. The qualifier reads after " · ";
  // addresses and keys never appear in it.
  function magpieLabels(magpies, groups = []) {
    const hash = (s) => {
      let h = 0x811c9dc5;
      for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 0x01000193);
      return (h >>> 0).toString(16).padStart(8, "0");
    };
    const keys = magpies.map((mp) => `${mp.machine || ""}\0${mp.source_id || ""}`);
    const hashes = keys.map(hash);
    const byHash = new Map();
    hashes.forEach((h, i) => (byHash.get(h) || byHash.set(h, new Set()).get(h)).add(keys[i]));
    let idLen = 4;
    while (idLen < 8 && new Set([...byHash.keys()].map((h) => h.slice(0, idLen))).size < byHash.size) idLen += 2;
    // Distinct keys sharing a full hash are numbered in key order, so ids stay
    // stable whatever the list order.
    const ids = hashes.map((h, i) => {
      const same = [...byHash.get(h)].sort();
      return h.slice(0, idLen) + (same.length > 1 ? `-${same.indexOf(keys[i]) + 1}` : "");
    });
    const steps = [
      (mp) => groups.find((g) => g.machine === (mp.machine || ""))?.name || mp.machine || "",
      (mp, i) => {
        // A name already carrying it (backend "Magpie · Codex") never repeats it.
        const o = mp.origin === "claude" ? "Claude Code" : mp.origin === "codex" ? "Codex" : "";
        return out[i].name.endsWith(o) ? "" : o;
      },
      (mp) => (/^\d{1,5}$/.test(mp.port || "") ? `:${mp.port}` : ""),
      (mp, i) => `#${ids[i]}`,
    ];
    const out = magpies.map((mp) => ({ name: String(mp.name || "").trim() || "Magpie", parts: [], next: 0 }));
    const label = (e, extra = "") => [e.name, ...e.parts, extra].filter(Boolean).join(" · ");
    for (let changed = true; changed;) {
      changed = false;
      const byLabel = new Map();
      out.forEach((e, i) => (byLabel.get(label(e)) || byLabel.set(label(e), []).get(label(e))).push(i));
      for (const idx of byLabel.values()) {
        // Apply the first step, from each member's next one, that splits the group.
        for (let s = Math.min(...idx.map((i) => out[i].next)); idx.length > 1 && s < steps.length; s++) {
          const add = idx.map((i) => (out[i].next <= s ? steps[s](magpies[i], i) : ""));
          if (new Set(idx.map((i, k) => label(out[i], add[k]))).size < 2) continue;
          idx.forEach((i, k) => {
            if (out[i].next > s) return;
            if (add[k]) out[i].parts.push(add[k]);
            out[i].next = s + 1;
          });
          changed = true;
          break;
        }
      }
    }
    return out.map((e) => ({ name: e.name, qualifier: e.parts.join(" · ") }));
  }

  function isClaudeGatewayPlaceholder(ag) {
    return normalizeQuotaKind(ag?.kind) === "claude" && ag.status === "degraded" &&
      !(ag.pools || []).length && /网关|gateway/i.test(String(ag.plan || ""));
  }

  // When that machine's Claude Code is served by Magpie, its "API gateway, no
  // rolling window" placeholder is replaced by the Magpie accounts.
  function visibleAgents(mg) {
    return mg.magpies.some((mp) => mp?.claude_gateway)
      ? mg.agents.filter((ag) => !isClaudeGatewayPlaceholder(ag))
      : mg.agents;
  }

  function collectOverAlerts(snap, nowMs = Date.now()) {
    const groups = getMachineGroups(snap);
    const out = [];
    for (const mg of groups) {
      for (const ag of mg.agents) {
        if (!ag || !Array.isArray(ag.pools)) continue;
        if (ag.status !== "ok" && ag.status !== "degraded") continue;
        for (const pool of ag.pools) {
          for (const w of (pool?.windows || [])) {
            if (isWindowExpired(w, nowMs)) continue;
            if (!isWindowOver(w)) continue;
            const rawPct = typeof w.remaining_pct === "number" && Number.isFinite(w.remaining_pct) ? w.remaining_pct : 0;
            const pct = Math.max(0, Math.min(100, Math.round(rawPct)));
            out.push({
              machine: mg.machine,
              machineName: mg.name || (mg.local ? tr("quota.localMachine", "本机") : mg.machine),
              local: mg.local,
              kind: ag.kind || "",
              agentName: ag.name || ag.kind || "",
              group: pool?.group || "",
              label: w.label || w.id || "",
              pct,
              resetsAt: w.resets_at || "",
              enforcing: !!w.enforcing,
              over: !!w.over,
            });
          }
        }
      }
    }
    out.sort((a, b) => {
      if (a.enforcing !== b.enforcing) return a.enforcing ? -1 : 1;
      if (a.local !== b.local) return a.local ? -1 : 1;
      return a.pct - b.pct;
    });
    return out;
  }

  function summarizeFreshness(snap, nowMs = Date.now()) {
    const groups = getMachineGroups(snap);
    const staleAgents = [];
    let oldestValidTs = "";
    let oldestValidMs = Infinity;
    let oldestKind = "";

    for (const mg of groups) {
      const mgFallback = mg.updated_at || snap?.updated_at || "";
      for (const ag of mg.agents) {
        if (!ag) continue;
        const tsStr = ag.updated_at || mgFallback;
        const tsMs = tsStr ? Date.parse(tsStr) : NaN;
        if (Number.isFinite(tsMs) && tsMs < oldestValidMs) {
          oldestValidMs = tsMs;
          oldestValidTs = tsStr;
          oldestKind = ag.kind || ag.name || "";
        }
        if (classifyUnavailableAgent(ag, nowMs) !== "error" && isAgentStale(ag, nowMs, mgFallback)) {
          staleAgents.push({
            kind: ag.kind || ag.name || "",
            name: ag.name || ag.kind || "",
            machine: mg.machine,
            updatedAt: tsStr,
            tsMs: Number.isFinite(tsMs) ? tsMs : Infinity,
          });
        }
      }
    }

    if (staleAgents.length > 0) {
      staleAgents.sort((a, b) => a.tsMs - b.tsMs);
      const oldest = staleAgents[0];
      const ago = oldest.updatedAt ? formatUpdatedAgo(oldest.updatedAt, nowMs) : tr("quota.staleBadge", "滞后");
      const text = staleAgents.length === 1
        ? tr("quota.headerStaleOne", "{kind} 滞后 · {ago}", { kind: oldest.kind || oldest.name, ago })
        : tr("quota.headerStaleMulti", "部分滞后 · 最旧 {ago}", { ago });
      const title = tr("quota.headerStaleTitle", "面板刷新于 {env}；最旧缓存 {kind} 更新于 {ago}", {
        env: formatUpdatedAgo(snap?.updated_at, nowMs),
        kind: oldest.kind || oldest.name,
        ago,
      });
      return { text, title, stale: true, oldestAgent: oldest, staleCount: staleAgents.length };
    }

    // Even before the 10m stale threshold, avoid disguising a multi-minute older agent bucket as "刚刚同步".
    const envTs = snap?.updated_at || "";
    const envMs = envTs ? Date.parse(envTs) : NaN;
    let displayTs = envTs;
    if (Number.isFinite(oldestValidMs) && (!Number.isFinite(envMs) || envMs - oldestValidMs >= 60 * 1000)) {
      displayTs = oldestValidTs;
    }
    const text = formatUpdatedAgo(displayTs, nowMs);
    const title = oldestKind && displayTs && displayTs !== envTs
      ? tr("quota.headerStaleTitle", "面板刷新于 {env}；最旧缓存 {kind} 更新于 {ago}", {
          env: formatUpdatedAgo(envTs, nowMs),
          kind: oldestKind,
          ago: text,
        })
      : text;
    return { text, title, stale: false, oldestAgent: null, staleCount: 0 };
  }

  function formatResetCountdown(resetsAt, remainingPct, nowMs = Date.now()) {
    if (!resetsAt) {
      return remainingPct === 100 ? tr("quota.unused", "尚未消耗") : "";
    }
    const target = Date.parse(resetsAt);
    if (!Number.isFinite(target)) return "";
    const diff = target - nowMs;
    if (diff <= 0) return tr("quota.resetDue", "已到重置点，待刷新");
    const totalMin = Math.ceil(diff / 60000);
    if (totalMin < 1) return tr("quota.resetLt1m", "<1m 后重置");
    if (totalMin < 60) return tr("quota.resetMin", "{m}m 后重置", { m: totalMin });
    const totalH = Math.floor(totalMin / 60);
    const remM = totalMin % 60;
    if (totalH < 24) return remM > 0 ? tr("quota.resetHrMin", "{h}h {m}m 后重置", { h: totalH, m: remM }) : tr("quota.resetHr", "{h}h 后重置", { h: totalH });
    const days = Math.floor(totalH / 24);
    const remH = totalH % 24;
    return remH > 0 ? tr("quota.resetDayHr", "{d}d {h}h 后重置", { d: days, h: remH }) : tr("quota.resetDay", "{d}d 后重置", { d: days });
  }

  function formatUpdatedAgo(updatedAt, nowMs = Date.now()) {
    if (!updatedAt) return tr("quota.neverSynced", "尚未同步");
    const t = Date.parse(updatedAt);
    if (!Number.isFinite(t)) return tr("quota.neverSynced", "尚未同步");
    const sec = Math.max(0, Math.floor((nowMs - t) / 1000));
    if (sec < 60) return tr("quota.justSynced", "刚刚同步");
    const min = Math.floor(sec / 60);
    if (min < 60) return tr("common.minsAgo", "{n} 分钟前", { n: min });
    const hr = Math.floor(min / 60);
    if (hr < 24) return tr("common.hoursAgo", "{n} 小时前", { n: hr });
    return tr("common.daysAgo", "{n} 天前", { n: Math.floor(hr / 24) });
  }

  function normalizeQuotaKind(kind) {
    const k = String(kind || "").trim().toLowerCase();
    if (k === "agy" || k === "antigravity") return "agy";
    if (k === "cursor" || k === "cursor-agent") return "cursor";
    if (k === "omp" || k === "oh-my-pi") return "omp";
    return k;
  }

  function stripProviderPrefix(raw) {
    const s = String(raw || "").trim();
    if (!s) return "";
    if (s.includes("/") && !/\s\/\s/.test(s)) {
      const parts = s.split("/").filter(Boolean);
      if (parts.length >= 2) return parts[parts.length - 1];
    }
    return s;
  }

  function shortModelLabel(raw) {
    const s = stripProviderPrefix(raw);
    return s.length > 32 ? s.slice(0, 31) + "…" : s;
  }

  function quotaDisplayEntry(ag, ref, nowMs) {
    const pool = ag.pools?.[ref.pool];
    const win = pool?.windows?.[ref.window];
    if (!win || isWindowExpired(win, nowMs)) return null;
    const over = isWindowOver(win);
    const raw = win.remaining_pct;
    if (!over && !Number.isFinite(raw)) return null;
    const pct = Number.isFinite(raw) ? Math.max(0, Math.min(100, Math.round(raw))) : 0;
    return {
      poolIndex: ref.pool,
      winIndex: ref.window,
      pool, win, pct,
      effectivePct: over ? 0 : pct,
      over,
      enforcing: !!win.enforcing,
    };
  }

  // Raw snapshots can still show the account summary. A single detailed pool
  // still surfaces the active context when the other pools are full.
  function legacyQuotaEntry(ag, nowMs) {
    let best = null;
    for (const [pool, bucket] of (ag.pools || []).entries()) {
      for (let window = 0; window < (bucket.windows || []).length; window++) {
        const entry = quotaDisplayEntry(ag, { pool, window }, nowMs);
        if (entry && (!best || entry.effectivePct < best.effectivePct ||
            (entry.effectivePct === best.effectivePct && entry.enforcing && !best.enforcing))) best = entry;
      }
    }
    return best;
  }

  function projectedModel(ag, model) {
    const models = ag?.display?.models;
    return models && Object.prototype.hasOwnProperty.call(models, model) ? models[model] : null;
  }

  function selectAgentBottleneck(ag, model, nowMs) {
    if (ag?.status !== "ok") return null;
    const display = ag.display;
    const needsModel = !!model && display?.model_scoped;
    const selected = needsModel ? projectedModel(ag, model) : null;
    if (needsModel && !selected) return null;
    let best = null;
    if (display) {
      for (const ref of (selected ? selected.windows : display.default) || []) {
        best = quotaDisplayEntry(ag, ref, nowMs);
        if (best) break;
      }
    } else if (!model || (ag.pools || []).filter((pool) => !pool.compact_full).length <= 1) {
      best = legacyQuotaEntry(ag, nowMs);
    }
    return best && {
      best, min: best.effectivePct, over: best.over, enforcing: best.enforcing,
      matchMode: selected?.scoped ? "model" : "agent",
    };
  }

  function normActiveContext(ctx) {
    if (!ctx || typeof ctx !== "object") return { kind: "", model: "", machine: "", source: "" };
    return {
      kind: normalizeQuotaKind(ctx.kind),
      model: String(ctx.model || "").trim(),
      machine: String(ctx.machine || "").trim(),
      source: String(ctx.source || "").trim(),
    };
  }

  function formatBucketTitle(pool, win) {
    const winLbl = locQ(win?.label || win?.id || "");
    if (pool?.compact_full && pool?.group) return pool.group;
    if (pool?.group && winLbl) return `${pool.group} · ${winLbl}`;
    return winLbl || pool?.group || "";
  }

  function matchQuotaAgent(agents, kind) {
    if (!Array.isArray(agents) || !kind) return null;
    const direct = agents.find((ag) => normalizeQuotaKind(ag?.kind) === kind) || null;
    if (direct && direct.status === "ok") return direct;
    const assocOk = agents.find((ag) => ag?.status === "ok" && Array.isArray(ag?.agent_kinds) && ag.agent_kinds.some((k) => normalizeQuotaKind(k) === kind)) || null;
    if (assocOk) return assocOk;
    if (direct) return direct;
    return agents.find((ag) => Array.isArray(ag?.agent_kinds) && ag.agent_kinds.some((k) => normalizeQuotaKind(k) === kind)) || null;
  }

  function matchContextGroup(groups, ctx) {
    return ctx.machine
      ? groups.find((g) => g.machine === ctx.machine)
      : (groups.find((g) => g.local) || groups[0]);
  }

  function describeUnavailableActive(matchedAg, ctx, targetGroup, snap, nowMs) {
    const agLabel = matchedAg?.name || ctx.kind;
    const reasonKind = matchedAg
      ? classifyUnavailableAgent(matchedAg, nowMs)
      : ((targetGroup?.error || snap?.fetch_error) ? "error" : "untracked");
    let reason = "";
    let shortLabel = "";
    let muted = false;
    if (reasonKind === "error") {
      muted = true;
      reason = tr("quota.activeUnavailable", "{agent} 暂未获取到额度", { agent: agLabel });
      shortLabel = tr("quota.unavailableShort", "暂未获取");
    } else if (reasonKind === "expired") {
      reason = tr("quota.activeResetDue", "{agent} 额度已到重置点，待刷新", { agent: agLabel });
      shortLabel = tr("quota.resetDueShort", "待刷新");
    } else if (!reasonKind && matchedAg?.display?.model_scoped) {
      reason = shortLabel = tr("quota.syncing", "同步中…");
    } else if (matchedAg) {
      const detail = matchedAg.plan ? locQ(matchedAg.plan) : (matchedAg.note ? locQ(matchedAg.note) : "");
      reason = detail
        ? tr("quota.activeNoQuotaWithDetail", "{agent} 无周期额度（{detail}）", { agent: agLabel, detail })
        : tr("quota.activeNoQuota", "{agent} 无周期额度", { agent: agLabel });
      shortLabel = tr("quota.noRollingShort", "无周期额度");
    } else {
      reason = tr("quota.activeUntracked", "{agent} 未接入额度", { agent: agLabel });
      shortLabel = tr("quota.untrackedShort", "未接入");
    }
    return { agLabel, reasonKind, reason, shortLabel, muted };
  }

  function collectGlobalQuotaItems(groups, snap, nowMs) {
    const items = [];
    const kindCounts = new Map();
    for (const mg of groups) {
      for (const ag of mg.agents) {
        const sel = selectAgentBottleneck(ag, "", nowMs);
        if (!sel) continue;
        const kind = ag.kind || "";
        kindCounts.set(kind, (kindCounts.get(kind) || 0) + 1);
        const agTs = ag.updated_at || mg.updated_at || snap?.updated_at || "";
        const stale = isAgentStale(ag, nowMs, mg.updated_at || snap?.updated_at || "");
        items.push({
          machine: mg.machine,
          machineName: mg.name || (mg.local ? tr("quota.localMachine", "本机") : mg.machine),
          local: !!mg.local,
          kind,
          name: ag.name || kind,
          min: sel.min,
          over: !!sel.over,
          enforcing: !!sel.enforcing,
          stale,
          staleAgo: stale && agTs ? formatUpdatedAgo(agTs, nowMs) : "",
          best: sel.best,
        });
      }
    }
    return { items, kindCounts };
  }

  function selectGlobalBottleneck(groups, snap, nowMs) {
    const { items, kindCounts } = collectGlobalQuotaItems(groups, snap, nowMs);
    let globalBest = null;
    for (const item of items) {
      if (
        !globalBest ||
        item.min < globalBest.min ||
        (item.min === globalBest.min && item.over && !globalBest.over) ||
        (item.min === globalBest.min && item.enforcing && !globalBest.enforcing)
      ) {
        globalBest = item;
      }
    }
    if (!items.length || !globalBest) return null;
    return { items, kindCounts, globalBest };
  }

  function selectFrequentWorkerFallback(groups, snap, nowMs) {
    const usage = Array.isArray(snap?.recent_worker_usage) ? snap.recent_worker_usage : null;
    if (!usage || !usage.length) return null;

    const aggregated = new Map();
    for (const u of usage) {
      if (!u || typeof u !== "object") continue;
      const count = Number(u.count);
      if (!Number.isFinite(count) || count <= 0) continue;
      const lastUsedStr = String(u.last_used_at || "").trim();
      let lastUsedMs = 0;
      if (lastUsedStr) {
        const parsed = Date.parse(lastUsedStr);
        if (Number.isFinite(parsed)) {
          if (nowMs - parsed > RECENT_WORKER_WINDOW_MS) continue;
          lastUsedMs = parsed;
        }
      }
      const uMachine = String(u.machine || "").trim();
      const mgIdx = uMachine
        ? groups.findIndex((g) => g.machine === uMachine && g.online !== false)
        : groups.findIndex((g) => (g.local || !g.machine) && g.online !== false);
      if (mgIdx < 0) continue;
      const mg = groups[mgIdx];

      const ref = u.display;
      const agIdx = ref ? mg.agents.findIndex((ag) => ag.status === "ok" && ag.kind === ref.kind) : -1;
      if (agIdx < 0) continue;
      const ag = mg.agents[agIdx];
      const selected = quotaDisplayEntry(ag, ref, nowMs);
      if (!selected) continue;

      const winScopeKey = ref.window_scoped ? `win:${selected.winIndex}` : "";
      const key = `${mg.machine || ""}\0${ag.kind}\0${selected.poolIndex}\0${winScopeKey}`;
      const prev = aggregated.get(key);
      if (prev) {
        prev.usageCount += Math.round(count);
        if (lastUsedMs > prev.lastUsedMs) prev.lastUsedMs = lastUsedMs;
        continue;
      }

      const agTs = ag.updated_at || mg.updated_at || snap?.updated_at || "";
      const stale = isAgentStale(ag, nowMs, mg.updated_at || snap?.updated_at || "");
      aggregated.set(key, {
        machine: mg.machine,
        machineName: mg.name || (mg.local ? tr("quota.localMachine", "本机") : mg.machine),
        local: !!mg.local,
        kind: ag.kind || "",
        name: ag.name || ag.kind || "",
        min: selected.effectivePct,
        over: selected.over,
        enforcing: selected.enforcing,
        stale,
        staleAgo: stale && agTs ? formatUpdatedAgo(agTs, nowMs) : "",
        best: selected,
        usageCount: Math.round(count),
        lastUsedMs,
        fallbackReason: "recent_worker",
        orderKey: [mgIdx, agIdx, selected.poolIndex, selected.winIndex],
      });
    }

    let best = null;
    for (const cand of aggregated.values()) {
      // Priority 1 requires a healthy pool with remaining quota (>0% and not over).
      if (cand.over || cand.min <= 0) continue;
      if (!best) {
        best = cand;
        continue;
      }
      if (cand.usageCount !== best.usageCount) {
        if (cand.usageCount > best.usageCount) best = cand;
        continue;
      }
      if (cand.lastUsedMs !== best.lastUsedMs) {
        if (cand.lastUsedMs > best.lastUsedMs) best = cand;
        continue;
      }
      if (cand.stale !== best.stale) {
        if (!cand.stale) best = cand;
        continue;
      }
      if (cand.local !== best.local) {
        if (cand.local) best = cand;
        continue;
      }
      if (cand.min !== best.min) {
        if (cand.min > best.min) best = cand;
        continue;
      }
      for (let i = 0; i < cand.orderKey.length; i++) {
        if (cand.orderKey[i] !== best.orderKey[i]) {
          if (cand.orderKey[i] < best.orderKey[i]) best = cand;
          break;
        }
      }
    }
    return best;
  }

  // selectFallbackQuota chooses the fallback engine/sub-pool when the active
  // engine has no valid rolling window:
  //   Priority 1: Among healthy pools (>0%, not over) with live quota data, pick
  //     the most frequently used recent (7d) Worker engine/sub-pool (count desc,
  //     last_used_at desc, non-stale first on tie, local first, remaining_pct desc).
  //   Priority 2 (no recent worker hits a healthy pool): keep the calmest,
  //     healthiest available engine (remaining_pct > 0 first, local machine first,
  //     highest remaining_pct, ties by traversal order).
  // Only falls back to a 0% engine when every valid engine across all machines is 0%.
  function selectFallbackQuota(groups, snap, nowMs) {
    const { items, kindCounts } = collectGlobalQuotaItems(groups, snap, nowMs);
    const workerBest = selectFrequentWorkerFallback(groups, snap, nowMs);
    if (workerBest) {
      return { items, kindCounts, fallbackBest: workerBest };
    }
    let fallbackBest = null;
    for (const item of items) {
      if (!fallbackBest) {
        fallbackBest = item;
        continue;
      }
      const candAvail = !item.over && item.min > 0;
      const bestAvail = !fallbackBest.over && fallbackBest.min > 0;
      if (candAvail !== bestAvail) {
        if (candAvail) fallbackBest = item;
        continue;
      }
      if (item.local !== fallbackBest.local) {
        if (item.local) fallbackBest = item;
        continue;
      }
      if (item.min > fallbackBest.min) {
        fallbackBest = item;
      }
    }
    if (!items.length || !fallbackBest) return null;
    return { items, kindCounts, fallbackBest: { ...fallbackBest, fallbackReason: "healthiest", usageCount: 0 } };
  }

  // summarizeQuota extracts the bottleneck remaining % scoped to the active
  // Agent & Model (and machine when multi-machine). When the active engine has
  // no valid numeric quota but another connected engine does, it falls back to
  // displaying the healthiest available fallback engine (local-first, highest
  // remaining_pct, degrading to 0% only if all valid engines are 0%) while
  // clearly disclosing both the active engine's unavailable state and the
  // fallback engine/machine identity. When no engine has valid numeric quota at
  // all, known=false signals triggers to hide the uninformative empty dashed ring.
  function summarizeQuota(snap, nowMs = Date.now(), activeCtx = null) {
    const groups = getMachineGroups(snap);
    const ctx = normActiveContext(activeCtx);
    const overAlerts = collectOverAlerts(snap, nowMs);

    if (ctx.kind) {
      const targetGroup = matchContextGroup(groups, ctx);
      const matchedAg = matchQuotaAgent(targetGroup?.agents, ctx.kind);
      const sel = selectAgentBottleneck(matchedAg, ctx.model, nowMs);
      if (sel && matchedAg && targetGroup) {
        const minVal = sel.min;
        const level = (sel.over || minVal === 0) ? "exhausted" : minVal < LOW_THRESHOLD ? "low" : "normal";
        const prefix = level === "exhausted"
          ? tr("quota.exhaustedPrefix", "额度已用尽")
          : level === "low"
            ? tr("quota.lowPrefix", "额度偏低")
            : tr("quota.title", "订阅额度");
        const bTitle = formatBucketTitle(sel.best.pool, sel.best.win);
        const summary = bTitle ? `${matchedAg.kind} · ${bTitle} ${minVal}%` : `${matchedAg.kind} ${minVal}%`;
        const agTs = matchedAg.updated_at || targetGroup.updated_at || snap?.updated_at || "";
        const stale = isAgentStale(matchedAg, nowMs, targetGroup.updated_at || snap?.updated_at || "");
        const staleAgo = stale && agTs ? formatUpdatedAgo(agTs, nowMs) : "";
        const staleSuffix = staleAgo ? ` · ${tr("quota.staleTooltip", "滞后（{ago}）", { ago: staleAgo })}` : "";
        const warn = level === "low" || level === "exhausted";
        return {
          known: true,
          fallback: false,
          min: minVal,
          level,
          stale,
          staleAgo,
          tooltip: `${prefix} · ${summary}${staleSuffix}`,
          shortPct: `${minVal}%`,
          shortLabel: warn ? tr("quota.minPct", "最低 {pct}", { pct: `${minVal}%` }) : `${minVal}%`,
          summary,
          scope: sel.matchMode,
          activeKind: ctx.kind,
          activeModel: ctx.model,
          activeMachine: ctx.machine,
          hasGlobalAlert: overAlerts.length > 0,
          bottleneck: {
            machine: targetGroup.machine,
            kind: matchedAg.kind || "",
            poolIndex: sel.best.poolIndex,
            winIndex: sel.best.winIndex,
            group: sel.best.pool?.group || "",
            label: sel.best.win?.label || sel.best.win?.id || "",
            compact: !!sel.best.pool?.compact_full,
            pct: minVal,
            over: !!sel.over,
            enforcing: !!sel.enforcing,
          },
        };
      }

      const activeInfo = describeUnavailableActive(matchedAg, ctx, targetGroup, snap, nowMs);
      const fallbackSel = selectFallbackQuota(groups, snap, nowMs);
      if (fallbackSel) {
        const { fallbackBest } = fallbackSel;
        const overallMin = fallbackBest.min;
        const level = (fallbackBest.over || overallMin === 0) ? "exhausted" : overallMin < LOW_THRESHOLD ? "low" : "normal";
        const fallbackReason = fallbackBest.fallbackReason || "healthiest";
        const isFrequentWorker = fallbackReason === "recent_worker";
        const multiMach = groups.length > 1;
        const showMach = multiMach && !!fallbackBest.machineName;
        const fallbackEngine = showMach
          ? `${fallbackBest.machineName}/${fallbackBest.kind || fallbackBest.name}`
          : (fallbackBest.kind || fallbackBest.name);
        const bTitle = formatBucketTitle(fallbackBest.best.pool, fallbackBest.best.win);
        const fallbackSummary = bTitle
          ? `${fallbackEngine} · ${bTitle} ${overallMin}%`
          : `${fallbackEngine} ${overallMin}%`;
        const fallbackPart = level === "exhausted"
          ? tr("quota.fallbackExhausted", "兜底额度已用尽：{summary}", { summary: fallbackSummary })
          : level === "low"
            ? (isFrequentWorker
                ? tr("quota.fallbackWorkerLow", "常用 Worker 兜底偏低：{summary}", { summary: fallbackSummary })
                : tr("quota.fallbackLow", "兜底额度偏低：{summary}", { summary: fallbackSummary }))
            : (isFrequentWorker
                ? tr("quota.fallbackWorkerShowing", "常用 Worker 兜底：{summary}", { summary: fallbackSummary })
                : tr("quota.fallbackShowing", "兜底展示 {summary}", { summary: fallbackSummary }));
        const staleSuffix = fallbackBest.staleAgo
          ? ` · ${tr("quota.staleTooltip", "滞后（{ago}）", { ago: fallbackBest.staleAgo })}`
          : "";
        const shortLabel = tr("quota.fallbackShort", "兜底 {kind} {pct}", {
          kind: fallbackEngine,
          pct: `${overallMin}%`,
        });
        const tooltip = `${tr("quota.title", "订阅额度")} · ${activeInfo.reason} · ${fallbackPart}${staleSuffix}`;
        return {
          known: true,
          fallback: true,
          fallbackReason,
          fallbackWorkerCount: fallbackBest.usageCount || 0,
          fallbackKind: fallbackBest.kind,
          fallbackName: fallbackBest.name,
          fallbackMachine: fallbackBest.machine,
          fallbackMachineName: fallbackBest.machineName,
          min: overallMin,
          level,
          muted: false,
          activeMuted: activeInfo.muted,
          unavailableKind: activeInfo.reasonKind,
          activeReason: activeInfo.reason,
          stale: !!fallbackBest.stale,
          staleAgo: fallbackBest.staleAgo || "",
          tooltip,
          ariaLabel: tooltip,
          shortPct: `${overallMin}%`,
          shortLabel,
          summary: `${activeInfo.reason} · ${fallbackPart}`,
          scope: "fallback",
          activeKind: ctx.kind,
          activeModel: ctx.model,
          activeMachine: ctx.machine,
          hasGlobalAlert: overAlerts.length > 0,
          bottleneck: {
            machine: fallbackBest.machine,
            kind: fallbackBest.kind,
            poolIndex: fallbackBest.best.poolIndex,
            winIndex: fallbackBest.best.winIndex,
            group: fallbackBest.best.pool?.group || "",
            label: fallbackBest.best.win?.label || fallbackBest.best.win?.id || "",
            compact: !!fallbackBest.best.pool?.compact_full,
            pct: overallMin,
            over: !!fallbackBest.over,
            enforcing: !!fallbackBest.enforcing,
          },
        };
      }

      let overSuffix = "";
      if (overAlerts.length > 0) {
        const a0 = overAlerts[0];
        const overSum = `${a0.kind} ${a0.pct}%`;
        overSuffix = ` · ${tr("quota.otherOverHint", "另有引擎已触限：{summary}", { summary: overSum })}`;
      }
      return {
        known: false,
        fallback: false,
        min: null,
        level: "unknown",
        muted: activeInfo.muted,
        activeMuted: activeInfo.muted,
        unavailableKind: activeInfo.reasonKind,
        activeReason: activeInfo.reason,
        stale: false,
        staleAgo: "",
        tooltip: `${tr("quota.title", "订阅额度")} · ${activeInfo.reason}${overSuffix}`,
        shortPct: "",
        shortLabel: activeInfo.shortLabel,
        summary: activeInfo.reason,
        scope: "unavailable",
        activeKind: ctx.kind,
        activeModel: ctx.model,
        activeMachine: ctx.machine,
        hasGlobalAlert: overAlerts.length > 0,
        bottleneck: null,
      };
    }

    const globalSel = selectGlobalBottleneck(groups, snap, nowMs);
    if (!globalSel) {
      const hasError = !!snap?.fetch_error
        || groups.some((g) => !!g.error)
        || groups.some((g) => g.agents.some((ag) => classifyUnavailableAgent(ag, nowMs) === "error"));
      if (hasError) {
        const headline = tr("quota.unavailableHeadline", "暂未获取到额度");
        return {
          known: false,
          fallback: false,
          min: null,
          level: "unknown",
          muted: true,
          unavailableKind: "error",
          stale: false,
          staleAgo: "",
          tooltip: `${tr("quota.title", "订阅额度")} · ${headline}`,
          shortPct: "",
          shortLabel: tr("quota.unavailableShort", "暂未获取"),
          summary: headline,
          scope: "unavailable",
          activeKind: ctx.kind,
          activeModel: ctx.model,
          activeMachine: ctx.machine,
          hasGlobalAlert: overAlerts.length > 0,
          bottleneck: null,
        };
      }
      return {
        known: false,
        fallback: false,
        min: null,
        level: "unknown",
        muted: false,
        unavailableKind: "",
        stale: false,
        staleAgo: "",
        tooltip: tr("quota.clickToView", "订阅额度 · 点击查看"),
        shortPct: "",
        shortLabel: tr("common.view", "查看"),
        summary: tr("common.view", "查看"),
        scope: "unknown",
        activeKind: ctx.kind,
        activeModel: ctx.model,
        activeMachine: ctx.machine,
        hasGlobalAlert: overAlerts.length > 0,
        bottleneck: null,
      };
    }
    const { items, kindCounts, globalBest } = globalSel;
    const overallMin = globalBest.min;
    const level = (globalBest.over || overallMin === 0) ? "exhausted" : overallMin < LOW_THRESHOLD ? "low" : "normal";
    const ordered = level === "normal" ? items : [...items].sort((a, b) => a.min - b.min);
    const multiMach = groups.length > 1;
    const labelItem = (x) => {
      const showMach = multiMach && (kindCounts.get(x.kind) || 0) > 1 && x.machineName;
      return showMach ? `${x.machineName}/${x.kind} ${x.min}%` : `${x.kind} ${x.min}%`;
    };
    const summary = ordered.slice(0, 3).map(labelItem).join(" · ");
    const prefix = level === "exhausted"
      ? tr("quota.exhaustedPrefix", "额度已用尽")
      : level === "low"
        ? tr("quota.lowPrefix", "额度偏低")
        : tr("quota.title", "订阅额度");
    const staleSuffix = globalBest.staleAgo
      ? ` · ${tr("quota.staleTooltip", "滞后（{ago}）", { ago: globalBest.staleAgo })}`
      : "";
    const warn = level === "low" || level === "exhausted";
    const shortLabel = warn
      ? tr("quota.globalMinEngine", "最低 {kind} {pct}", { kind: globalBest.kind, pct: `${overallMin}%` })
      : `${globalBest.kind} ${overallMin}%`;
    return {
      known: true,
      fallback: false,
      min: overallMin,
      level,
      stale: !!globalBest.stale,
      staleAgo: globalBest.staleAgo || "",
      tooltip: `${prefix} · ${summary}${staleSuffix}`,
      shortPct: `${overallMin}%`,
      shortLabel,
      summary,
      scope: "all",
      activeKind: ctx.kind,
      activeModel: ctx.model,
      activeMachine: ctx.machine,
      hasGlobalAlert: overAlerts.length > 0,
      bottleneck: {
        machine: globalBest.machine,
        kind: globalBest.kind,
        poolIndex: globalBest.best.poolIndex,
        winIndex: globalBest.best.winIndex,
        group: globalBest.best.pool?.group || "",
        label: globalBest.best.win?.label || globalBest.best.win?.id || "",
        compact: !!globalBest.best.pool?.compact_full,
        pct: overallMin,
        over: !!globalBest.over,
        enforcing: !!globalBest.enforcing,
      },
    };
  }

  let hostAPI = null;
  let hostToast = null;
  let hostGetContext = null;
  let hostGetDispatchContext = null;
  let activeContext = { kind: "", model: "", machine: "", source: "" };
  let activeContextSig = "";
  let dispatchContext = { enabled: false, kind: "", model: "", machine: "", source: "dispatch" };
  let dispatchContextSig = "";
  let initialized = false;
  let wired = false;
  let snapshot = { updated_at: "", agents: [], machines: null, magpies: [], token_usage: null, usage_link: null, recent_worker_usage: [] };
  // Per-Magpie explicit refresh state keyed by magpieId: { busy, until, since, error },
  // where since is the upstream sample time when the last refresh started.
  const magpieState = new Map();
  let fetchError = "";
  let isRefreshing = false;
  let lastTrigger = null;
  let pendingCloseTrigger = null;
  let claudeGuideOpen = false;
  let cooldownUntil = 0;
  let cooldownTimer = null;
  let openTickTimer = null;
  let remotePollTimer = null;
  let remotePollCount = 0;
  let quotaReadPending = false;
  let pendingAllFetch = false;
  let remoteQuotaLoaded = false;
  let scrimPress = null;
  let scrimHold = false;
  let scrimHoldTimer = 0;
  let lastScrimDismiss = null;
  let restackingSheet = false;

  function setContext(nextCtx, { silent = false } = {}) {
    const norm = normActiveContext(nextCtx);
    const sig = `${norm.kind}|${norm.model}|${norm.machine}|${norm.source}`;
    if (sig === activeContextSig) return false;
    activeContextSig = sig;
    activeContext = norm;
    if (!silent) {
      fetchMissingQuotaModels();
      renderTriggers();
      const pop = $("#quota-popover");
      if (isPopoverOpen(pop)) renderPopoverBody();
    }
    return true;
  }

  function normDispatchContext(ctx) {
    if (!ctx || typeof ctx !== "object") {
      return { enabled: false, kind: "", model: "", machine: "", source: "dispatch" };
    }
    const enabled = ctx.enabled === true;
    const base = normActiveContext(ctx);
    return {
      enabled,
      kind: enabled ? base.kind : "",
      model: enabled ? base.model : "",
      machine: enabled ? base.machine : "",
      source: "dispatch",
    };
  }

  function setDispatchContext(nextCtx, { silent = false } = {}) {
    const norm = normDispatchContext(nextCtx);
    const sig = `${norm.enabled ? 1 : 0}|${norm.kind}|${norm.model}|${norm.machine}`;
    if (sig === dispatchContextSig) return false;
    dispatchContextSig = sig;
    dispatchContext = norm;
    if (!silent) {
      fetchMissingQuotaModels();
      renderTriggers();
      const pop = $("#quota-popover");
      if (isPopoverOpen(pop)) renderPopoverBody();
    }
    return true;
  }

  function onContextChange() {
    let changed = false;
    if (typeof hostGetContext === "function") {
      try {
        if (setContext(hostGetContext(), { silent: true })) changed = true;
      } catch {}
    }
    if (typeof hostGetDispatchContext === "function") {
      try {
        if (setDispatchContext(hostGetDispatchContext(), { silent: true })) changed = true;
      } catch {}
    }
    if (changed) {
      fetchMissingQuotaModels();
      renderTriggers();
      const pop = $("#quota-popover");
      if (isPopoverOpen(pop)) renderPopoverBody();
    }
    return changed;
  }

  function hasNativePopover(el) {
    return !!(el && typeof el.showPopover === "function" && typeof el.hidePopover === "function");
  }

  function isPopoverOpen(pop) {
    if (!pop) return false;
    if (hasNativePopover(pop)) {
      try { return pop.matches(":popover-open"); } catch {}
    }
    return pop.classList.contains(":popover-open");
  }

  function effectiveSnapshot() {
    return fetchError ? { ...snapshot, fetch_error: fetchError } : snapshot;
  }

  function applyRing(el, val, level, muted = false, fallback = false) {
    if (!el) return;
    el.classList.remove("is-low", "is-exhausted", "is-unknown", "is-unavailable", "is-fallback");
    if (level === "unknown" || val === null || !Number.isFinite(val)) {
      el.classList.add("is-unknown");
      if (muted) el.classList.add("is-unavailable");
      el.setAttribute("value", "0");
      el.style.setProperty("--q-val", "0");
      return;
    }
    const clamped = Math.max(0, Math.min(100, Math.round(val)));
    el.setAttribute("value", String(clamped));
    el.style.setProperty("--q-val", String(clamped));
    if (fallback) {
      el.classList.add("is-fallback");
      return;
    }
    if (level === "low") el.classList.add("is-low");
    if (level === "exhausted") el.classList.add("is-exhausted");
  }

  function composerAlertFromSummary(sum) {
    const activeScoped = sum && (sum.scope === "model" || sum.scope === "agent");
    const urgent = !!(sum && sum.known && !sum.fallback && activeScoped && (sum.level === "low" || sum.level === "exhausted"));
    if (!urgent) {
      return { visible: false, level: "normal", text: "", tooltip: "", ariaLabel: "", min: sum?.min ?? null };
    }
    const text = sum.level === "exhausted"
      ? tr("quota.composerExhausted", "额度已触限")
      : tr("quota.composerLow", "额度仅剩 {pct}", { pct: sum.shortPct });
    const clickHint = tr("quota.composerClickHint", "点击查看订阅额度");
    const tooltip = sum.tooltip ? `${sum.tooltip} · ${clickHint}` : clickHint;
    return {
      visible: true,
      level: sum.level,
      text,
      tooltip,
      ariaLabel: tooltip,
      min: sum.min,
    };
  }

  function composerAlertState(snap, nowMs = Date.now(), activeCtx = null) {
    return composerAlertFromSummary(summarizeQuota(snap, nowMs, activeCtx));
  }

  function dispatchQuotaFromSummary(dSum, enabled) {
    const activeScoped = dSum && (dSum.scope === "model" || dSum.scope === "agent");
    const directKnown = !!(enabled && dSum && dSum.known && !dSum.fallback && activeScoped && dSum.min !== null && Number.isFinite(dSum.min));
    if (!directKnown) {
      return { visible: false, level: "normal", pctText: "", min: null, tooltip: "", ariaLabel: "" };
    }
    const pctText = dSum.shortPct || `${dSum.min}%`;
    const clickHint = tr("quota.composerClickHint", "点击查看订阅额度");
    const tooltip = dSum.tooltip ? `${dSum.tooltip} · ${clickHint}` : `${pctText} · ${clickHint}`;
    const ariaLabel = tooltip.includes(pctText) ? tooltip : `${pctText} · ${tooltip}`;
    return {
      visible: true,
      level: dSum.level || "normal",
      pctText,
      min: dSum.min,
      tooltip,
      ariaLabel,
    };
  }

  function dispatchQuotaState(snap, nowMs = Date.now(), dCtx = null) {
    const norm = normDispatchContext(dCtx);
    if (!norm.enabled || !norm.kind) {
      return { visible: false, level: "normal", pctText: "", min: null, tooltip: "", ariaLabel: "" };
    }
    return dispatchQuotaFromSummary(summarizeQuota(snap, nowMs, norm), true);
  }

  function renderTriggers(nowMs = Date.now()) {
    const snap = effectiveSnapshot();
    const sum = summarizeQuota(snap, nowMs, activeContext);
    const warn = sum.level === "low" || sum.level === "exhausted";
    const danger = sum.level === "exhausted";
    const muted = !!sum.muted;
    const isFallback = !!sum.fallback;
    const showRing = !!sum.known;
    const dispatchQuota = dispatchQuotaState(snap, nowMs, dispatchContext);
    const composerAlert = dispatchQuota.visible
      ? { visible: false, level: "normal", text: "", tooltip: "", ariaLabel: "", min: sum?.min ?? null }
      : composerAlertFromSummary(sum);

    // The sidebar footer and narrow-rail quota triggers carry only the q-ring,
    // whose own color/value already encodes low/exhausted state (#t16489).
    // Fallback triggers stay calmly neutral (is-fallback, never is-low /
    // is-exhausted) so an unrelated engine never flashes alarming red/amber.
    // When no engine has valid numeric quota at all, hide the empty dashed ring
    // instead of occupying space; the full panel stays reachable via the Calico
    // header maintenance menu (#chp-quota-sub) and Settings.
    const navBtn = $("#nav-quota");
    const navRing = $("#nav-quota-ring");
    if (navBtn) {
      navBtn.hidden = !showRing;
      applyRing(navRing, sum.min, sum.level, muted, isFallback);
      navBtn.title = sum.tooltip;
      navBtn.setAttribute("aria-label", sum.ariaLabel || sum.tooltip);
      navBtn.classList.toggle("is-quota-muted", muted);
      navBtn.classList.toggle("is-quota-fallback", isFallback);
      if (!showRing) navBtn.setAttribute("aria-expanded", "false");
    }

    const railBtn = $("#rail-quota");
    const railRing = $("#rail-quota-ring");
    if (railBtn) {
      railBtn.hidden = !showRing;
      applyRing(railRing, sum.min, sum.level, muted, isFallback);
      railBtn.title = sum.tooltip;
      railBtn.setAttribute("aria-label", sum.ariaLabel || sum.tooltip);
      railBtn.classList.toggle("is-quota-muted", muted);
      railBtn.classList.toggle("is-quota-fallback", isFallback);
      if (!showRing) railBtn.setAttribute("aria-expanded", "false");
    }

    // Adjacent dispatch-target quota % (only visible when the dispatch bar toggle
    // is enabled and the target engine/model has direct numeric quota data).
    const dispatchBtn = $("#t-quota");
    if (dispatchBtn) {
      dispatchBtn.hidden = !dispatchQuota.visible;
      dispatchBtn.classList.toggle("is-low", dispatchQuota.visible && dispatchQuota.level === "low");
      dispatchBtn.classList.toggle("is-exhausted", dispatchQuota.visible && dispatchQuota.level === "exhausted");
      dispatchBtn.textContent = dispatchQuota.visible ? dispatchQuota.pctText : "";
      dispatchBtn.title = dispatchQuota.visible ? dispatchQuota.tooltip : "";
      if (dispatchQuota.visible) {
        dispatchBtn.setAttribute("aria-label", dispatchQuota.ariaLabel);
      } else {
        dispatchBtn.removeAttribute?.("aria-label");
        dispatchBtn.setAttribute("aria-expanded", "false");
      }
    }

    // Main composer bottom-bar alert: stays completely hidden unless the active
    // engine/model itself is genuinely low (<20%) or exhausted (0%/over) AND not
    // already unified into the inline dispatch-target quota %.
    const composerBtn = $("#super-quota-alert");
    const composerText = $("#super-quota-alert-text");
    if (composerBtn) {
      composerBtn.hidden = !composerAlert.visible;
      composerBtn.classList.toggle("is-low", composerAlert.visible && composerAlert.level === "low");
      composerBtn.classList.toggle("is-exhausted", composerAlert.visible && composerAlert.level === "exhausted");
      if (composerText) composerText.textContent = composerAlert.visible ? composerAlert.text : "";
      composerBtn.title = composerAlert.visible ? composerAlert.tooltip : "";
      if (composerAlert.visible) {
        composerBtn.setAttribute("aria-label", composerAlert.ariaLabel);
      } else {
        composerBtn.removeAttribute?.("aria-label");
        composerBtn.setAttribute("aria-expanded", "false");
      }
    }

    const pop = $("#quota-popover");
    if (pop && isPopoverOpen(pop) && (
      (!showRing && ((navBtn && lastTrigger === navBtn) || (railBtn && lastTrigger === railBtn))) ||
      (!composerAlert.visible && composerBtn && lastTrigger === composerBtn) ||
      (!dispatchQuota.visible && dispatchBtn && lastTrigger === dispatchBtn)
    )) {
      positionPopover(pop, null);
    }

    // Update secondary quota label inside the Calico head popover maintenance fold if mounted.
    const chpQuotaSub = $("#chp-quota-sub");
    if (chpQuotaSub) {
      chpQuotaSub.textContent = sum.shortLabel || (sum.known ? (warn ? tr("quota.minPct", "最低 {pct}", { pct: sum.shortPct }) : sum.shortPct) : tr("common.view", "查看"));
      chpQuotaSub.title = sum.tooltip;
      chpQuotaSub.classList.toggle("is-low", !isFallback && sum.level === "low");
      chpQuotaSub.classList.toggle("is-exhausted", !isFallback && danger);
      chpQuotaSub.classList.toggle("is-muted", muted);
      chpQuotaSub.classList.toggle("is-fallback", isFallback);
      const chpQuotaBtn = chpQuotaSub.closest?.("button");
      if (chpQuotaBtn) {
        chpQuotaBtn.title = sum.tooltip;
        chpQuotaBtn.setAttribute("aria-description", sum.ariaLabel || sum.tooltip);
      }
    }
  }

  function syncRefreshControls(nowMs = Date.now()) {
    const btn = $("#qp-refresh-btn");
    const upd = $("#qp-updated");
    const cd = $("#qp-cooldown");
    const remSec = Math.max(0, Math.ceil((cooldownUntil - nowMs) / 1000));
    // Normal refresh only re-reads Magpie's cached cards; swap the i18n keys too
    // so a language switch keeps the accurate wording.
    const magpieNote = snapshot.magpies.length
      ? tr("quota.footMagpie", "普通刷新只同步 Magpie 已有读数，不消耗模型额度")
      : "";
    const foot = $('.qp-foot-meta [data-i18n^="quota.foot"]');
    if (foot) {
      foot.setAttribute("data-i18n", magpieNote ? "quota.footMagpie" : "quota.foot");
      foot.textContent = magpieNote || tr("quota.foot", "仅读取本机官方状态，不消耗模型额度");
    }
    if (btn) {
      btn.classList.toggle("is-spinning", isRefreshing);
      btn.disabled = isRefreshing || remSec > 0;
      btn.setAttribute("data-i18n-title", magpieNote ? "quota.footMagpie" : "quota.refreshTitle");
      btn.title = magpieNote || tr("quota.refreshTitle", "手动刷新（不消耗模型额度）");
    }
    if (upd) {
      if (isRefreshing) {
        upd.textContent = tr("quota.syncing", "同步中…");
        upd.title = tr("quota.syncing", "同步中…");
        upd.classList.remove("is-stale");
      } else {
        const fresh = summarizeFreshness(snapshot, nowMs);
        upd.textContent = fresh.text;
        upd.title = fresh.title;
        upd.classList.toggle("is-stale", !!fresh.stale);
      }
    }
    if (cd) {
      cd.textContent = !isRefreshing && remSec > 0 ? tr("quota.cooldown", "{s}s 后可再刷", { s: remSec }) : "";
    }
    paintMagpieButtons(nowMs);
    const magpieCooling = [...magpieState.values()].some((st) => st.until > nowMs);
    if (remSec <= 0 && !magpieCooling && cooldownTimer) {
      clearInterval(cooldownTimer);
      cooldownTimer = null;
    }
  }

  // One 1s timer drives the normal cooldown and every Magpie cooldown (magpieId).
  function startCooldown(seconds, magpieKey) {
    const sec = Number(seconds) || 0;
    if (sec <= 0) return;
    const until = Date.now() + sec * 1000;
    if (magpieKey == null) cooldownUntil = Math.max(cooldownUntil, until);
    else {
      const st = magpieState.get(magpieKey) || { until: 0 };
      st.until = Math.max(st.until || 0, until);
      magpieState.set(magpieKey, st);
    }
    syncRefreshControls();
    if (!cooldownTimer) {
      cooldownTimer = setInterval(() => syncRefreshControls(), 1000);
    }
  }

  const windowPct = (w) => (Number.isFinite(w?.remaining_pct) ? Math.max(0, Math.min(100, Math.round(w.remaining_pct))) : 0);

  // windowView is what the narrow list and the desktop rows both show for one
  // window: its percentage, level, pacing, reset and over-limit tag.
  function windowView(w, nowMs, canShowPacing) {
    const over = isWindowOver(w);
    const pct = windowPct(w);
    const expired = isWindowExpired(w, nowMs);
    const exhausted = over || pct === 0;
    const pace = canShowPacing && !exhausted ? quotaPacing(w, nowMs) : null;
    return {
      over,
      pct,
      expired,
      pace,
      cls: expired ? "" : exhausted ? "is-exhausted" : pct < LOW_THRESHOLD ? "is-low" : "",
      paceTitle: pace ? quotaPacingTitle(pace) : "",
      resetTxt: formatResetCountdown(w.resets_at, pct, nowMs),
      overTag: expired || !over ? "" : w.enforcing ? tr("quota.enforcingTag", "强制限流") : w.over ? tr("quota.overTag", "已超限") : "",
    };
  }

  const consoleLink = (ag) => (isSafeHttpsURL(ag.link_url)
    ? `<a class="qa-link" href="${esc(ag.link_url)}" target="_blank" rel="noopener noreferrer">${esc(ag.link_text ? locQ(ag.link_text) : tr("quota.consoleLink", "控制台 ↗"))}</a>`
    : "");
  const claudeGuideToggle = () => `<button type="button" class="qa-link" data-quota-guide="claude" aria-expanded="${claudeGuideOpen}">${esc(claudeGuideOpen ? tr("quota.hideGuide", "收起说明") : tr("int.guide", "说明"))}</button>`;
  const claudeGuide = (cls = "qa-guide") => (claudeGuideOpen
    ? `<div class="${cls}">${esc(getClaudeOptinGuide()).replace("~/.claude/settings.json", "<code>~/.claude/settings.json</code>")}</div>`
    : "");

  function renderAgentSection(ag, mg, { nowMs, sum, bn, isScopedActive, bnTagText }) {
    let agMin = Infinity;
    let anyExpired = false;
    let anyOver = false;
    let activeWin = 0;
    if (ag.status === "ok" && Array.isArray(ag.pools)) {
      for (const p of ag.pools) {
        for (const w of (p.windows || [])) {
          if (isWindowExpired(w, nowMs)) {
            anyExpired = true;
            continue;
          }
          const over = isWindowOver(w);
          if (over) anyOver = true;
          if (typeof w.remaining_pct === "number" || over) {
            activeWin++;
            const val = over ? 0 : w.remaining_pct;
            if (val < agMin) agMin = val;
          }
        }
      }
    }
    const agLevel = activeWin > 0
      ? ((anyOver || agMin === 0) ? "exhausted" : agMin < LOW_THRESHOLD ? "low" : "normal")
      : (anyExpired ? "expired" : "normal");

    let stateHtml = "";
    if (agLevel === "exhausted") stateHtml = `<span class="qa-state is-exhausted">${esc(tr("quota.stateExhausted", "已触限"))}</span>`;
    else if (agLevel === "low") stateHtml = `<span class="qa-state is-low">${esc(tr("quota.stateLow", "余量偏低"))}</span>`;
    else if (agLevel === "expired") stateHtml = `<span class="qa-state">${esc(tr("quota.stateExpired", "已到重置点"))}</span>`;

    const sameMachine = !bn || (bn.machine || "") === (mg.machine || "");
    const isActiveAg = !!(bn && sameMachine && ag.kind === bn.kind && isScopedActive);
    const activeModelBadge = isActiveAg && sum.activeModel
      ? `<span class="qa-model" title="${esc(sum.activeModel)}">${esc(shortModelLabel(sum.activeModel))}</span>`
      : "";

    // Magpie accounts only ever show their own sample time, never the panel's.
    const fallbackTs = mg.magpie ? "" : (mg.updated_at || snapshot?.updated_at || "");
    const agUpdatedAt = ag.updated_at || fallbackTs;
    const canShowPacing = mg.online !== false && !isAgentStale(ag, nowMs, agUpdatedAt);
    const idPrefix = mg.idPrefix ?? (mg.machine ? `${mg.machine}-` : "");
    const linkHtml = consoleLink(ag);

    let innerHtml = "";
    let hasMeters = false;
    if (ag.status === "ok" && Array.isArray(ag.pools) && ag.pools.length) {
      const rows = [];
      let wIdx = 0;
      for (let poolIdx = 0; poolIdx < ag.pools.length; poolIdx++) {
        const pool = ag.pools[poolIdx];
        if (pool.compact_full) {
          const label = pool.group
            ? tr("quota.poolFullGroup", "{group} 池 · 100% 满额", { group: pool.group })
            : tr("quota.poolFullOther", "其余模型池 · 100% 满额");
          const isBnPool = !!(bn && sameMachine && bn.kind === ag.kind && bn.poolIndex === poolIdx);
          if (isBnPool) {
            rows.push(`
              <div class="qm-compact is-bottleneck" data-quota-bottleneck="true">
                <span class="qm-left">
                  <span class="qm-lbl">${esc(label)}</span>
                  <span class="qm-tag">${esc(bnTagText)}</span>
                </span>
              </div>
            `);
          } else {
            rows.push(`<div class="qm-compact"><span>${esc(label)}</span></div>`);
          }
          continue;
        }
        const wins = pool.windows || [];
        for (let winIdx = 0; winIdx < wins.length; winIdx++) {
          const w = wins[winIdx];
          wIdx++;
          const { over, pct, expired, cls, pace, paceTitle, resetTxt, overTag } = windowView(w, nowMs, canShowPacing);
          const paceMarkHtml = pace
            ? `<span class="qm-pace-mark" aria-hidden="true" style="inset-inline-start:${Number(pace.expected.toFixed(2))}%"></span>`
            : "";
          const isBnWin = !expired && !!(bn && sameMachine && bn.kind === ag.kind && bn.poolIndex === poolIdx && bn.winIndex === winIdx);
          const winLbl = locQ(w.label || w.id);
          const title = pool.group ? `${pool.group} · ${winLbl}` : winLbl;
          const lblId = `qm-${esc(idPrefix + ag.kind)}-${wIdx}`;
          const baseValText = tr("quota.progressAria", "剩余 {pct}%{reset}", {
            pct,
            reset: resetTxt ? tr("quota.progressComma", "，{reset}", { reset: resetTxt }) : "",
          });
          const valText = [
            baseValText,
            isBnWin ? tr("quota.progressBottleneck", "，{tag}", { tag: bnTagText }) : "",
            paceTitle ? tr("quota.progressComma", "，{reset}", { reset: paceTitle }) : "",
          ].join("");
          const rowCls = [
            "qm-row",
            expired ? "is-expired" : "",
            !expired && over ? "is-over" : "",
            isBnWin ? "is-bottleneck" : "",
            (isBnWin || (!expired && over)) && cls ? cls : "",
          ].filter(Boolean).join(" ");
          const overTagHtml = overTag ? `<span class="qm-tag is-exhausted">${esc(overTag)}</span>` : "";
          rows.push(`
            <div class="${rowCls}"${isBnWin ? ' data-quota-bottleneck="true"' : ""}${!expired && over ? ' data-quota-over="true"' : ""}${paceTitle ? ` title="${esc(paceTitle)}"` : ""}>
              <div class="qm-top">
                <span class="qm-left">
                  <span class="qm-lbl" id="${lblId}">${esc(title)}</span>
                  ${overTagHtml}
                  ${isBnWin ? `<span class="qm-tag${cls ? " " + cls : ""}">${esc(bnTagText)}</span>` : ""}
                  ${resetTxt ? `<span class="qm-reset">${esc(resetTxt)}</span>` : ""}
                </span>
                <span class="qm-pct ${cls}">${pct}%</span>
              </div>
              <div class="qm-meter">
                <progress class="q-bar ${cls}" value="${pct}" max="100" aria-labelledby="${lblId}" aria-valuetext="${esc(valText)}"></progress>
                ${paceMarkHtml}
              </div>
            </div>
          `);
        }
      }
      if (rows.length > 0) {
        hasMeters = true;
        innerHtml = `<div class="qa-meters">${rows.join("")}</div>`;
        if (ag.note) {
          innerHtml += `<div class="qa-note is-sub"><span>${esc(locQ(ag.note))}</span></div>`;
        }
      }
    }

    const unavailKind = hasMeters ? "" : classifyUnavailableAgent(ag, nowMs);
    const isUnavailableSec = !hasMeters && unavailKind === "error";

    if (!hasMeters) {
      if (ag.status === "optin") {
        innerHtml = `
          <div class="qa-note">
            <span>${esc(ag.note ? locQ(ag.note) : tr("quota.optinFallback", "按对话被动同步 · 未开启状态行采集"))}</span>
            ${claudeGuideToggle()}
          </div>
          ${claudeGuide()}
        `;
      } else if (ag.status === "external") {
        innerHtml = `
          <div class="qa-note">
            <span>${esc(ag.note ? locQ(ag.note) : tr("quota.externalFallback", "CLI 未开放实时额度接口"))}</span>
            ${linkHtml}
          </div>
        `;
      } else if (isUnavailableSec) {
        const headline = tr("quota.unavailableHeadline", "暂未获取到额度");
        const rawDetail = ag.note ? locQ(ag.note).trim() : "";
        const showDetail = rawDetail && rawDetail !== headline && rawDetail !== tr("quota.unavailFallback", "暂不可用");
        innerHtml = `
          <div class="qa-note is-unavailable" data-quota-unavailable="true">
            <span class="qa-unavail-msg">${esc(headline)}</span>
            ${linkHtml}
          </div>
          ${showDetail ? `<div class="qa-err-detail" data-quota-err-detail="true" title="${esc(rawDetail)}">${esc(rawDetail)}</div>` : ""}
        `;
      } else {
        innerHtml = `
          <div class="qa-note">
            <span>${esc(ag.note ? locQ(ag.note) : tr("quota.noRollingFallback", "当前无周期额度"))}</span>
            ${linkHtml}
          </div>
        `;
      }
    }

    const agStale = !isUnavailableSec && isAgentStale(ag, nowMs, fallbackTs);
    const updatedHtml = agUpdatedAt
      ? `<time class="qa-updated${agStale ? " is-stale" : ""}" datetime="${esc(agUpdatedAt)}" title="${esc(agUpdatedAt)}">${esc(formatUpdatedAgo(agUpdatedAt, nowMs))}</time>`
      : (mg.magpie ? `<span class="qa-updated is-stale">${esc(tr("quota.sampledUnknown", "采样时间未知"))}</span>` : "");
    const staleHtml = agStale
      ? `<span class="qa-stale" data-quota-stale="true">${esc(tr("quota.staleBadge", "滞后"))}</span>`
      : "";
    const statusAttr = isUnavailableSec ? "unavailable" : (ag.status || "");

    return `
      <section class="qa-sec${isActiveAg ? " is-active-agent" : ""}${agStale ? " is-stale" : ""}${isUnavailableSec ? " is-unavailable" : ""}" data-quota-kind="${esc(ag.kind)}" data-quota-status="${esc(statusAttr)}"${mg.machine ? ` data-quota-machine="${esc(mg.machine)}"` : ""}>
        <div class="qa-head">
          <div class="qa-id">
            <h3 class="qa-name">${esc(ag.name || ag.kind)}</h3>
            ${ag.plan ? `<span class="qa-plan">${esc(locQ(ag.plan))}</span>` : ""}
            ${activeModelBadge}
          </div>
          <div class="qa-meta">
            ${updatedHtml}
            ${staleHtml}
            ${stateHtml}
          </div>
        </div>
        ${innerHtml}
      </section>
    `;
  }

  // The desktop success tick holds 1.5s, then crossfades 150ms back into the cloud (quota.css).
  const MAGPIE_OK_MS = 1650;

  function magpieButtonState(id, nowMs) {
    const st = magpieState.get(id);
    const busy = !!st?.busy;
    const remSec = Math.max(0, Math.ceil(((st?.until || 0) - nowMs) / 1000));
    const okMs = nowMs - (st?.okAt || -Infinity);
    return {
      busy,
      remSec,
      okMs: okMs < MAGPIE_OK_MS ? Math.max(0, okMs) : null, // ms since a confirmed upstream sample, while the tick shows
      disabled: busy || remSec > 0,
      label: busy
        ? tr("quota.syncing", "同步中…")
        : remSec > 0
          ? tr("quota.cooldown", "{s}s 后可再刷", { s: remSec })
          : tr("quota.magpieRefresh", "刷新 Magpie"),
    };
  }

  // machineNote explains a machine group without agents: its error, or why empty.
  function machineNote(mg) {
    if (mg.error) {
      const headline = tr("quota.unavailableHeadline", "暂未获取到额度");
      const detail = locQ(mg.error);
      const showDetail = detail && detail !== headline;
      return `<div class="qm-machine-msg is-unavailable" data-quota-unavailable="true"><div class="qa-note is-unavailable"><span class="qa-unavail-msg">${esc(headline)}</span></div>${showDetail ? `<div class="qa-err-detail" data-quota-err-detail="true" title="${esc(detail)}">${esc(detail)}</div>` : ""}</div>`;
    }
    const emptyTxt = mg.refreshing
      ? tr("quota.emptyLoading", "正在读取本机 Agent 订阅额度…")
      : tr("quota.emptyNone", "未检测到支持额度查询的本机 Agent");
    return `<div class="qa-note qm-machine-msg"><span>${esc(emptyTxt)}</span></div>`;
  }

  // magpieNotes renders a source's own messages: the last explicit refresh's
  // outcome, kept until a newer upstream sample arrives, and why an account
  // list is empty.
  function magpieNotes(mp, btn) {
    const st = magpieState.get(magpieId(mp));
    const settled = !btn.busy && st?.since != null && magpieSampleMs(mp) <= st.since;
    const errText = (settled && st.error) || mp.error || "";
    let head = "";
    if (errText) {
      const headline = mp.accounts.length
        ? tr("quota.magpieErrorKept", "Magpie 刷新失败，显示上次结果")
        : tr("quota.unavailableHeadline", "暂未获取到额度");
      const detail = locQ(errText);
      head = `<div class="qm-machine-msg is-unavailable" data-quota-unavailable="true"><div class="qa-note is-unavailable"><span class="qa-unavail-msg">${esc(headline)}</span></div>${detail !== headline ? `<div class="qa-err-detail" data-quota-err-detail="true" title="${esc(detail)}">${esc(detail)}</div>` : ""}</div>`;
    } else if (settled) {
      head = `<div class="qa-note is-sub qm-machine-msg" data-magpie-no-sample="true"><span>${esc(tr("quota.magpieNoNewSample", "已读取 {name} 的额度，未取得新采样", { name: mp.name || "Magpie" }))}</span></div>`;
    }
    const msg = btn.busy
      ? tr("quota.magpieLoading", "正在向 Magpie 上游查询…")
      : tr("quota.magpieEmpty", "Magpie 暂无可见账号");
    const empty = mp.accounts.length || errText ? "" : `<div class="qa-note qm-machine-msg"><span>${esc(msg)}</span></div>`;
    return { head, empty };
  }

  function renderMagpieGroup(mp, idx, { nowMs, groups, multiMach }) {
    const id = magpieId(mp);
    const btn = magpieButtonState(id, nowMs);
    const name = mp.name || "Magpie";
    const machName = multiMach && mp.machine
      ? (groups.find((g) => g.machine === mp.machine)?.name || mp.machine)
      : "";
    const notes = magpieNotes(mp, btn);
    const mg = { machine: mp.machine || "", online: true, updated_at: "", magpie: true, idPrefix: `mp${idx}-` };
    const ctx = { nowMs, sum: {}, bn: null, isScopedActive: false, bnTagText: "" };
    const list = mp.accounts.length ? mp.accounts.map((ag) => renderAgentSection(ag, mg, ctx)).join("") : notes.empty;
    return `
      <div class="qm-machine-group qm-magpie" data-quota-magpie="${esc(id)}">
        <div class="qm-machine-head">
          <span class="qm-machine-id">
            <span class="qm-machine-name" title="${esc(mp.fetched_at || "")}">${esc(name)}</span>
            ${machName ? `<span class="qm-machine-tag">${esc(machName)}</span>` : ""}
            ${mp.stale ? `<span class="qa-stale" data-quota-stale="true">${esc(tr("quota.staleBadge", "滞后"))}</span>` : ""}
          </span>
          ${magpieRefreshButton(id, btn, name, "qm-magpie-refresh", '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 11a8 8 0 1 0 2 5.3"/><path d="M20 4v7h-7"/></svg>')}
        </div>
        ${notes.head}${list}
      </div>
    `;
  }

  // Refreshes one source upstream; paintMagpieButtons repaints it in place.
  function magpieRefreshButton(id, btn, name, cls, icon) {
    return `<button type="button" class="${cls}${btn.busy ? " is-spinning" : ""}" data-magpie-refresh="${esc(id)}"${btn.disabled ? " disabled" : ""} title="${esc(tr("quota.magpieRefreshTitle", "向 Magpie 上游重新查询所有可见账号的额度；普通刷新只读取已有卡片"))}" aria-label="${esc(tr("quota.magpieRefreshAria", "刷新 {name}（向上游重新查询）", { name }))}">${icon}<span class="qm-magpie-refresh-lbl">${esc(btn.label)}</span></button>`;
  }

  // Cooldown ticks repaint only the Magpie buttons, keeping focus and hover intact.
  function paintMagpieButtons(nowMs = Date.now()) {
    const body = $("#qp-body");
    for (const el of body?.querySelectorAll?.("[data-magpie-refresh]") || []) {
      const btn = magpieButtonState(el.getAttribute("data-magpie-refresh"), nowMs);
      el.disabled = btn.disabled;
      el.classList.toggle("is-spinning", btn.busy);
      const lbl = el.querySelector?.(".qm-magpie-refresh-lbl");
      if (lbl) lbl.textContent = btn.label;
    }
  }

  function renderFooterUsage() {
    const row = $("#qp-usage-row");
    if (!row) return;
    const summaryEl = $("#qp-usage-summary");
    const linkEl = $("#qp-usage-link");
    const linkNameEl = $("#qp-usage-link-name");
    const summaryText = formatTokenUsageSummary(snapshot?.token_usage);
    const link = resolveUsageLink(snapshot);
    if (!summaryText && !link) {
      row.hidden = true;
      if (summaryEl) {
        summaryEl.hidden = true;
        summaryEl.textContent = "";
        summaryEl.title = "";
      }
      if (linkEl) {
        linkEl.hidden = true;
        linkEl.removeAttribute?.("href");
        linkEl.title = "";
      }
      if (linkNameEl) linkNameEl.textContent = "";
      return;
    }
    row.hidden = false;
    if (summaryEl) {
      summaryEl.hidden = !summaryText;
      summaryEl.textContent = summaryText;
      summaryEl.title = summaryText;
    }
    if (linkEl) {
      if (link) {
        linkEl.hidden = false;
        linkEl.setAttribute("href", link.url);
        linkEl.title = tr("quota.usageLinkTitle", "打开 {name}", { name: link.name });
        if (linkNameEl) linkNameEl.textContent = link.name;
      } else {
        linkEl.hidden = true;
        linkEl.removeAttribute?.("href");
        linkEl.title = "";
        if (linkNameEl) linkNameEl.textContent = "";
      }
    }
  }

  // ─── Desktop grouped overview (the narrow sheet keeps the flat list) ───
  // One collapsible block per machine and per Magpie source. Every window of
  // an agent with a reading is one row in the same columns: window, bar,
  // percentage and reset. Machine agents without a reading say why; Magpie
  // accounts without one wait behind a secondary fold.
  const QUOTA_FOLDS_KEY = "calico.quotaFolds";
  const overviewIcon = (d) => `<svg viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="${d}"/></svg>`;
  const ICON_DISCLOSE = overviewIcon("M9 5l7 7-7 7");
  // One icon box for the Magpie upstream button; quota.css animates the arrow
  // while busy and the tick (rendered only while okMs is set) after a success.
  const UPSTREAM_CLOUD = '<g class="cq-up"><path d="M6.6 17.5A4.6 4.6 0 1 1 7.05 8.32A5 5 0 0 1 16.95 8.32A4.6 4.6 0 1 1 17.4 17.5"/><path class="cq-arrow" d="M12 10v7m-3-3 3 3 3-3"/></g>';
  const upstreamIcon = (okMs) => (okMs == null
    ? `<svg viewBox="0 0 24 24" aria-hidden="true">${UPSTREAM_CLOUD}</svg>`
    : `<svg viewBox="0 0 24 24" aria-hidden="true" class="is-ok" style="--okt:-${okMs}ms">${UPSTREAM_CLOUD}<path class="cq-tick" d="M5.5 12.3l4.2 4.2 8.8-9"/></svg>`);
  const QUOTA_LOGOS = {
    codex: '<rect width="22" height="22" x="1" y="1" rx="6.5" fill="currentColor"/><path d="m6.5 8 4 4-4 4M12.5 16H18" fill="none" stroke-width="1.95" stroke-linecap="round" stroke-linejoin="round" style="stroke:var(--float-panel, var(--pin-list-bg))"/>',
    agy: '<g fill="none" stroke-width="4" stroke-linecap="round"><path stroke="#4184f4" d="M2.6 18.5C6 16 7.4 11 9.6 6.3"/><path stroke="#e65a48" d="M9.55 6.4c1.6-3.7 3.8-3.5 5.15-.1"/><path stroke="#f5ad25" d="M14.75 6.4c.82 2.36 1.86 5.26 2.84 7.15"/><path stroke="#38a775" d="M17.6 13.6a12 12 0 0 0 3.8 4.9"/></g>',
    claude: `<g fill="#D97755" stroke="none" transform="translate(12 12)">${Array.from({ length: 12 }, (_, i) => `<path d="M-1.5.2 -1.15-${i % 3 === 2 ? "9.8 .9-9.5" : "11.4 .9-11.1"} 1.25.4Z" transform="rotate(${i * 30 + 10})"/>`).join("")}</g>`,
    other: '<rect x="3" y="3" width="18" height="18" rx="5.5" fill="none" stroke="currentColor" stroke-width="1.75"/><circle cx="12" cy="12" r="2.5" fill="currentColor"/>',
  };
  let quotaFolds = null; // manual group choices (key -> open), saved locally
  const magpieFoldDefaults = new Map(); // Magpie key -> collapsed, fixed by its first reading
  const openOthers = new Set();

  function groupFolds() {
    if (!quotaFolds) {
      quotaFolds = new Map();
      try {
        const saved = JSON.parse(localStorage.getItem(QUOTA_FOLDS_KEY) || "{}");
        for (const [k, v] of Object.entries(saved || {})) if (typeof v === "boolean") quotaFolds.set(k, v);
      } catch {}
    }
    return quotaFolds;
  }

  function isGroupOpen(key) {
    const folds = groupFolds();
    return folds.has(key) ? folds.get(key) : !magpieFoldDefaults.get(key);
  }

  function setGroupOpen(key, open) {
    const folds = groupFolds();
    folds.delete(key);
    folds.set(key, open);
    for (const k of folds.keys()) {
      if (folds.size <= 64) break;
      folds.delete(k);
    }
    try { localStorage.setItem(QUOTA_FOLDS_KEY, JSON.stringify(Object.fromEntries(folds))); } catch {}
  }

  // Readable: not past its reset, with a percentage or an over flag (0% counts).
  function isReadableWindow(win, nowMs) {
    return !isWindowExpired(win, nowMs) && (isWindowOver(win) || Number.isFinite(win?.remaining_pct));
  }

  // An expired window keeps its row (without a reading) until the next refresh.
  const isShownWindow = (win, nowMs) => isReadableWindow(win, nowMs) || isWindowExpired(win, nowMs);

  // overviewEntries returns null when no window counts (shown: any row for a
  // machine agent; readable: a Magpie account, else it waits behind the fold),
  // else the pool indices of each entry: one entry for all pools when there is
  // an unscoped one (the scoped pools then name their rows), else one per pool.
  function overviewEntries(ag, nowMs, counts) {
    const pools = ag?.status === "ok" && Array.isArray(ag.pools) ? ag.pools : [];
    if (!pools.some((p) => (p?.windows || []).some((w) => counts(w, nowMs)))) return null;
    const main = pools.findIndex((p) => !p?.group);
    if (main >= 0) return [[main, ...pools.flatMap((_, i) => (i === main ? [] : [i]))]];
    return pools.flatMap((p, i) => ((p.windows || []).some((w) => isShownWindow(w, nowMs)) ? [[i]] : []));
  }

  function overviewItems(agents, nowMs, counts = isShownWindow) {
    const items = agents.map((ag) => ({ ag, entries: overviewEntries(ag, nowMs, counts) }));
    const rest = items.filter((it) => !it.entries);
    return {
      rowItems: items.filter((it) => it.entries),
      rest,
      issues: rest.filter((it) => classifyUnavailableAgent(it.ag, nowMs) === "error").length,
    };
  }

  const overviewName = (ag) => String(ag.name || ag.kind || "").replace(/^Claude(?: Code)?\s*·\s*/, "Claude ");

  function overviewLogo(kind) {
    const k = normalizeQuotaKind(String(kind || "").replace(/-\d+$/, ""));
    return `<span class="cq-logo"><svg viewBox="0 0 24 24" aria-hidden="true">${QUOTA_LOGOS[k] || QUOTA_LOGOS.other}</svg></span>`;
  }

  function overviewIdentity(ag, sub, span = 1) {
    return `<span class="cq-id"${span > 1 ? ` style="grid-row:span ${span}"` : ""}>${overviewLogo(ag.kind)}<span><b>${esc(overviewName(ag))}</b>${sub ? `<small>${esc(sub)}</small>` : ""}</span></span>`;
  }

  // One window row: label, bar with its pacing mark, percentage and reset.
  // The bar carries the spoken reading, so the visible numbers stay silent.
  function overviewWindowRow(w, label, nowMs, canShowPacing, bnTag = "") {
    const v = windowView(w, nowMs, canShowPacing);
    const bn = bnTag && !v.expired;
    const lbl = bn
      ? `<span class="cq-lbl is-bn" data-quota-bottleneck="true" title="${esc(label)}">${esc(label)}</span>`
      : `<span class="cq-lbl" title="${esc(label)}">${esc(label)}</span>`;
    if (v.expired) {
      const due = tr("quota.resetDue", "已到重置点，待刷新");
      return `${lbl}<span class="cq-bar" role="img" aria-label="${esc(`${label} ${due}`)}"></span><span class="cq-pct" aria-hidden="true">—</span><span class="cq-time" title="${esc(due)}" aria-hidden="true">${esc(tr("quota.resetDueShort", "待刷新"))}</span>`;
    }
    const reset = v.resetTxt || tr("quota.resetUnknown", "重置时间未知");
    const comma = (s) => (s ? tr("quota.progressComma", "，{reset}", { reset: s }) : "");
    const aria = `${label} ${tr("quota.progressAria", "剩余 {pct}%{reset}", { pct: v.pct, reset: comma(reset) })}${comma(bn ? bnTag : "")}${comma(v.overTag)}${comma(v.paceTitle)}`;
    const mark = v.pace ? `<i class="cq-pace" style="inset-inline-start:${Number(v.pace.expected.toFixed(2))}%"></i>` : "";
    const cls = v.cls ? ` ${v.cls}` : "";
    // Pacing never shows on an exhausted window, so the hover carries its over tag instead.
    const hover = v.paceTitle || v.overTag;
    return `${lbl}<span class="cq-bar${cls}" style="--pct:${v.pct}%" role="img" aria-label="${esc(aria)}"${hover ? ` title="${esc(hover)}"` : ""}>${mark}</span>` +
      `<span class="cq-pct${cls}" aria-hidden="true">${v.pct}%</span><span class="cq-time" aria-hidden="true">${esc(reset)}</span>`;
  }

  // An entry: the agent, or one of its scoped pools, beside its window rows.
  // In an agent-wide entry the scoped pools' rows carry the pool name. The
  // bottleneck tags the entry and marks its exact window row.
  function overviewEntry(ag, pis, { mg, ctx, stale, note }) {
    const { nowMs, bn, bnTagText } = ctx;
    const head = ag.pools[pis[0]];
    const scoped = !!head.group;
    const pacing = mg.online !== false && !stale;
    const isBn = !!bn && (bn.machine || "") === (mg.machine || "") && bn.kind === ag.kind && pis.includes(bn.poolIndex);
    const rows = pis.flatMap((pi) => {
      const pool = ag.pools[pi];
      return (pool.windows || []).flatMap((w, wi) => {
        if (!isShownWindow(w, nowMs)) return [];
        const winLbl = locQ(w.label || w.id);
        const bnTag = isBn && bn.poolIndex === pi && bn.winIndex === wi ? bnTagText : "";
        return [overviewWindowRow(w, pool.group && !scoped ? `${pool.group} · ${winLbl}` : winLbl, nowMs, pacing, bnTag)];
      });
    });
    const sub = [
      scoped ? head.group : locQ(ag.plan || ""),
      isBn ? bnTagText : "",
      stale ? tr("quota.staleBadge", "滞后") : "",
      // The source heading dates its newest sample; an account without one says
      // so, unless no account has one and the heading already does.
      mg.sampled && !ag.updated_at ? tr("quota.sampledUnknown", "采样时间未知") : "",
    ].filter(Boolean).join(" · ");
    return `<div class="cq-ent" data-quota-kind="${esc(ag.kind)}">${overviewIdentity(ag, sub, rows.length)}${rows.join("")}${note}</div>`;
  }

  // agentStatus says why an agent has no reading.
  function agentStatus(ag, nowMs) {
    const kind = classifyUnavailableAgent(ag, nowMs);
    const text = ag.note
      ? locQ(ag.note)
      : kind === "optin" ? tr("quota.optinFallback", "按对话被动同步 · 未开启状态行采集")
        : kind === "external" ? tr("quota.externalFallback", "CLI 未开放实时额度接口")
          : kind === "error" ? tr("quota.unavailableHeadline", "暂未获取到额度")
            : kind === "expired" ? tr("quota.stateExpired", "已到重置点") : tr("quota.noRollingFallback", "当前无周期额度");
    return { kind, text };
  }

  // A machine agent without a reading keeps its row and says why, beside its
  // console link or the Claude opt-in guide. An error reads as unknown, not as
  // an alarm: a muted headline over its reason, as in the narrow list.
  function overviewStatusEntry(ag, nowMs) {
    const { kind, text } = agentStatus(ag, nowMs);
    const error = kind === "error";
    const headline = error ? tr("quota.unavailableHeadline", "暂未获取到额度") : text;
    const detail = error && text !== headline && text !== tr("quota.unavailFallback", "暂不可用")
      ? `<small class="qa-err-detail" data-quota-err-detail="true" title="${esc(text)}">${esc(text)}</small>`
      : "";
    const optin = kind === "optin";
    return `<div class="cq-ent cq-stat${error ? " is-unavailable" : ""}" data-quota-kind="${esc(ag.kind)}">${overviewIdentity(ag, locQ(ag.plan || ""), detail ? 2 : 1)}` +
      `<span class="cq-status"><span title="${esc(headline)}">${esc(headline)}</span>${consoleLink(ag)}${optin ? claudeGuideToggle() : ""}</span>${detail}` +
      `${optin ? claudeGuide("qa-guide cq-guide") : ""}</div>`;
  }

  function overviewMutedRow(ag, nowMs) {
    const { kind, text } = agentStatus(ag, nowMs);
    return `<div class="cq-mutedrow"><span>${esc(overviewName(ag))}</span><small${kind === "error" ? ' class="cq-bad"' : ""} title="${esc(text)}">${esc(text)}</small></div>`;
  }

  const issueBadge = (n) => (n ? ` <span class="cq-issue">${esc(tr("quota.issueCount", "{n} 个异常", { n }))}</span>` : "");

  // An open block: agents with readings, then the machine agents without one,
  // or for Magpie, the accounts without one behind a secondary fold.
  function overviewBody(set, key, mg, ctx) {
    const fallbackTs = mg.magpie ? "" : (mg.updated_at || snapshot?.updated_at || "");
    const html = set.rowItems.map(({ ag, entries }) => {
      const stale = isAgentStale(ag, ctx.nowMs, fallbackTs);
      const note = ag.note ? `<small class="cq-note">${esc(locQ(ag.note))}</small>` : "";
      return entries.map((pis, i) => overviewEntry(ag, pis, { mg, ctx, stale, note: i === entries.length - 1 ? note : "" })).join("");
    });
    if (!mg.magpie) {
      html.push(...set.rest.map(({ ag }) => overviewStatusEntry(ag, ctx.nowMs)));
    } else if (set.rest.length) {
      const muted = set.rest.map(({ ag }) => overviewMutedRow(ag, ctx.nowMs)).join("");
      if (!html.length) return muted;
      const open = openOthers.has(key);
      html.push(`<button type="button" class="cq-others" data-quota-others="${esc(key)}" data-qo="${esc(`o:${key}`)}" aria-expanded="${open}">${ICON_DISCLOSE}${esc(tr("quota.otherAccounts", "其他 {n} 个账号", { n: set.rest.length }))}${issueBadge(set.issues)}</button>${open ? muted : ""}`);
    }
    return html.join("");
  }

  // The heading's right side: the folded block's counts, or the open one's meta.
  function overviewBlock({ key, attrs, title, extra = "", count, issues, meta = "", notes = "", body }) {
    const open = isGroupOpen(key);
    const fold = `data-quota-fold="${esc(key)}" data-qo="${esc(`g:${key}`)}"`;
    const side = open ? meta : `<button type="button" class="cq-closed" ${fold} aria-expanded="false">${esc(count)}${issueBadge(issues)}</button>`;
    return `<section ${attrs}><div class="cq-heading"><button type="button" class="cq-disclose" ${fold} aria-expanded="${open}">${ICON_DISCLOSE}${title}</button>${extra}${side}</div>${notes}${open ? body() : ""}</section>`;
  }

  // Local machine first, then remote machines, then Magpie sources. Sources
  // whose first reading was mostly empty follow the readable ones; that order
  // is fixed by data, so a click or a saved choice never moves a block.
  function renderQuotaOverview(groups, magpies, ctx) {
    const { nowMs } = ctx;
    const out = [];
    const multiMach = groups.length > 1;
    const localTag = tr("quota.localTag", "本机");
    for (const mg of [...groups.filter((g) => g.local), ...groups.filter((g) => !g.local)]) {
      // Codex leads each list, as the approved layout shows; the rest keep the
      // snapshot order (the source array itself is never reordered).
      const shown = visibleAgents(mg);
      const leads = (ag) => normalizeQuotaKind(ag?.kind) === "codex";
      const agents = [...shown.filter(leads), ...shown.filter((ag) => !leads(ag))];
      if (!agents.length && !mg.error && mg.magpies.length) continue;
      // A lone machine is simply "本机": its hostname adds nothing. With more
      // than one, the name leads and the tag follows unless it repeats it.
      const mName = !multiMach && mg.local
        ? localTag
        : (mg.name || (mg.local ? tr("quota.localMachine", "本机") : mg.machine));
      const set = overviewItems(agents, nowMs);
      const key = `m|${encodeURIComponent(mg.machine)}`;
      const quotas = set.rowItems.reduce((n, it) => n + it.entries.length, 0);
      out.push(overviewBlock({
        key,
        attrs: `class="cq-block" data-quota-machine-group="${esc(mg.machine || "local")}"`,
        title: esc(mName) +
          (mg.local && mg.name && mName !== localTag ? `<span class="cq-origin">${esc(localTag)}</span>` : ""),
        extra: mg.refreshing ? `<span class="qm-machine-status">${esc(tr("quota.syncing", "同步中…"))}</span>` : "",
        count: quotas
          ? tr("quota.quotaCount", "{n} 组额度", { n: quotas })
          : tr("quota.agentCount", "{n} 个 Agent", { n: agents.length }),
        issues: set.issues + (mg.error && !agents.length ? 1 : 0),
        body: () => (agents.length ? overviewBody(set, key, mg, ctx) : machineNote(mg)),
      }));
    }
    const labels = magpieLabels(magpies, groups);
    const late = [];
    magpies.forEach((mp, idx) => {
      const id = magpieId(mp);
      const key = `s|${encodeURIComponent(mp.machine)}|${encodeURIComponent(mp.source_id)}`;
      const set = overviewItems(mp.accounts, nowMs, isReadableWindow);
      if (!magpieFoldDefaults.has(key) && !mp.error && mp.accounts.length) {
        magpieFoldDefaults.set(key, mp.accounts.length >= 3 && set.rest.length * 2 > mp.accounts.length);
      }
      const { name, qualifier } = labels[idx];
      const btn = magpieButtonState(id, nowMs);
      const notes = magpieNotes(mp, btn);
      // Accounts carry the upstream sample time; the newest one dates the source.
      const sampleMs = magpieSampleMs(mp);
      const sampled = Number.isFinite(sampleMs) ? new Date(sampleMs).toISOString() : "";
      const mg = { machine: mp.machine || "", online: true, updated_at: "", magpie: true, sampled, idPrefix: `mp${idx}-` };
      const mctx = { nowMs, sum: {}, bn: null, isScopedActive: false, bnTagText: "" };
      const label = qualifier ? `${name} · ${qualifier}` : name;
      // A name that already reads "Magpie" (the default, with or without a
      // qualifier) says where it comes from; the source tag would just repeat it.
      const origin = /^magpie\b/i.test(name) ? "" : `<span class="cq-origin">Magpie</span>`;
      const meta = !mp.accounts.length ? ""
        : sampled ? `<time class="cq-ago" datetime="${sampled}" title="${sampled}">${esc(formatUpdatedAgo(sampled, nowMs))}</time>`
          : `<span class="cq-ago">${esc(tr("quota.sampledUnknown", "采样时间未知"))}</span>`;
      (magpieFoldDefaults.get(key) ? late : out).push(overviewBlock({
        key,
        attrs: `class="cq-block qm-magpie" data-quota-magpie="${esc(id)}"`,
        title: `${esc(label)}${origin}${mp.stale ? `<span class="qa-stale" data-quota-stale="true">${esc(tr("quota.staleBadge", "滞后"))}</span>` : ""}`,
        extra: magpieRefreshButton(id, btn, label, "cq-cloud qm-magpie-refresh", upstreamIcon(btn.okMs)),
        count: tr("quota.accountCount", "{n} 个账号", { n: mp.accounts.length }),
        issues: set.issues,
        meta,
        notes: notes.head,
        body: () => (mp.accounts.length ? overviewBody(set, key, mg, mctx) : notes.empty),
      }));
    });
    return out.concat(late).join("");
  }

  // Re-rendering replaces every node: keep the scroll position and the
  // focused overview control.
  function paintOverview(body, html) {
    const active = document.activeElement?.closest?.("[data-qo]");
    const focusId = active && body.contains?.(active) ? active.getAttribute("data-qo") : "";
    const top = body.scrollTop;
    body.innerHTML = html;
    body.scrollTop = top;
    if (focusId) body.querySelector?.(`[data-qo="${focusId}"]`)?.focus?.({ preventScroll: true });
  }

  // Scroll just enough to show what opened, never past its own control.
  function revealInBody(body, control, target) {
    const box = body.getBoundingClientRect?.();
    if (!box || !target) return;
    const below = target.getBoundingClientRect().bottom - box.bottom;
    const room = control.getBoundingClientRect().top - box.top;
    if (below > 0 && room > 0) body.scrollTop += Math.min(below + 8, room);
  }

  // Overview disclosures only change view state: nothing here fetches.
  function wireQuotaOverview(body) {
    body?.addEventListener("click", (e) => {
      const btn = e.target?.closest?.("[data-quota-fold], [data-quota-others]");
      if (!btn) return;
      const opening = btn.getAttribute("aria-expanded") !== "true";
      const fold = btn.getAttribute("data-quota-fold");
      const others = btn.getAttribute("data-quota-others");
      if (fold) setGroupOpen(fold, opening);
      else if (opening) openOthers.add(others);
      else openOthers.delete(others);
      const focusId = btn.getAttribute("data-qo");
      renderPopoverBody();
      const next = body.querySelector?.(`[data-qo="${focusId}"]`);
      next?.focus?.({ preventScroll: true });
      if (opening && next) revealInBody(body, next, next.closest?.(".cq-block"));
    });
  }

  function renderPopoverBody(nowMs = Date.now()) {
    const body = $("#qp-body");
    if (!body) return;
    syncRefreshControls(nowMs);
    renderFooterUsage();

    const groups = getMachineGroups(snapshot);
    const magpies = snapshot.magpies;
    const totalAgents = groups.reduce((acc, g) => acc + visibleAgents(g).length, 0);
    const anyError = groups.some((g) => !!g.error);
    if (!totalAgents && !anyError && !magpies.length) {
      if (fetchError && !isRefreshing && !snapshot?.refreshing) {
        const headline = tr("quota.unavailableHeadline", "暂未获取到额度");
        const detail = locQ(fetchError);
        const showDetail = detail && detail !== headline;
        body.innerHTML = `
          <div class="qp-empty is-unavailable" data-quota-unavailable="true">
            <div class="qa-note is-unavailable"><span class="qa-unavail-msg">${esc(headline)}</span></div>
            ${showDetail ? `<div class="qa-err-detail" data-quota-err-detail="true" title="${esc(detail)}">${esc(detail)}</div>` : ""}
          </div>
        `;
        return;
      }
      const msg = isRefreshing || snapshot?.refreshing
        ? tr("quota.emptyLoading", "正在读取本机 Agent 订阅额度…")
        : tr("quota.emptyNone", "未检测到支持额度查询的本机 Agent");
      body.innerHTML = `<div class="qp-empty">${esc(msg)}</div>`;
      return;
    }

    const dispatchBtn = $("#t-quota");
    const useDispatchCtx = !!(lastTrigger && dispatchBtn && lastTrigger === dispatchBtn && dispatchContext.enabled && dispatchContext.kind);
    const popCtx = useDispatchCtx ? dispatchContext : activeContext;
    const sum = summarizeQuota(effectiveSnapshot(), nowMs, popCtx);
    const bn = sum.bottleneck;
    const isScopedActive = sum.scope === "model" || sum.scope === "agent";
    const bnTagText = isScopedActive
      ? tr("quota.activeMinTag", "当前最低")
      : sum.fallback
        ? (sum.fallbackReason === "recent_worker"
            ? tr("quota.fallbackWorkerTag", "常用兜底")
            : tr("quota.fallbackTag", "兜底"))
        : tr("quota.minTag", "最低");
    const multiMach = groups.length > 1;
    const parts = [];

    // 1. Pinned top alert banner whenever any active window has remaining_pct <= 0 or over == true
    const alerts = collectOverAlerts(snapshot, nowMs);
    if (alerts.length > 0) {
      const maxItems = 4;
      const shown = alerts.slice(0, maxItems);
      const itemRows = shown.map((a) => {
        const winLbl = locQ(a.label);
        const bucket = a.group ? `${a.group} · ${winLbl}` : winLbl;
        const machPref = multiMach && a.machineName ? `${a.machineName} · ` : "";
        const label = bucket ? `${machPref}${a.agentName} · ${bucket}` : `${machPref}${a.agentName}`;
        const tag = a.enforcing
          ? `<span class="qm-tag is-exhausted">${esc(tr("quota.enforcingTag", "强制限流"))}</span>`
          : `<span class="qm-tag is-exhausted">${esc(tr("quota.overTag", "已超限"))}</span>`;
        const resetTxt = a.resetsAt ? formatResetCountdown(a.resetsAt, 0, nowMs) : "";
        return `
          <div class="qp-alert-item">
            <span class="qp-alert-lbl" title="${esc(label)}">${esc(label)}</span>
            <span class="qp-alert-right">
              ${tag}
              ${resetTxt ? `<span>${esc(resetTxt)}</span>` : `<span>${a.pct}%</span>`}
            </span>
          </div>
        `;
      }).join("");
      const moreHtml = alerts.length > maxItems
        ? `<div class="qp-alert-more">${esc(tr("quota.moreOverAlerts", "其余 {n} 项已触限", { n: alerts.length - maxItems }))}</div>`
        : "";
      parts.push(`
        <div class="qp-alert is-exhausted" role="alert" data-quota-over-alert="true">
          <div class="qp-alert-head">
            <span>${esc(tr("quota.overAlertTitle", "额度触限告警"))}</span>
            <span>${alerts.length}</span>
          </div>
          <div class="qp-alert-list">${itemRows}</div>
          ${moreHtml}
        </div>
      `);
    }

    // 2. Honest hint when active engine context has no rolling quota data (both fallback & all-unavailable)
    if ((sum.scope === "unavailable" || sum.scope === "fallback") && popCtx.kind) {
      const hintMuted = sum.scope === "fallback" ? !!sum.activeMuted : !!sum.muted;
      const hintCls = hintMuted ? "qp-ctx-hint is-unavailable" : "qp-ctx-hint";
      const reasonAttr = sum.unavailableKind ? ` data-quota-ctx-reason="${esc(sum.unavailableKind)}"` : "";
      const fallbackAttr = sum.scope === "fallback" && sum.fallbackKind
        ? ` data-quota-ctx-fallback="${esc(sum.fallbackKind)}"`
        : "";
      const fallbackMachAttr = sum.scope === "fallback" && multiMach
        ? ` data-quota-ctx-fallback-machine="${esc(sum.fallbackMachine || "local")}"`
        : "";
      const fallbackReasonAttr = sum.scope === "fallback" && sum.fallbackReason
        ? ` data-quota-ctx-fallback-reason="${esc(sum.fallbackReason)}"`
        : "";
      parts.push(`
        <div class="${hintCls}" data-quota-ctx-unavailable="true"${reasonAttr}${fallbackAttr}${fallbackMachAttr}${fallbackReasonAttr}>
          ${esc(sum.summary || sum.activeReason || tr("quota.activeUnavailableBanner", "{agent} 暂未获取到额度", { agent: popCtx.kind }))}
        </div>
      `);
    }

    if (!isNarrow()) {
      parts.push(renderQuotaOverview(groups, magpies, { nowMs, sum, bn, isScopedActive, bnTagText }));
      paintOverview(body, parts.join(""));
      return;
    }

    // 3. Machine groups (grouped cleanly when >1 machine; flat when single machine)
    for (const mg of groups) {
      const agents = visibleAgents(mg);
      const secHtml = agents.map((ag) => renderAgentSection(ag, mg, { nowMs, sum, bn, isScopedActive, bnTagText })).join("");
      if (!multiMach) {
        parts.push(secHtml);
        continue;
      }
      // A machine whose only quota source is Magpie is shown by its Magpie group.
      if (!agents.length && !mg.error && mg.magpies.length) continue;
      const mName = mg.name || (mg.local ? tr("quota.localMachine", "本机") : mg.machine);
      const mBody = agents.length ? secHtml : machineNote(mg);
      parts.push(`
        <div class="qm-machine-group" data-quota-machine-group="${esc(mg.machine || "local")}">
          <div class="qm-machine-head">
            <span class="qm-machine-id">
              <span class="qm-machine-name">${esc(mName)}</span>
              ${mg.local ? `<span class="qm-machine-tag">${esc(tr("quota.localTag", "本机"))}</span>` : ""}
            </span>
            ${mg.refreshing ? `<span class="qm-machine-status">${esc(tr("quota.syncing", "同步中…"))}</span>` : ""}
          </div>
          ${mBody}
        </div>
      `);
    }

    // 4. Magpie gateway sources: display-only, each with its own upstream refresh.
    magpies.forEach((mp, idx) => parts.push(renderMagpieGroup(mp, idx, { nowMs, groups, multiMach })));
    body.innerHTML = parts.join("");
  }

  function clearPopoverPosition(pop) {
    pop.classList.remove("pos-anchor-full", "pos-anchor-rail", "pos-manual", "is-sheet");
    pop.style.left = "";
    pop.style.right = "";
    pop.style.top = "";
    pop.style.bottom = "";
    pop.style.maxHeight = "";
  }

  function isOverlaySidebarViewport() {
    if (typeof window === "undefined") return false;
    if (typeof window.matchMedia === "function" && window.matchMedia("(min-width: 1px)").matches) {
      return window.matchMedia("(max-width: 1000px)").matches && !window.matchMedia("(max-width: 760px)").matches;
    }
    return typeof window.innerWidth === "number" && window.innerWidth > 760 && window.innerWidth <= 1000;
  }

  function isVisibleTrigger(el) {
    if (!el || el.hidden) return false;
    if (el.inert || el.getAttribute?.("aria-hidden") === "true") return false;
    if (typeof el.closest === "function" && el.closest('[inert], [aria-hidden="true"]')) return false;
    if (typeof getComputedStyle === "function") {
      try {
        const cs = getComputedStyle(el);
        if (cs && (cs.display === "none" || cs.visibility === "hidden" || cs.visibility === "collapse")) return false;
      } catch {}
    }
    if (typeof el.getBoundingClientRect !== "function") return true;
    const r = el.getBoundingClientRect();
    if (!r || !(r.width > 0 || r.height > 0)) return false;
    const vw = typeof window !== "undefined" ? (window.innerWidth || 0) : 0;
    const vh = typeof window !== "undefined" ? (window.innerHeight || 0) : 0;
    if (vw > 0 && vh > 0) {
      if (r.right <= 0 || r.left >= vw || r.bottom <= 0 || r.top >= vh) return false;
    }
    return true;
  }

  function resolveTrigger(triggerEl) {
    if (isVisibleTrigger(triggerEl)) {
      return triggerEl;
    }
    const app = $("#app");
    const navBtn = $("#nav-quota");
    const railBtn = $("#rail-quota");
    const overlayCollapsed = isOverlaySidebarViewport() && !app?.classList?.contains("side-overlay-open");
    if ((overlayCollapsed || app?.classList?.contains("side-collapsed")) && !isNarrow()) {
      if (isVisibleTrigger(railBtn)) return railBtn;
      if (isVisibleTrigger(navBtn)) return navBtn;
      return null;
    }
    if (isVisibleTrigger(navBtn)) return navBtn;
    if (isVisibleTrigger(railBtn)) return railBtn;
    return null;
  }

  function restoreFocusAfterClose() {
    if (isVisibleTrigger(lastTrigger)) {
      lastTrigger.focus?.();
      return;
    }
    const headBtn = $("#calico-head-btn");
    if (isVisibleTrigger(headBtn)) {
      headBtn.focus?.();
    }
  }

  function positionPopover(pop, triggerEl) {
    clearPopoverPosition(pop);
    if (isNarrow()) {
      pop.classList.add("is-sheet");
      return;
    }

    const navBtn = $("#nav-quota");
    const railBtn = $("#rail-quota");
    const supportsAnchor = typeof CSS !== "undefined" && typeof CSS.supports === "function" && CSS.supports("position-area: block-start");
    const anchor = resolveTrigger(triggerEl === $("#t-quota") ? null : triggerEl);

    if (supportsAnchor && anchor === navBtn && isVisibleTrigger(navBtn)) {
      pop.classList.add("pos-anchor-full");
      return;
    }
    if (supportsAnchor && anchor === railBtn && isVisibleTrigger(railBtn)) {
      pop.classList.add("pos-anchor-rail");
      return;
    }

    // Manual clamped positioning fallback (e.g. Firefox, hidden quota ring, or opened via header/settings)
    pop.classList.add("pos-manual");
    const popW = Math.min(586, window.innerWidth - 24); // the desktop width in quota.css
    const r = isVisibleTrigger(anchor) ? anchor.getBoundingClientRect?.() : null;
    if (r && anchor === railBtn) {
      pop.style.left = `${Math.max(10, Math.min(window.innerWidth - popW - 12, Math.round(r.right + 12)))}px`;
      pop.style.bottom = `${Math.max(12, Math.round(window.innerHeight - r.bottom))}px`;
    } else if (r && anchor === navBtn) {
      pop.style.left = `${Math.max(10, Math.min(window.innerWidth - popW - 12, Math.round(r.left)))}px`;
      pop.style.bottom = `${Math.max(12, Math.round(window.innerHeight - r.top + 8))}px`;
    } else if (r) {
      const left = Math.max(12, Math.min(window.innerWidth - popW - 12, Math.round(r.left)));
      const spaceBelow = window.innerHeight - r.bottom - 16;
      pop.style.left = `${left}px`;
      if (spaceBelow >= 280 || r.top < window.innerHeight / 2) {
        pop.style.top = `${Math.max(12, Math.min(window.innerHeight - 120, Math.round(r.bottom + 8)))}px`;
      } else {
        pop.style.bottom = `${Math.max(12, Math.round(window.innerHeight - r.top + 8))}px`;
      }
    } else {
      pop.style.left = "12px";
      pop.style.bottom = "12px";
    }
    // Keep the auto height (≤544) inside the viewport from the pinned edge.
    const edge = parseFloat(pop.style.top || pop.style.bottom) || 12;
    pop.style.maxHeight = `${Math.max(160, Math.min(544, window.innerHeight - edge - 12))}px`;
  }

  function setExpandedAria(open) {
    for (const btn of [$("#nav-quota"), $("#rail-quota"), $("#super-quota-alert"), $("#t-quota")]) {
      if (!btn) continue;
      btn.setAttribute("aria-expanded", open && btn === lastTrigger ? "true" : "false");
    }
  }

  function startOpenTicker() {
    stopOpenTicker();
    openTickTimer = setInterval(() => {
      const pop = $("#quota-popover");
      if (!isPopoverOpen(pop)) {
        stopOpenTicker();
        return;
      }
      renderPopoverBody();
      renderTriggers();
      fetchMissingQuotaModels();
    }, 30000);
  }

  function stopOpenTicker() {
    if (openTickTimer) {
      clearInterval(openTickTimer);
      openTickTimer = null;
    }
  }

  function getScrim() {
    return $("#quota-scrim");
  }

  function isScrimOpen(scrim) {
    if (!scrim) return false;
    if (hasNativePopover(scrim)) {
      try { return scrim.matches(":popover-open"); } catch {}
    }
    return scrim.classList.contains(":popover-open");
  }

  function clearScrimHold() {
    scrimHold = false;
    scrimPress = null;
    if (scrimHoldTimer) {
      clearTimeout(scrimHoldTimer);
      scrimHoldTimer = 0;
    }
  }

  function showScrim() {
    const scrim = getScrim();
    if (!scrim) return;
    clearScrimHold();
    lastScrimDismiss = null;
    scrim.classList.remove("is-dragging");
    if (scrim.style) scrim.style.opacity = "";
    if (isScrimOpen(scrim)) return;
    if (hasNativePopover(scrim)) {
      try { scrim.showPopover(); } catch {}
    } else {
      scrim.classList.add(":popover-open");
    }
  }

  function hideScrim() {
    clearScrimHold();
    const scrim = getScrim();
    if (!scrim) return;
    scrim.classList.remove("is-dragging");
    if (scrim.style) scrim.style.opacity = "";
    if (!isScrimOpen(scrim)) return;
    if (hasNativePopover(scrim)) {
      try { scrim.hidePopover(); } catch {}
    } else {
      scrim.classList.remove(":popover-open");
    }
  }

  function ensureSheetStacking(pop) {
    const scrim = getScrim();
    if (!pop || !scrim) return;
    if (hasNativePopover(pop) && hasNativePopover(scrim) && isPopoverOpen(pop)) {
      if (isScrimOpen(scrim)) return;
      restackingSheet = true;
      try {
        pop.hidePopover();
        showScrim();
        pop.showPopover();
      } finally {
        restackingSheet = false;
      }
      return;
    }
    showScrim();
  }

  function hidePopoverEl(pop) {
    if (!pop || !isPopoverOpen(pop)) {
      if (!scrimHold) hideScrim();
      return;
    }
    if (hasNativePopover(pop)) {
      pop.hidePopover();
      if (!scrimHold) hideScrim();
    } else {
      pop.classList.remove(":popover-open");
      if (!scrimHold) hideScrim();
      setExpandedAria(false);
      stopOpenTicker();
    }
  }

  function showPopoverEl(pop) {
    if (!pop) return;
    const wantScrim = pop.classList.contains("is-sheet");
    if (wantScrim) showScrim();
    else hideScrim();
    if (hasNativePopover(pop)) {
      pop.showPopover();
    } else {
      pop.classList.add(":popover-open");
      setExpandedAria(true);
      startOpenTicker();
    }
  }

  function clearRemotePoll() {
    if (remotePollTimer) {
      clearTimeout(remotePollTimer);
      remotePollTimer = null;
    }
  }

  function scheduleRemotePollIfNeeded() {
    clearRemotePoll();
    const groups = getMachineGroups(snapshot);
    const anyRemoteRefreshing = groups.some((g) => !g.local && g.refreshing);
    if (!anyRemoteRefreshing || remotePollCount >= MAX_REMOTE_REFRESH_POLLS) {
      return;
    }
    remotePollCount++;
    remotePollTimer = setTimeout(() => {
      remotePollTimer = null;
      fetchQuota({ isFollowUp: true });
    }, REMOTE_REFRESH_POLL_MS);
  }

  function isSnapshotStale(nowMs = Date.now()) {
    const groups = getMachineGroups(snapshot);
    if (!snapshot?.updated_at && !groups.some((g) => g.updated_at)) return true;
    for (const mg of groups) {
      if (mg.refreshing || mg.stale) return true;
      const ts = mg.updated_at || snapshot?.updated_at || "";
      const t = Date.parse(ts);
      if (!Number.isFinite(t) || nowMs - t >= CACHE_TTL_MS) return true;
      for (const ag of mg.agents) {
        for (const p of (ag.pools || [])) {
          for (const w of (p.windows || [])) {
            if (isWindowExpired(w, nowMs)) return true;
          }
        }
      }
    }
    return false;
  }

  function quotaModelQuery() {
    const models = new Set([activeContext.model, dispatchContext.model]);
    models.delete("");
    return Array.from(models, (model) => `&model=${encodeURIComponent(model)}`).join("");
  }

  function needsRemoteMachineFetch() {
    const groups = getMachineGroups(snapshot);
    for (const ctx of [activeContext, dispatchContext]) {
      if (!ctx.machine) continue;
      if (!groups.some((g) => g.machine === ctx.machine)) return true;
    }
    return false;
  }

  function fetchMissingQuotaModels() {
    if (needsRemoteMachineFetch()) {
      fetchQuota();
      return;
    }
    const groups = getMachineGroups(snapshot);
    const nowMs = Date.now();
    let missingLocal = false;
    for (const ctx of [activeContext, dispatchContext]) {
      if (!ctx.kind || !ctx.model) continue;
      const group = matchContextGroup(groups, ctx);
      const ag = matchQuotaAgent(group?.agents, ctx.kind);
      if (!ag?.display?.model_scoped || selectAgentBottleneck(ag, ctx.model, nowMs)) continue;
      if (!group.local) return fetchQuota();
      missingLocal = true;
    }
    if (missingLocal) fetchQuota({ localOnly: true });
  }

  async function fetchQuota({ isFollowUp = false, localOnly = false } = {}) {
    if (!hostAPI) return;
    if (quotaReadPending) {
      if (!localOnly) pendingAllFetch = true;
      return;
    }
    if (!localOnly) pendingAllFetch = false;
    if (!isFollowUp && !localOnly) remotePollCount = 0;
    quotaReadPending = true;
    const modelQuery = quotaModelQuery();
    const active = activeContext;
    const dispatch = dispatchContext;
    const before = snapshot;
    let reread = false;
    let rereadAll = false;
    try {
      const path = localOnly
        ? (modelQuery ? "/api/quota?" + modelQuery.slice(1) : "/api/quota")
        : "/api/quota?machine=all" + modelQuery;
      const data = await hostAPI(path);
      // The local quota may be updated by SSE while this request waits for nodes.
      if (snapshot !== before && localQuotaChangedSinceRead(data)) {
        reread = true;
        rereadAll = hasNewRemoteUsage(before, snapshot);
        return;
      }
      if (snapshot !== before) rereadAll = hasNewRemoteUsage(data, snapshot);
      applySnapshot(data, { mergeLocalOnly: localOnly });
      if (!localOnly) {
        remoteQuotaLoaded = true;
        scheduleRemotePollIfNeeded();
      }
    } catch (err) {
      // Quietly keep previous state; never disrupt main chat on quota errors.
      isRefreshing = false;
      const hasAnyAgents = snapshot.magpies.length > 0 || getMachineGroups(snapshot).some((g) => g.agents.length > 0 || !!g.error);
      if (!hasAnyAgents) {
        fetchError = String(err?.message || "").trim() || tr("quota.fetchFailDetail", "额度接口暂时不可用");
        renderTriggers();
        const pop = $("#quota-popover");
        if (isPopoverOpen(pop)) renderPopoverBody();
      }
      syncRefreshControls();
    } finally {
      quotaReadPending = false;
      const wantAll = rereadAll || pendingAllFetch;
      pendingAllFetch = false;
      if (wantAll) fetchQuota({ isFollowUp });
      else if (reread) fetchQuota({ isFollowUp, localOnly });
      else if (active !== activeContext || dispatch !== dispatchContext) fetchMissingQuotaModels();
    }
  }

  async function manualRefresh() {
    if (!hostAPI || isRefreshing) return;
    if (cooldownUntil > Date.now()) {
      syncRefreshControls();
      return;
    }
    clearRemotePoll();
    remotePollCount = 0;
    isRefreshing = true;
    syncRefreshControls();
    try {
      const data = await hostAPI("/api/quota/refresh?machine=all" + quotaModelQuery(), { method: "POST", body: {} });
      isRefreshing = false;
      applySnapshot(data);
      remoteQuotaLoaded = true;
      fetchMissingQuotaModels();
      scheduleRemotePollIfNeeded();
      const cd = Number(data?.refresh_cooldown_sec) || 30;
      startCooldown(cd);
      const live = $("#quota-live-status");
      if (live) {
        live.textContent = snapshot.magpies.length
          ? tr("quota.liveSyncedMagpie", "已同步订阅额度；Magpie 只同步已有读数")
          : tr("quota.liveSynced", "已同步最新订阅额度，未消耗模型额度");
      }
    } catch (err) {
      isRefreshing = false;
      syncRefreshControls();
      hostToast?.(err?.message || tr("quota.refreshFail", "刷新订阅额度失败"), "attn");
    }
  }

  function sameQuotaAgent(a, b) {
    return a?.kind === b?.kind && a?.status === b?.status && a?.name === b?.name &&
      JSON.stringify(a?.pools) === JSON.stringify(b?.pools);
  }

  function localQuotaChangedSinceRead(data) {
    const updated = data?.updated_at || "";
    if (snapshot.updated_at !== updated) return snapshot.updated_at > updated;
    const agents = Array.isArray(data?.agents) ? data.agents : [];
    return snapshot.agents.length !== agents.length || agents.some((ag, i) => !sameQuotaAgent(ag, snapshot.agents[i]));
  }

  function preserveModelDisplays(previous, agents) {
    return agents.map((ag) => {
      if (!ag?.display?.model_scoped || ag.display.models) return ag;
      const old = previous.find((candidate) => candidate?.kind === ag.kind);
      if (!old?.display?.models || !sameQuotaAgent(old, ag)) return ag;
      return { ...ag, display: { ...ag.display, models: old.display.models } };
    });
  }

  function remoteWorkerKey(u) {
    return JSON.stringify([u.machine, u.kind, u.quota_kind, u.model]);
  }

  function hasNewRemoteUsage(previous, next) {
    if (!next.machines?.some((m) => !m.local && m.online !== false && m.agents?.length)) return false;
    const keys = new Set((previous?.recent_worker_usage || []).filter((u) => u?.machine).map(remoteWorkerKey));
    return (next.recent_worker_usage || []).some((u) => u?.machine && !u.display && !keys.has(remoteWorkerKey(u)) &&
      next.machines.some((m) => m.machine === u.machine && m.online !== false && m.agents?.length));
  }

  function mergeRemoteWorkerDisplays(usage) {
    const previous = new Map(snapshot.recent_worker_usage.filter((u) => u?.machine).map((u) => [remoteWorkerKey(u), u.display]));
    return usage.map((u) => {
      if (!u?.machine || u.display) return u;
      const display = previous.get(remoteWorkerKey(u));
      return display ? { ...u, display } : u;
    });
  }

  function onMachine(m, machine) {
    return m?.local || !m?.machine ? !machine : m.machine === machine;
  }

  function magpieListFor(snap, machine) {
    if (Array.isArray(snap.machines) && snap.machines.length) {
      return snap.machines.find((m) => onMachine(m, machine))?.magpies || [];
    }
    return machine ? [] : snap.magpies;
  }

  // replaceMagpie swaps in one refreshed source on its machine. A source that
  // vanished meanwhile stays gone, and an older sample never replaces a newer one.
  function replaceMagpie(machine, mp) {
    const swap = (list) => list.map((old) => (old.source_id === mp.source_id ? keepNewerMagpies([old], [mp])[0] : old));
    if (Array.isArray(snapshot.machines) && snapshot.machines.length) {
      const machines = snapshot.machines.map((m) => (onMachine(m, machine) ? { ...m, magpies: swap(m.magpies || []) } : m));
      snapshot = { ...snapshot, machines, magpies: machinesMagpies(machines) };
    } else if (!machine) {
      snapshot = { ...snapshot, magpies: dedupeMagpies(swap(snapshot.magpies)) };
    }
  }

  // refreshMagpie asks one Magpie source to re-query its upstream. It never
  // touches the normal refresh, its cooldown, or any agent quota.
  async function refreshMagpie(id) {
    const mp = snapshot.magpies.find((x) => magpieId(x) === id);
    if (!hostAPI || !mp || magpieButtonState(id, Date.now()).disabled) return;
    const machine = mp.machine || "";
    const name = mp.name || "Magpie";
    const since = magpieSampleMs(mp);
    const st = { ...(magpieState.get(id) || { until: 0 }), busy: true, since, error: "", okAt: 0 };
    magpieState.set(id, st);
    paintMagpieButtons();
    let message;
    try {
      const query = `?source=${encodeURIComponent(mp.source_id)}${machine ? `&machine=${encodeURIComponent(machine)}` : ""}`;
      const data = await hostAPI("/api/quota/magpie/refresh" + query, { method: "POST", body: {} });
      const next = normalizeMagpies([{ ...data, source_id: data?.source_id || mp.source_id }], machine)[0];
      replaceMagpie(machine, next);
      startCooldown(Number(next.refresh_cooldown_sec) || 30, id);
      // HTTP 200 and a newer fetched_at only mean Calico read Magpie again.
      message = next.error
        ? tr("quota.magpieRefreshFail", "刷新 Magpie 失败")
        : magpieSampleMs(next) > since
          ? tr("quota.magpieRead", "已读取 {name} 的额度", { name })
          : tr("quota.magpieNoNewSample", "已读取 {name} 的额度，未取得新采样", { name });
      // Only a healthy reply with a newer account sample earns the success tick.
      if (!next.error && !next.stale && magpieSampleMs(next) > since) st.okAt = Date.now();
    } catch (err) {
      st.error = String(err?.message || "").trim() || tr("quota.magpieRefreshFail", "刷新 Magpie 失败");
      message = st.error;
      hostToast?.(st.error, "attn");
    } finally {
      st.busy = false;
    }
    const live = $("#quota-live-status");
    if (live) live.textContent = message;
    syncRefreshControls();
    if (isPopoverOpen($("#quota-popover"))) renderPopoverBody();
  }

  function applySnapshot(data, { mergeLocalOnly = false } = {}) {
    if (!data || typeof data !== "object") return;
    fetchError = "";
    const hasMachinesField = Array.isArray(data.machines);
    const incomingAgents = Array.isArray(data.agents) ? data.agents : [];
    const agents = mergeLocalOnly && !hasMachinesField ? preserveModelDisplays(snapshot.agents, incomingAgents) : incomingAgents;
    const hasRecentUsageField = Object.prototype.hasOwnProperty.call(data, "recent_worker_usage");
    const incomingRecentUsage = Array.isArray(data.recent_worker_usage) ? data.recent_worker_usage : [];
    const incomingUsage = normalizeTokenUsage(data.token_usage);
    const incomingLink = resolveUsageLink(data);
    // Each payload carries the full Magpie set of every machine it covers
    // (local SSE: local set; machine=all: every machine's raw list).
    const incomingMagpies = [];
    const mergeMagpies = (machine, raw) => {
      const next = normalizeMagpies(raw, machine);
      incomingMagpies.push(...next);
      return keepNewerMagpies(magpieListFor(snapshot, machine), next);
    };

    if (mergeLocalOnly && !hasMachinesField && Array.isArray(snapshot.machines) && snapshot.machines.length > 1) {
      const nextMachines = snapshot.machines.map((m) => {
        if (m && (m.local || !m.machine)) {
          return {
            ...m,
            updated_at: data.updated_at || m.updated_at || "",
            stale: !!data.stale,
            refreshing: !!data.refreshing,
            refresh_cooldown_sec: Number(data.refresh_cooldown_sec) || 0,
            agents,
            token_usage: incomingUsage,
            magpies: mergeMagpies("", data.magpies),
          };
        }
        return m;
      });
      snapshot = {
        updated_at: data.updated_at || snapshot.updated_at || "",
        stale: !!data.stale || nextMachines.some((m) => !!m?.stale),
        refreshing: !!data.refreshing || nextMachines.some((m) => !!m?.refreshing),
        refresh_cooldown_sec: Number(data.refresh_cooldown_sec) || 0,
        agents,
        machines: nextMachines,
        magpies: machinesMagpies(nextMachines),
        token_usage: mergeMachineTokenUsage(nextMachines) || incomingUsage,
        usage_link: incomingLink,
        recent_worker_usage: hasRecentUsageField
          ? mergeRemoteWorkerDisplays(incomingRecentUsage)
          : snapshot.recent_worker_usage,
      };
    } else {
      const machines = hasMachinesField
        ? data.machines.map((m) => ({ ...m, magpies: mergeMagpies(m?.local || !m?.machine ? "" : m.machine, m?.magpies) }))
        : null;
      snapshot = {
        updated_at: data.updated_at || "",
        stale: !!data.stale,
        refreshing: !!data.refreshing,
        refresh_cooldown_sec: Number(data.refresh_cooldown_sec) || 0,
        agents,
        machines,
        // Local-only payloads may list one view through several entries too.
        magpies: machines ? machinesMagpies(machines) : dedupeMagpies(mergeMagpies("", data.magpies)),
        token_usage: incomingUsage || (machines ? mergeMachineTokenUsage(machines) : null),
        usage_link: incomingLink,
        recent_worker_usage: incomingRecentUsage,
      };
    }
    isRefreshing = !!snapshot.refreshing;
    if (snapshot.refresh_cooldown_sec > 0) {
      startCooldown(snapshot.refresh_cooldown_sec);
    }
    for (const mp of incomingMagpies) startCooldown(mp.refresh_cooldown_sec, magpieId(mp));
    renderTriggers();
    const pop = $("#quota-popover");
    if (isPopoverOpen(pop)) {
      renderPopoverBody();
    }
  }

  function openQuota(triggerEl) {
    const pop = $("#quota-popover");
    if (!pop) return;
    pendingCloseTrigger = null;
    document.querySelectorAll?.(".menu")?.forEach((m) => { m.hidden = true; });
    if (typeof hostGetContext === "function") {
      try { setContext(hostGetContext(), { silent: true }); } catch {}
    }
    if (typeof hostGetDispatchContext === "function") {
      try { setDispatchContext(hostGetDispatchContext(), { silent: true }); } catch {}
    }
    const activeEl = typeof document !== "undefined" ? document.activeElement : null;
    const visibleActive = activeEl && activeEl !== document.body && !pop.contains?.(activeEl) && isVisibleTrigger(activeEl)
      ? activeEl
      : null;
    const explicitTrigger = isVisibleTrigger(triggerEl) ? triggerEl : null;
    const resolved = explicitTrigger || resolveTrigger(null) || visibleActive || null;
    if (isPopoverOpen(pop) && resolved && lastTrigger === resolved) {
      hidePopoverEl(pop);
      return;
    }
    lastTrigger = resolved;
    renderTriggers();
    renderPopoverBody();
    const wasSheet = pop.classList.contains("is-sheet");
    positionPopover(pop, resolved);
    const nowSheet = pop.classList.contains("is-sheet");
    if (!isPopoverOpen(pop)) {
      showPopoverEl(pop);
    } else if (nowSheet && !wasSheet) {
      ensureSheetStacking(pop);
    } else if (!nowSheet && wasSheet) {
      hideScrim();
    }
    setExpandedAria(true);
    if (!remoteQuotaLoaded || isSnapshotStale()) {
      fetchQuota();
    } else {
      fetchMissingQuotaModels();
    }
  }

  function wireDOM() {
    if (wired) return;
    wired = true;

    const navBtn = $("#nav-quota");
    const railBtn = $("#rail-quota");
    const composerBtn = $("#super-quota-alert");
    const dispatchBtn = $("#t-quota");
    const pop = $("#quota-popover");
    const scrim = getScrim();
    const refreshBtn = $("#qp-refresh-btn");
    const closeBtn = $("#qp-close-btn");
    const body = $("#qp-body");
    wireQuotaOverview(body);

    const GHOST_SHIELD_MS = 450;
    const GHOST_SHIELD_PX = 36;
    const armGhostShield = (x, y) => {
      if (!Number.isFinite(x) || !Number.isFinite(y)) return;
      if (x === 0 && y === 0) return;
      lastScrimDismiss = { x, y, at: Date.now() };
    };
    const isNearGhost = (e) => {
      if (!lastScrimDismiss) return false;
      if (e.type === "click" && e.detail === 0 && e.clientX === 0 && e.clientY === 0) return false;
      if (Date.now() - lastScrimDismiss.at > GHOST_SHIELD_MS) {
        lastScrimDismiss = null;
        return false;
      }
      const x = e.clientX;
      const y = e.clientY;
      if (!Number.isFinite(x) || !Number.isFinite(y)) return true;
      return Math.hypot(x - lastScrimDismiss.x, y - lastScrimDismiss.y) <= GHOST_SHIELD_PX;
    };
    const finishScrimDismiss = (x, y) => {
      pendingCloseTrigger = null;
      armGhostShield(x, y);
      clearScrimHold();
      if (isPopoverOpen(pop)) hidePopoverEl(pop);
      hideScrim();
    };
    const scheduleScrimHoldFallback = (x, y, delayMs = 120) => {
      if (scrimHoldTimer) clearTimeout(scrimHoldTimer);
      scrimHoldTimer = setTimeout(() => {
        scrimHoldTimer = 0;
        if (!isPopoverOpen(pop)) {
          finishScrimDismiss(x, y);
        } else {
          clearScrimHold();
        }
      }, delayMs);
    };

    if (scrim) {
      // Touch path (iOS Safari / Android Chrome): preventDefault on touchstart/touchmove/touchend
      // prevents background scroll/rubber-band AND suppresses synthetic mousedown/focus/click events.
      scrim.addEventListener("touchstart", (e) => {
        e.preventDefault();
        e.stopPropagation();
        pendingCloseTrigger = null;
        const t = e.changedTouches?.[0] || e.touches?.[0];
        scrimHold = true;
        scrimPress = {
          pointerId: scrimPress?.pointerId ?? null,
          pointerType: "touch",
          x: t ? t.clientX : (scrimPress?.x ?? NaN),
          y: t ? t.clientY : (scrimPress?.y ?? NaN),
          sawPointerUp: !!scrimPress?.sawPointerUp,
          sawTouchEnd: false,
        };
      }, { passive: false });

      scrim.addEventListener("touchmove", (e) => {
        e.preventDefault();
        e.stopPropagation();
      }, { passive: false });

      scrim.addEventListener("touchend", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const t = e.changedTouches?.[0];
        const x = t ? t.clientX : (scrimPress?.x ?? NaN);
        const y = t ? t.clientY : (scrimPress?.y ?? NaN);
        if (scrimPress && scrimPress.pointerId !== null && !scrimPress.sawPointerUp) {
          scrimPress.sawTouchEnd = true;
          if (isPopoverOpen(pop)) hidePopoverEl(pop);
          scheduleScrimHoldFallback(x, y, 40);
          return;
        }
        finishScrimDismiss(x, y);
      }, { passive: false });

      scrim.addEventListener("touchcancel", (e) => {
        e.stopPropagation();
        clearScrimHold();
        if (!isPopoverOpen(pop)) hideScrim();
      }, { passive: true });

      // Pointer / Mouse path (narrow desktop, iPad trackpad/mouse, pen, browser automation)
      scrim.addEventListener("pointerdown", (e) => {
        if (e.isPrimary === false) return;
        e.stopPropagation();
        pendingCloseTrigger = null;
        scrimHold = true;
        scrimPress = {
          pointerId: e.pointerId ?? null,
          pointerType: e.pointerType || "mouse",
          x: e.clientX,
          y: e.clientY,
          sawPointerUp: false,
          sawTouchEnd: !!scrimPress?.sawTouchEnd,
        };
      });

      scrim.addEventListener("mousedown", (e) => {
        e.preventDefault();
        e.stopPropagation();
      });

      scrim.addEventListener("pointerup", (e) => {
        if (e.isPrimary === false) return;
        e.stopPropagation();
        const x = Number.isFinite(e.clientX) ? e.clientX : (scrimPress?.x ?? NaN);
        const y = Number.isFinite(e.clientY) ? e.clientY : (scrimPress?.y ?? NaN);
        if (scrimPress) scrimPress.sawPointerUp = true;
        if (scrimPress?.sawTouchEnd) {
          finishScrimDismiss(x, y);
          return;
        }
        if (isPopoverOpen(pop)) {
          // Dismiss sheet immediately while holding scrim to absorb trailing mouseup/click/touchend.
          hidePopoverEl(pop);
        }
        scheduleScrimHoldFallback(x, y, 120);
      });

      scrim.addEventListener("mouseup", (e) => {
        e.preventDefault();
        e.stopPropagation();
      });

      scrim.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const x = Number.isFinite(e.clientX) ? e.clientX : (scrimPress?.x ?? NaN);
        const y = Number.isFinite(e.clientY) ? e.clientY : (scrimPress?.y ?? NaN);
        finishScrimDismiss(x, y);
      });
    }

    // Belt-and-suspenders capture shield against rogue delayed touch ghost-clicks without ever eating a fresh tap.
    const clearGhostOnNewGesture = (e) => {
      if (!lastScrimDismiss) return;
      if (scrim && (e.target === scrim || scrim.contains?.(e.target))) return;
      lastScrimDismiss = null;
    };
    document.addEventListener("touchstart", clearGhostOnNewGesture, true);
    document.addEventListener("pointerdown", clearGhostOnNewGesture, true);
    document.addEventListener("keydown", () => { lastScrimDismiss = null; }, true);
    for (const evName of ["mousedown", "mouseup", "click"]) {
      document.addEventListener(evName, (e) => {
        if (!lastScrimDismiss) return;
        if (pop && (e.target === pop || pop.contains?.(e.target))) return;
        if (scrim && (e.target === scrim || scrim.contains?.(e.target))) return;
        if (!isNearGhost(e)) return;
        e.preventDefault();
        e.stopPropagation();
        e.stopImmediatePropagation?.();
        if (evName === "click") lastScrimDismiss = null;
      }, true);
    }

    const bindQuotaTrigger = (btn) => {
      if (!btn) return;
      btn.addEventListener("pointerdown", (e) => {
        if (e.isPrimary === false) return;
        if (e.pointerType === "mouse" && e.button !== 0) return;
        // Native popover="auto" light-dismisses before click fires; remember close intent here.
        pendingCloseTrigger = isPopoverOpen(pop) && lastTrigger === btn ? btn : null;
      });
      btn.addEventListener("keydown", (e) => {
        if (e.key === "Enter" || e.key === " ") {
          pendingCloseTrigger = null;
        }
      });
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        if (pendingCloseTrigger === btn) {
          pendingCloseTrigger = null;
          hidePopoverEl(pop);
          setExpandedAria(false);
          return;
        }
        pendingCloseTrigger = null;
        openQuota(btn);
      });
    };

    bindQuotaTrigger(navBtn);
    bindQuotaTrigger(railBtn);
    bindQuotaTrigger(composerBtn);
    bindQuotaTrigger(dispatchBtn);
    refreshBtn?.addEventListener("click", () => manualRefresh());
    closeBtn?.addEventListener("click", () => {
      hidePopoverEl(pop);
      restoreFocusAfterClose();
    });
    body?.addEventListener("click", (e) => {
      const magpieBtn = e.target?.closest?.("[data-magpie-refresh]");
      if (magpieBtn) {
        refreshMagpie(magpieBtn.getAttribute("data-magpie-refresh"));
        return;
      }
      const btn = e.target?.closest?.('[data-quota-guide="claude"]');
      if (!btn) return;
      claudeGuideOpen = !claudeGuideOpen;
      renderPopoverBody();
    });

    pop?.addEventListener("toggle", (e) => {
      if (restackingSheet) return;
      const open = e.newState === "open";
      setExpandedAria(open);
      if (open) {
        pop.classList.remove("is-drag-dismissed", "is-sheet-spring");
        startOpenTicker();
      } else {
        stopOpenTicker();
        if (pop.style) {
          pop.style.transform = "";
          pop.style.willChange = "";
        }
        pop.classList.remove("is-dragging", "is-sheet-spring");
        if (scrim) {
          scrim.classList.remove("is-dragging", "is-sheet-spring");
          if (scrim.style) scrim.style.opacity = "";
        }
        if (!scrimHold && !isPopoverOpen(pop)) {
          hideScrim();
        }
      }
    });

    // Mobile bottom-sheet rAF-batched drag-to-dismiss (zero layout reads during drag):
    // supports both direct handle/header drag and touch pull-from-top on .qp-body (scrollTop <= 0).
    if (pop) {
      const zones = [pop.querySelector?.(".qp-handle"), pop.querySelector?.(".qp-head")].filter(Boolean);
      const bodyZone = body || pop.querySelector?.(".qp-body");
      const AXIS_RATIO = 1.3;
      const LONG_PRESS_MS = 320;
      let wcTimer = 0, springTimer = 0, dismissClsTimer = 0, skipClickUntil = 0;
      const nowMs = () => ((typeof performance !== "undefined" && performance.now) ? performance.now() : Date.now());
      const isReduced = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
      const clearWC = () => {
        if (wcTimer) { clearTimeout(wcTimer); wcTimer = 0; }
        if (pop.style) pop.style.willChange = "";
      };
      const clearSpring = () => {
        if (springTimer) { clearTimeout(springTimer); springTimer = 0; }
        pop.classList.remove("is-sheet-spring");
        if (scrim) scrim.classList.remove("is-sheet-spring");
      };
      const armSpring = () => {
        clearSpring();
        if (isReduced()) return;
        pop.classList.add("is-sheet-spring");
        if (scrim) scrim.classList.add("is-sheet-spring");
        springTimer = setTimeout(clearSpring, 340);
      };
      const hasSelection = () => {
        try {
          const sel = typeof window !== "undefined" && typeof window.getSelection === "function" ? window.getSelection() : null;
          return !!(sel && !sel.isCollapsed && String(sel).trim().length > 0);
        } catch {
          return false;
        }
      };
      const createVel = () => {
        let prevY = 0, prevT = 0, smooth = 0, lastMoveT = 0;
        return {
          reset(y, t) { prevY = y; prevT = t; smooth = 0; lastMoveT = t; },
          sample(y, t) {
            const dt = t - prevT;
            if (dt >= 4) {
              const inst = (y - prevY) / dt;
              smooth = prevT === lastMoveT && smooth === 0 ? inst : (smooth * 0.35 + inst * 0.65);
              prevY = y;
              prevT = t;
            }
            lastMoveT = t;
          },
          release(totalDy, startT, nowT) {
            if (nowT - lastMoveT > 110) return 0;
            const avg = totalDy / Math.max(1, nowT - startT);
            return Math.max(smooth, avg);
          },
        };
      };
      const dismissFromDrag = () => {
        clearSpring();
        pop.classList.add("is-drag-dismissed");
        if (dismissClsTimer) clearTimeout(dismissClsTimer);
        hidePopoverEl(pop);
        dismissClsTimer = setTimeout(() => {
          dismissClsTimer = 0;
          if (!isPopoverOpen(pop)) pop.classList.remove("is-drag-dismissed");
        }, 320);
      };
      pop.addEventListener("click", (e) => {
        if (nowMs() < skipClickUntil) {
          e.preventDefault();
          e.stopPropagation();
        }
      }, true);
      for (const zone of zones) {
        let startY = 0, startX = 0, startT = 0, lastY = 0, pid = null;
        let dragging = false, applied = false, pendingDy = 0, rafId = 0, threshold = 92, fadeDist = 306;
        let winBound = false, lastMoveEv = null;
        const vel = createVel();
        const cancelRaf = () => {
          if (rafId && typeof cancelAnimationFrame === "function") cancelAnimationFrame(rafId);
          rafId = 0;
        };
        const flush = () => {
          rafId = 0;
          if (!dragging) return;
          if (!applied) {
            applied = true;
            clearSpring();
            if (wcTimer) { clearTimeout(wcTimer); wcTimer = 0; }
            pop.style.willChange = "transform";
            pop.classList.add("is-dragging");
            if (scrim) scrim.classList.add("is-dragging");
          }
          pop.style.transform = `translate3d(0, ${pendingDy}px, 0)`;
          if (scrim && scrim.style) {
            scrim.style.opacity = String(Math.max(0, 1 - pendingDy / fadeDist));
          }
        };
        const onMove = (e) => {
          if (e === lastMoveEv || pid !== e.pointerId) return;
          lastMoveEv = e;
          const dy = e.clientY - startY, dx = e.clientX - startX;
          const nowT = nowMs();
          lastY = e.clientY;
          if (!dragging) {
            if (Math.abs(dx) > 10 && Math.abs(dy) <= Math.abs(dx) * AXIS_RATIO) { endDrag(e, true); return; }
            if (dy <= 8) return;
            dragging = true;
            vel.reset(startY, startT);
            try { zone.setPointerCapture?.(e.pointerId); } catch {}
          }
          vel.sample(e.clientY, nowT);
          pendingDy = Math.max(0, dy);
          if (!rafId) {
            if (typeof requestAnimationFrame === "function") rafId = requestAnimationFrame(flush);
            else flush();
          }
        };
        const onWinUp = (e) => endDrag(e, false);
        const onWinCancel = (e) => endDrag(e, true);
        const onAbort = () => {
          if (pid !== null || dragging || applied) endDrag(null, true);
        };
        const onVisChange = () => {
          if (document.hidden) onAbort();
        };
        const unbindWin = () => {
          if (!winBound) return;
          winBound = false;
          window.removeEventListener?.("pointermove", onMove);
          window.removeEventListener?.("pointerup", onWinUp);
          window.removeEventListener?.("pointercancel", onWinCancel);
          window.removeEventListener?.("blur", onAbort);
          document.removeEventListener?.("visibilitychange", onVisChange);
        };
        const bindWin = () => {
          if (winBound) return;
          winBound = true;
          window.addEventListener?.("pointermove", onMove);
          window.addEventListener?.("pointerup", onWinUp);
          window.addEventListener?.("pointercancel", onWinCancel);
          window.addEventListener?.("blur", onAbort);
          document.addEventListener?.("visibilitychange", onVisChange);
        };
        const endDrag = (e, cancelled) => {
          if (pid === null || (e && typeof e.pointerId === "number" && pid !== e.pointerId)) return;
          unbindWin();
          cancelRaf();
          const wasDragging = dragging;
          const hadApplied = applied;
          pid = null;
          lastMoveEv = null;
          dragging = false;
          applied = false;
          const nowT = nowMs();
          const dy = Math.max(0, lastY - startY);
          const vy = wasDragging ? vel.release(dy, startT, nowT) : 0;
          const shouldClose = wasDragging && !cancelled && (dy >= threshold || (dy > 40 && vy > 0.45));
          if (wasDragging) skipClickUntil = nowT + 120;
          pop.classList.remove("is-dragging");
          if (scrim) scrim.classList.remove("is-dragging");
          if (wasDragging && !shouldClose && hadApplied) armSpring();
          else clearSpring();
          pop.style.transform = "";
          if (scrim && scrim.style) scrim.style.opacity = "";
          if (hadApplied) {
            if (isReduced()) clearWC();
            else wcTimer = setTimeout(clearWC, 320);
          }
          if (shouldClose) dismissFromDrag();
        };
        let tStartX = 0, tStartY = 0, tTracking = false;
        zone.addEventListener("touchstart", (e) => {
          tTracking = false;
          if (!pop.classList.contains("is-sheet") || !isPopoverOpen(pop) || !e.touches || e.touches.length !== 1) return;
          if (e.target?.closest?.("button, a")) return;
          tStartX = e.touches[0].clientX;
          tStartY = e.touches[0].clientY;
          tTracking = true;
        }, { passive: true });
        zone.addEventListener("touchmove", (e) => {
          if (!tTracking || !pop.classList.contains("is-sheet") || !isPopoverOpen(pop) || !e.touches || e.touches.length !== 1) return;
          const dy = e.touches[0].clientY - tStartY;
          const dx = e.touches[0].clientX - tStartX;
          if (dy > 0 && Math.abs(dy) >= Math.abs(dx) && e.cancelable) e.preventDefault();
        }, { passive: false });
        zone.addEventListener("touchend", () => { tTracking = false; }, { passive: true });
        zone.addEventListener("touchcancel", () => { tTracking = false; }, { passive: true });
        zone.addEventListener("pointerdown", (e) => {
          if (!pop.classList.contains("is-sheet") || !isPopoverOpen(pop)) return;
          if (e.pointerType === "mouse" && e.button !== 0) return;
          if (e.target?.closest?.("button, a")) return;
          cancelRaf();
          clearSpring();
          pid = e.pointerId;
          lastMoveEv = null;
          startY = lastY = e.clientY;
          startX = e.clientX;
          startT = nowMs();
          vel.reset(startY, startT);
          dragging = false;
          applied = false;
          pendingDy = 0;
          const sheetH = pop.offsetHeight || 360;
          threshold = Math.min(96, Math.max(76, sheetH * 0.22));
          fadeDist = Math.max(180, sheetH * 0.85);
          bindWin();
        });
        zone.addEventListener("pointermove", onMove);
        zone.addEventListener("pointerup", (e) => endDrag(e, false));
        zone.addEventListener("pointercancel", (e) => endDrag(e, true));
        zone.addEventListener("lostpointercapture", (e) => {
          if (pid === null || (e && typeof e.pointerId === "number" && pid !== e.pointerId)) return;
          endDrag(e, false);
        });
      }

      // Scrollable body (.qp-body): touch pull-from-top (scrollTop <= 0) to smoothly dismiss.
      if (bodyZone) {
        let state = "idle";
        let startX = 0, startY = 0, startT = 0, dragOriginY = 0, lastY = 0;
        let applied = false, pendingDy = 0, rafId = 0, threshold = 92, fadeDist = 306;
        let winBound = false;
        const vel = createVel();
        const cancelRaf = () => {
          if (rafId && typeof cancelAnimationFrame === "function") cancelAnimationFrame(rafId);
          rafId = 0;
        };
        const flushBody = () => {
          rafId = 0;
          if (state !== "dragging") return;
          if (!applied) {
            applied = true;
            clearSpring();
            if (wcTimer) { clearTimeout(wcTimer); wcTimer = 0; }
            pop.style.willChange = "transform";
            pop.classList.add("is-dragging");
            if (scrim) scrim.classList.add("is-dragging");
          }
          pop.style.transform = `translate3d(0, ${pendingDy}px, 0)`;
          if (scrim && scrim.style) {
            scrim.style.opacity = String(Math.max(0, 1 - pendingDy / fadeDist));
          }
        };
        const onBodyAbort = () => {
          if (state === "dragging" || applied) endBodyTouch(true);
          else { unbindBodyWin(); state = "idle"; }
        };
        const onBodyVis = () => { if (document.hidden) onBodyAbort(); };
        const unbindBodyWin = () => {
          if (!winBound) return;
          winBound = false;
          window.removeEventListener?.("blur", onBodyAbort);
          document.removeEventListener?.("visibilitychange", onBodyVis);
        };
        const bindBodyWin = () => {
          if (winBound) return;
          winBound = true;
          window.addEventListener?.("blur", onBodyAbort);
          document.addEventListener?.("visibilitychange", onBodyVis);
        };
        const endBodyTouch = (cancelled) => {
          unbindBodyWin();
          cancelRaf();
          if (state !== "armed" && state !== "dragging") {
            state = "idle";
            return;
          }
          const wasDragging = state === "dragging";
          const hadApplied = applied;
          state = "idle";
          applied = false;
          const nowT = nowMs();
          const moved = Math.max(0, lastY - dragOriginY);
          const vy = wasDragging ? vel.release(moved, startT, nowT) : 0;
          const shouldClose = wasDragging && !cancelled && (moved >= threshold || (moved > 36 && vy > 0.45));
          if (wasDragging) skipClickUntil = nowT + 140;
          pop.classList.remove("is-dragging");
          if (scrim) scrim.classList.remove("is-dragging");
          if (wasDragging && !shouldClose && hadApplied) armSpring();
          else clearSpring();
          pop.style.transform = "";
          if (scrim && scrim.style) scrim.style.opacity = "";
          if (hadApplied) {
            if (isReduced()) clearWC();
            else wcTimer = setTimeout(clearWC, 320);
          }
          if (shouldClose) dismissFromDrag();
        };
        bodyZone.addEventListener("touchstart", (e) => {
          if (state === "dragging" || applied) endBodyTouch(true);
          state = "idle";
          if (!pop.classList.contains("is-sheet") || !isPopoverOpen(pop)) return;
          if (!e.touches || e.touches.length !== 1) return;
          if (e.target?.closest?.("input, textarea, select, [data-no-sheet-pull]")) return;
          if (hasSelection()) return;
          if ((bodyZone.scrollTop || 0) > 0.5) return;
          const sheetH = pop.offsetHeight || 360;
          threshold = Math.min(96, Math.max(76, sheetH * 0.22));
          fadeDist = Math.max(180, sheetH * 0.85);
          const t = e.touches[0];
          startX = t.clientX;
          startY = lastY = dragOriginY = t.clientY;
          startT = nowMs();
          vel.reset(startY, startT);
          pendingDy = 0;
          applied = false;
          state = "armed";
          bindBodyWin();
        }, { passive: true });
        bodyZone.addEventListener("touchmove", (e) => {
          if (state !== "armed" && state !== "dragging") return;
          if (!e.touches || e.touches.length !== 1) {
            if (state === "dragging") endBodyTouch(true);
            else { unbindBodyWin(); state = "rejected"; }
            return;
          }
          const t = e.touches[0];
          const cx = t.clientX, cy = t.clientY;
          const dx = cx - startX, dy = cy - startY;
          const absDx = Math.abs(dx), absDy = Math.abs(dy);
          const nowT = nowMs();
          if (state === "armed") {
            if (dy < -3 || (absDx > 5 && absDy <= absDx * AXIS_RATIO) || (bodyZone.scrollTop || 0) > 0.5) {
              unbindBodyWin();
              state = "rejected";
              return;
            }
            if (dy <= 3) return;
            if (absDy <= absDx * AXIS_RATIO) {
              if (absDx > 4) { unbindBodyWin(); state = "rejected"; }
              return;
            }
            if ((nowT - startT) > LONG_PRESS_MS || hasSelection()) {
              unbindBodyWin();
              state = "rejected";
              return;
            }
            if (e.cancelable) e.preventDefault();
            if (dy < 8) return;
            state = "dragging";
            dragOriginY = startY + 8;
            lastY = cy;
            vel.reset(dragOriginY, startT);
            vel.sample(cy, nowT);
            pendingDy = Math.max(0, cy - dragOriginY);
            if (!rafId) {
              if (typeof requestAnimationFrame === "function") rafId = requestAnimationFrame(flushBody);
              else flushBody();
            }
            return;
          }
          if (e.cancelable) e.preventDefault();
          lastY = cy;
          vel.sample(cy, nowT);
          pendingDy = Math.max(0, cy - dragOriginY);
          if (!rafId) {
            if (typeof requestAnimationFrame === "function") rafId = requestAnimationFrame(flushBody);
            else flushBody();
          }
        }, { passive: false });
        bodyZone.addEventListener("touchend", () => endBodyTouch(false), { passive: true });
        bodyZone.addEventListener("touchcancel", () => endBodyTouch(true), { passive: true });
      }
    }

    document.addEventListener("pointerup", (e) => {
      if (pendingCloseTrigger && e.target !== pendingCloseTrigger && !pendingCloseTrigger.contains?.(e.target)) {
        pendingCloseTrigger = null;
      }
      if (scrimHold && (!scrim || (e.target !== scrim && !scrim.contains?.(e.target)))) {
        clearScrimHold();
        if (!isPopoverOpen(pop)) hideScrim();
      }
    });
    document.addEventListener("pointercancel", () => {
      pendingCloseTrigger = null;
      if (scrimHold) {
        clearScrimHold();
        if (!isPopoverOpen(pop)) hideScrim();
      }
    });
    window.addEventListener("blur", () => {
      pendingCloseTrigger = null;
      if (scrimHold) {
        clearScrimHold();
        if (!isPopoverOpen(pop)) hideScrim();
      }
    });
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && pop && !hasNativePopover(pop) && isPopoverOpen(pop)) {
        hidePopoverEl(pop);
        restoreFocusAfterClose();
      }
    });
    document.addEventListener("click", (e) => {
      if (pop && !hasNativePopover(pop) && isPopoverOpen(pop) && !pop.contains(e.target) && e.target !== lastTrigger && !lastTrigger?.contains?.(e.target)) {
        hidePopoverEl(pop);
      }
    });
    window.addEventListener("resize", () => {
      if (pop && isPopoverOpen(pop)) {
        const wasSheet = pop.classList.contains("is-sheet");
        lastTrigger = resolveTrigger(lastTrigger);
        positionPopover(pop, lastTrigger);
        const nowSheet = pop.classList.contains("is-sheet");
        if (nowSheet !== wasSheet) {
          // The body markup is built for one of the two layouts, so crossing the
          // narrow threshold while open has to redraw it — otherwise the desktop
          // panel keeps the sheet's rows and vice versa. Re-place afterwards
          // since the swap changes the panel's height.
          renderPopoverBody();
          positionPopover(pop, lastTrigger);
        }
        if (nowSheet && !wasSheet) ensureSheetStacking(pop);
        else if (!nowSheet && wasSheet) hideScrim();
        setExpandedAria(true);
      } else if (!isNarrow() || (!scrimHold && isScrimOpen(getScrim()))) {
        hideScrim();
      }
    });
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && (!isNarrow() || (!scrimHold && !isPopoverOpen(pop))) && isScrimOpen(getScrim())) {
        hideScrim();
      }
    });
  }

  function init(opts = {}) {
    if (opts.api) hostAPI = opts.api;
    if (opts.toast) hostToast = opts.toast;
    if (typeof opts.getContext === "function") {
      hostGetContext = opts.getContext;
      try { setContext(hostGetContext(), { silent: true }); } catch {}
    }
    if (typeof opts.getDispatchContext === "function") {
      hostGetDispatchContext = opts.getDispatchContext;
      try { setDispatchContext(hostGetDispatchContext(), { silent: true }); } catch {}
    }
    wireDOM();
    if (!initialized) {
      initialized = true;
      renderTriggers();
    } else {
      renderTriggers();
    }
    fetchQuota({ localOnly: !activeContext.machine && !dispatchContext.machine });
  }

  function onLangChange() {
    renderTriggers();
    const pop = $("#quota-popover");
    if (isPopoverOpen(pop)) renderPopoverBody();
    else {
      syncRefreshControls();
      renderFooterUsage();
    }
  }

  window.__calicoQuota = {
    init,
    onEvent: (data) => {
      const previous = snapshot;
      applySnapshot(data, { mergeLocalOnly: true });
      if (hasNewRemoteUsage(previous, snapshot)) fetchQuota();
      else fetchMissingQuotaModels();
    },
    onLangChange,
    onContextChange,
    syncTriggers: renderTriggers,
    setContext,
    getContext: () => ({ ...activeContext }),
    setDispatchContext,
    getDispatchContext: () => ({ ...dispatchContext }),
    open: openQuota,
    close: () => hidePopoverEl($("#quota-popover")),
    refresh: manualRefresh,
    refreshMagpie,
    magpieId,
    magpieLabels,
    getSnapshot: () => snapshot,
    // Pure helpers exported for contract tests
    summarizeQuota,
    composerAlertState,
    dispatchQuotaState,
    summarizeFreshness,
    collectOverAlerts,
    classifyUnavailableAgent,
    isAgentStale,
    isWindowOver,
    quotaPacing,
    getMachineGroups,
    formatResetCountdown,
    formatUpdatedAgo,
    formatCompactTokens,
    formatTokenUsageSummary,
    isSafeUsageLinkURL,
    resolveUsageLink,
    isVisibleTrigger,
    resolveTrigger,
  };
})();
