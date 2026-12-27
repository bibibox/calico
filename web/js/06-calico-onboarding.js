  const ONB_CODES = ["not_installed", "auth", "region", "rate", "quota", "network", "launch_failed", "unknown"];
  const ONB_BADGE = {
    not_installed: { key: "calico.onb.failBadge.not_installed", zh: "引擎未安装" },
    auth: { key: "calico.onb.failBadge.auth", zh: "凭据已过期" },
    region: { key: "calico.onb.failBadge.region", zh: "当前地区不支持" },
    rate: { key: "calico.onb.failBadge.rate", zh: "额度暂受限" },
    quota: { key: "calico.onb.failBadge.quota", zh: "额度不足" },
    network: { key: "calico.onb.failBadge.network", zh: "网络连接异常" },
    launch_failed: { key: "calico.onb.failBadge.launch_failed", zh: "启动失败" },
    unknown: { key: "calico.onb.failBadge.unknown", zh: "启动遇到问题" },
  };
  const ONB_TITLE = {
    not_installed: { key: "calico.onb.failTitle.not_installed", zh: "没有找到可用的引擎" },
    auth: { key: "calico.onb.failTitle.auth", zh: "{engine} 登录态已过期" },
    region: { key: "calico.onb.failTitle.region", zh: "{engine} 不支持当前网络地区" },
    rate: { key: "calico.onb.failTitle.rate", zh: "{engine} 当前触发频率限制" },
    quota: { key: "calico.onb.failTitle.quota", zh: "{engine} 额度已用完" },
    network: { key: "calico.onb.failTitle.network", zh: "{engine} 连接网络失败" },
    launch_failed: { key: "calico.onb.failTitle.launch_failed", zh: "{engine} 启动失败" },
    unknown: { key: "calico.onb.failTitle.unknown", zh: "{engine} 暂时无法启动" },
  };
  const ONB_HUMAN = {
    not_installed: { key: "calico.onb.failHuman.not_installed", zh: "没有在本机找到 {engine} 的可执行文件。请先安装该引擎并完成登录，或一键切换到其他已安装引擎。" },
    auth: { key: "calico.onb.failHuman.auth", zh: "你已登录 Calico，但底层 {engine} CLI 的本机登录凭据已失效，暂时无法建立对话。你可以先一键切到其他已就绪引擎，或在终端重新登录后重试。" },
    region: { key: "calico.onb.failHuman.region", zh: "当前网络出口落在了该引擎不支持的地区（常见为代理节点波动）。可切换代理节点后重试，或直接切换到其他已装引擎。" },
    rate: { key: "calico.onb.failHuman.rate", zh: "上游接口返回了临时限流，预计几分钟后自动恢复。你可以先切到本机已就绪的其他引擎继续对话。" },
    quota: { key: "calico.onb.failHuman.quota", zh: "{engine} 账户额度或余额已用完，暂时无法发起请求。请在对应账户补充额度后重试，或切换到其他已装引擎。" },
    network: { key: "calico.onb.failHuman.network", zh: "{engine} 无法连接到网络服务，可能是网络、代理或 DNS 问题。检查网络后重试，或切换到其他已装引擎。" },
    launch_failed: { key: "calico.onb.failHuman.launch_failed", zh: "{engine} 进程启动后未能就绪。可展开技术细节查看原始诊断，或重试启动、切换其他引擎。" },
    unknown: { key: "calico.onb.failHuman.unknown", zh: "{engine} 启动时遇到未预期的问题。展开技术细节查看诊断，或重试启动、切换其他已装引擎。" },
  };
  const ONB_HINT = {
    region: { key: "calico.onb.hint.region", zh: "切换代理节点到受支持地区后点击重试，或切换其他引擎。" },
    rate: { key: "calico.onb.hint.rate", zh: "等待几分钟后点击重试。" },
    quota: { key: "calico.onb.hint.quota", zh: "在对应 CLI 账户中补充额度后重试。" },
    network: { key: "calico.onb.hint.network", zh: "检查网络或代理设置后重试。" },
    generic: { key: "calico.onb.hint.generic", zh: "查看上方诊断，或切换其他引擎。" },
  };
  function cliAuthMeta(kind, loginCmd) {
    const wk = onbWebKind(kind || sup.router?.kind || "");
    const engine = wk === "antigravity" ? "Antigravity"
      : wk === "claude" ? "Claude Code"
      : wk === "codex" ? "Codex"
      : wk === "cursor" ? "Cursor"
      : wk === "pi" ? "Pi"
      : wk === "omp" ? "Oh My Pi"
      : (onbEngineName(wk) || wk || "CLI");
    const bin = wk === "antigravity" ? "agy"
      : wk === "claude" ? "claude"
      : wk === "codex" ? "codex"
      : wk === "cursor" ? "cursor-agent"
      : wk === "pi" ? "pi"
      : wk === "omp" ? "omp"
      : (wk || "cli");
    const cmd = String(loginCmd || "").trim() || (
      wk === "antigravity" ? "agy"
        : wk === "claude" ? "claude auth login"
        : wk === "codex" ? "codex login"
        : wk === "cursor" ? "cursor-agent login"
        : wk === "pi" ? "pi"
        : wk === "omp" ? "omp"
        : bin
    );
    return { wk, engine, bin, cmd };
  }
  function onbRetryHint(code, kind) {
    if (code === "auth") {
      const cmd = kind === "antigravity" ? "agy"
        : kind === "claude" ? "claude auth login"
        : kind === "codex" ? "codex login"
        : kind === "cursor" ? "cursor-agent login"
        : kind === "pi" ? "pi"
        : kind === "omp" ? "omp"
        : "";
      if (cmd) return { cmd };
    }
    if (code === "not_installed") {
      const cli = onbCliRows().find((c) => onbWebKind(c.kind) === kind || c.id === kind);
      if (cli && cli.install_cmd) return { cmd: String(cli.install_cmd) };
    }
    const hint = ONB_HINT[code] || ONB_HINT.generic;
    return { text: tx(hint.key, hint.zh) };
  }
  // Its CLI needs a sign-in: it could not start, or stands at what reads as the sign-in page (held).
  function routerAuthBlocked(r) {
    return !!r && r.status !== "starting" && r.error?.code === "auth" && (!r.alive || !!r.error.held);
  }
  function routerAuthNoticeError(r) {
    return routerAuthBlocked(r) ? r.error : null;
  }
  function renderRouterAuthNotice(r) {
    const err = routerAuthNoticeError(r);
    if (!err) return "";
    const meta = cliAuthMeta(err.kind || r.kind, err.login_cmd);
    const titleText = err.reason === "not_signed_in"
      ? tx("calico.authNotice.titleNotSignedIn", "你已登录 Calico，但底层 {engine} CLI（{bin}）尚未登录", { engine: meta.engine, bin: meta.bin })
      : tx("calico.authNotice.titleExpired", "你已登录 Calico，但底层 {engine} CLI（{bin}）登录态已失效", { engine: meta.engine, bin: meta.bin });
    const cmdChip = `<span class="ra-cmd-wrap"><code class="ask-login-cmd">${esc(meta.cmd)}</code><button type="button" class="ra-copy" data-act="copy-cli-cmd" data-cmd="${esc(meta.cmd)}" aria-label="${esc(tx("calico.authNotice.copyAria", "复制终端登录命令 {cmd}", { cmd: meta.cmd }))}"><svg viewBox="0 0 16 16" aria-hidden="true"><rect x="5" y="5" width="8" height="8" rx="1.5" fill="none" stroke="currentColor" stroke-width="1.4"/><path d="M3 10.5V3.5A1.5 1.5 0 0 1 4.5 2h7" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg></button></span>`;
    const stepTpl = tx("calico.authNotice.step", "请先在电脑终端运行 {cmd} 完成登录，再点「我已登录，重试」（排队中的消息不会丢）。");
    const stepHTML = esc(stepTpl).replace("{cmd}", cmdChip);
    const retryBtn = `<button type="button" class="ask-login-retry" data-act="login-retry"><svg class="ask-login-retry-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.34-5.66" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round"/><path d="M20 4v4h-4" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/></svg><span class="ask-login-retry-label">${esc(tx("calico.askLoginRetry", "我已登录，重试"))}</span></button>`;
    const switchBtn = `<button type="button" class="ra-switch" data-act="open-engine-pop">${esc(tx("calico.authNotice.switchEngine", "切换引擎"))}</button>`;
    return `<div class="router-auth-note" role="note" data-router-auth-code="auth" data-router-auth-kind="${esc(meta.wk)}"><div class="ra-main"><div class="ra-title"><span class="dot blocked" aria-hidden="true"></span><span>${esc(titleText)}</span></div><div class="ra-step">${stepHTML}</div></div><div class="ra-actions">${retryBtn}${switchBtn}</div></div>`;
  }
  // It can't reach its model, and trying again by itself did not help: its network, or a region its engine refuses.
  function routerOutageError(r) {
    if (!r || r.status === "starting" || r.status === "working") return null;
    return r.error?.code === "region" || r.error?.code === "network" ? r.error : null;
  }
  function routerOutageHead(r) {
    if (routerAuthBlocked(r)) return { dot: "blocked", human: tx("calico.head.cliAuthNeeded", "底层引擎待登录") };
    const err = routerOutageError(r);
    return err && { dot: "blocked", human: err.code === "region" ? tx("calico.head.regionBlocked", "地区受限") : tx("calico.head.networkError", "网络异常") };
  }
  function renderRouterOutageNotice(r) {
    const err = routerOutageError(r);
    if (!err) return "";
    const meta = cliAuthMeta(err.kind || r.kind, err.login_cmd);
    const [titleText, stepText, retryText] = err.code === "region" ? [
      tx("calico.regionNotice.title", "当前网络出口落在了该引擎不支持的地区（常见为代理节点波动）"),
      tx("calico.regionNotice.step", "已自动重试 1 次仍未恢复。可切换代理节点后点「重试」，或直接「切换其他引擎」（排队中的消息不会丢）。"),
      tx("calico.regionNotice.retry", "重试"),
    ] : [
      tx("calico.networkNotice.title", "网络连接中断，自动重试后仍未恢复"),
      tx("calico.networkNotice.step", "可能是切网或 VPN 波动导致，恢复网络后点「重试连接」即可继续（排队中的消息不会丢）。"),
      tx("calico.networkNotice.retry", "重试连接"),
    ];
    const retryBtn = `<button type="button" class="ask-login-retry" data-act="region-retry"><svg class="ask-login-retry-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.34-5.66" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round"/><path d="M20 4v4h-4" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/></svg><span class="ask-login-retry-label">${esc(retryText)}</span></button>`;
    const switchBtn = `<button type="button" class="ra-switch" data-act="open-engine-pop">${esc(tx("calico.regionNotice.switchEngine", "切换其他引擎"))}</button>`;
    return `<div class="router-auth-note router-region-note" role="note" data-router-auth-code="${esc(err.code)}" data-router-auth-kind="${esc(meta.wk)}"><div class="ra-main"><div class="ra-title"><span class="dot blocked" aria-hidden="true"></span><span>${esc(titleText)}</span></div><div class="ra-step">${esc(stepText)}</div></div><div class="ra-actions">${retryBtn}${switchBtn}</div></div>`;
  }
  const ONB_COMPOSER_PH = {
    pick: { key: "calico.onb.composer.pick", zh: "选好引擎并启动后，即可在这里直接对话…" },
    none: { key: "calico.onb.composer.none", zh: "安装并检测到任意一个本机 CLI 后即可开始输入…" },
    fail: { key: "calico.onb.composer.fail", zh: "切换其他已装引擎或重试启动后，即可继续对话…" },
  };
  const ONB_IDEAS = [
    { labelKey: "calico.onb.idea1Label", labelZh: "同时查两件事，把结论合给我", promptKey: "calico.onb.idea1Prompt", promptZh: "帮我同时做两件事：一边看当前项目最近的改动和未解决的报错，一边查一下待办里今天最紧要的事项，两路做完合一份简短结论给我。" },
    { labelKey: "calico.onb.idea2Label", labelZh: "半小时后提醒我复查当前进度", promptKey: "calico.onb.idea2Prompt", promptZh: "帮我设一个 30 分钟后的提醒：到时候检查一下当前项目里还在跑的任务或未提交的改动，有需要处理的直接提醒我，没事就静默跳过。" },
    { labelKey: "calico.onb.idea3Label", labelZh: "记住我的规矩，以后照着办", promptKey: "calico.onb.idea3Prompt", promptZh: "记住两条我的习惯，写进长期记忆：以后汇报先给结论再给细节；改完代码先自己跑验证，没把握的改动先问我再动手。" },
  ];

  let morningNudge = { status: "" }; // "" | "pending" | "saving" | "enabled" | "skipped"
  let morningNudgeChecking = false;

  function isMobileViewportForNudge() {
    if (typeof innerWidth === "number" && innerWidth <= 760) return true;
    if (typeof matchMedia === "function") {
      try { if (matchMedia("(max-width: 760px)").matches) return true; } catch {}
    }
    const ua = typeof navigator !== "undefined" ? String(navigator.userAgent || "") : "";
    return /iPhone|iPod|Android.+Mobile/i.test(ua);
  }
  function hasAnyNotifyChannelConnected() {
    if ((Number(sup?.integrations_summary?.connected) || 0) > 0) return true;
    if (sup?.notify_configured) return true;
    const list = Array.isArray(intPayload?.integrations) ? intPayload.integrations : [];
    if (list.some((x) => x && x.enabled && x.configured && (x.health?.state === "connected" || x.health?.state === "ok"))) return true;
    const st = autoCache?.settings?.data?.settings;
    if (st && String(st.notify_webhook || "").trim()) return true;
    return false;
  }
  function hasAnyPairedPhone() {
    if ((Number(sup?.paired_browsers) || 0) > 0) return true;
    if (store.get("nudge.phonePaired", false)) return true;
    const devs = Array.isArray(devPayload?.devices) ? devPayload.devices : [];
    return devs.some((d) => d && d.kind !== "machine");
  }
  function shouldShowMobileNudge() {
    if (cachePreAuth) return false;
    if (store.get("nudge.mobileDismissed", false)) return false;
    if (isMobileViewportForNudge()) return false;
    if (hasAnyPairedPhone()) return false;
    if (hasAnyNotifyChannelConnected()) return false;
    return true;
  }
  function renderMobileNudgeHtml(slot = "onb") {
    if (!shouldShowMobileNudge()) return "";
    return `<div class="mobile-nudge-line is-${esc(slot)}" data-mobile-nudge="${esc(slot)}">`
      + `<button type="button" class="mn-link" data-act="open-mobile-connect">${esc(tx("nudge.mobileLine", "合上电脑也能用手机接着看 →"))}</button>`
      + `<button type="button" class="mn-dismiss" data-act="dismiss-mobile-nudge" aria-label="${esc(tx("nudge.dismissAria", "不再显示手机接入提示"))}" title="${esc(tx("nudge.dismissAria", "不再显示手机接入提示"))}">×</button>`
      + `</div>`;
  }
  async function maybePromptMorningBriefAfterNotify() {
    if (morningNudgeChecking || morningNudge.status) return;
    if (store.get("nudge.morningAsked", false)) return;
    morningNudgeChecking = true;
    try {
      const routines = await loadRecommendedRoutines();
      if (routines?.morning_brief?.enabled) {
        store.set("nudge.morningAsked", true);
        return;
      }
      morningNudge = { status: "pending" };
      store.set("nudge.morningAsked", true);
      if (view === "calico") renderSuper({ force: true });
    } catch {} finally {
      morningNudgeChecking = false;
    }
  }
  async function handleMorningNudgePick(wantEnable) {
    if (!wantEnable) {
      morningNudge = { status: "skipped" };
      renderSuper({ force: true });
      return;
    }
    if (morningNudge.status === "saving") return;
    morningNudge = { status: "saving" };
    renderSuper({ force: true });
    try {
      await loadRecommendedRoutines().catch(() => null);
      const base = recommendedBaseSnapshot();
      const nextSettings = {
        ...base,
        morning_brief: { enabled: true, at: base?.morning_brief?.at || "09:00" },
      };
      const res = await api("/api/super/settings", { body: { settings: nextSettings } });
      if (res?.settings) {
        recommendedBase = { ...res.settings };
        cacheSettingsData(res, true);
        if (autoCache.timers) autoCache.timers.routines = recommendedRoutinesFrom(res.settings);
      }
      morningNudge = { status: "enabled" };
      toast(tx("nudge.morningDone", "已开启每日晨报 · 09:00"));
    } catch (err) {
      morningNudge = { status: "pending" };
      toast(err?.message || tx("set.saveErr", "保存失败：{msg}", { msg: "" }), "attn");
    }
    renderSuper({ force: true });
  }
  function renderMorningNudgeItem() {
    if (!morningNudge.status || morningNudge.status === "skipped") return null;
    const isPending = morningNudge.status === "pending" || morningNudge.status === "saving";
    const busy = morningNudge.status === "saving";
    const optsHtml = isPending
      ? `<div class="decision-wrap"><div class="reply-opts"><button type="button" class="reply-opt" data-act="morning-nudge-yes"${busy ? " disabled" : ""}><span class="reply-opt-txt">${esc(tx("nudge.morningYes", "打开 · 每天 09:00"))}</span></button><button type="button" class="reply-opt" data-act="morning-nudge-no"${busy ? " disabled" : ""}><span class="reply-opt-txt">${esc(tx("nudge.morningNo", "先不用"))}</span></button></div></div>`
      : `<div class="reply-receipt is-morning-done"><span class="rr-inline-ok">${ICON_RECEIPT_PAW}<span>${esc(tx("nudge.morningDone", "已开启每日晨报 · 09:00"))}</span></span></div>`;
    return {
      key: "__morning_nudge__",
      role: "calico",
      sig: `mn|${curLang()}|${morningNudge.status}`,
      render: () => `<div class="say is-morning-nudge"><span class="avatar">${calicoAvatarImgHTML()}</span><div class="msg assistant"><p>${esc(tx("nudge.morningAsk", "消息通知已经连好了，以后需要拍板我会直接发到你手机。要不要顺手把「每天 9 点 30 秒晨报」也打开？"))}</p>${optsHtml}</div></div>`,
    };
  }
  async function openMobileConnectSheet() {
    const dlg = $("#mobile-connect-sheet");
    const body = $("#mc-body");
    if (!dlg || !body) { location.hash = "#/devices"; return; }
    const renderBody = (phoneURL, loading) => {
      const qrHtml = loading
        ? `<div class="mc-qr-placeholder">${esc(tx("nudge.qrLoading", "正在生成配对二维码…"))}</div>`
        : phoneURL
          ? `<div class="mc-qr-box"><img class="mc-qr" width="144" height="144" alt="${esc(tx("dev.pairQrAlt", "配对二维码"))}" src="/api/qr?text=${encodeURIComponent(phoneURL)}"></div>`
          : "";
      const linkRow = loading
        ? `<div class="code mc-code mc-code-placeholder" aria-hidden="true"><span>&nbsp;</span><button type="button" class="icon-btn" tabindex="-1" aria-hidden="true"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2"/></svg></button></div>`
        : phoneURL
          ? `<div class="code mc-code"><span>${esc(phoneURL)}</span><button type="button" class="icon-btn" data-mc-copy="${esc(phoneURL)}" title="${esc(tx("common.copy", "复制"))}"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div>`
          : "";
      body.innerHTML = `
        <section class="mc-sec">
          <div class="mc-sec-head">
            <h3 class="mc-sec-title">${esc(tx("nudge.qrTitle", "手机扫码直接打开"))}</h3>
            <button type="button" class="mc-link-btn" data-mc-goto="devices">${esc(tx("nudge.qrManage", "管理设备 ›"))}</button>
          </div>
          <p class="mc-sec-hint">${esc(tx("nudge.qrHint", "相机扫码即可免密打开，支持添加到主屏幕。"))}</p>
          ${qrHtml}
          ${linkRow}
        </section>
        <section class="mc-sec">
          <div class="mc-sec-head">
            <h3 class="mc-sec-title">${esc(tx("nudge.channelTitle", "推送到常用消息软件"))}</h3>
          </div>
          <p class="mc-sec-hint">${esc(tx("nudge.channelHint", "接入飞书或其他推送通道，需要拍板或任务完成时直接发到手机。"))}</p>
          <div class="mc-sec-acts">
            <button type="button" class="btn small" data-mc-goto="integrations">${esc(tx("nudge.channelBtn", "配置消息接入 ›"))}</button>
          </div>
        </section>`;
    };
    renderBody("", true);
    body.scrollTop = 0;
    if (!dlg.open) dlg.showModal();
    try {
      const r = await api("/api/devices").catch(() => null);
      if (r) devPayload = r;
      const addrs = r?.addresses || [];
      const baseAddr = (addrs.includes(devAddr) ? devAddr : addrs[0]) || location.origin;
      await reconcilePairKind("browser").catch(() => {});
      const fresh = pairing.browser && pairing.browser.expires - Date.now() > 15000;
      if (!fresh) await newCode("browser").catch(() => {});
      const pb = pairing.browser;
      const phoneURL = pb?.code ? `${baseAddr}/?pair=${pb.code}` : baseAddr;
      if (dlg.open) renderBody(phoneURL, false);
    } catch {
      if (dlg.open) renderBody(location.origin, false);
    }
  }
  $("#mc-close")?.addEventListener("click", () => { $("#mobile-connect-sheet")?.close?.(); });
  $("#mobile-connect-sheet")?.addEventListener("click", async (ev) => {
    const dlg = $("#mobile-connect-sheet");
    if (ev.target === dlg) { dlg.close(); return; }
    const copyBtn = ev.target.closest?.("[data-mc-copy]");
    if (copyBtn) {
      try { await copy(copyBtn.dataset.mcCopy); flashCopyButtonOk(copyBtn, 1500); toast(tx("common.copied", "已复制"), "ok"); } catch (err) { toast(err.message, "attn"); }
      return;
    }
    const gotoBtn = ev.target.closest?.("[data-mc-goto]");
    if (!gotoBtn) return;
    const dest = gotoBtn.dataset.mcGoto;
    dlg.close();
    if (dest === "devices") {
      location.hash = "#/devices";
    } else if (dest === "integrations") {
      autoTab = "integrations";
      store.set("autoTab", autoTab);
      syncAutoTabsUI(autoTab);
      if (view === "auto") loadAuto();
      else location.hash = "#/auto?tab=integrations";
    }
  });
  const ONB_MARK = `<img class="calico-mark" src="${ICON_SRC}" alt="">`;
  const ONB_CHEV_SVG = `<svg class="onb-chev" viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M4.5 6.25L8 9.75l3.5-3.5"/></svg>`;

  const onb = {
    loadState: "",        // "" (not fetched) | "loading" | "ok" | "fail"
    data: null,
    fetchSeq: 0,
    phaseOverride: "",    // "" | "pick" | "none" — explicit "view all" from fail
    launching: false,
    launchKind: "",
    launchAction: "",     // "" | "launch" (pick/quick) | "alt" (fail alt row) | "retry"
    launchTimer: 0,
    launchErrSig: "",
    selectedKind: "",
    selectedModel: "",
    readySavingModel: "",
    models: {},           // webKind -> /api/models info
    modelsLoaded: {},
    scanning: false,
    copiedCli: "",
    copiedDiag: false,
    diagOpen: false,
    guideCli: "",        // cli id whose no-command guidance panel is expanded
    copyTimer: 0,
    diagTimer: 0,
    bound: false,
    renderedPhase: "",
  };

  function onbWebKind(k) {
    if (k === "agy") return "antigravity";
    if (k === "cursor-agent") return "cursor";
    if (k === "oh-my-pi") return "omp";
    if (k === "claude" || k === "codex" || k === "antigravity" || k === "cursor" || k === "pi" || k === "omp") return k;
    return "";
  }
  function onbHistoryFree(entries) {
    return !entries || !entries.some((e) => e && (e.role === "user" || e.role === "calico"));
  }
  function onbActive(historyFree) {
    return !!historyFree && onb.loadState !== "fail";
  }
  function onbError() {
    return (sup.router && sup.router.error) || (onb.data && onb.data.error) || null;
  }
  function onbCliRows() { return Array.isArray(onb.data?.clis) ? onb.data.clis : []; }
  function onbEngineRows() { return Array.isArray(onb.data?.engines) ? onb.data.engines : []; }
  function onbCliById(id) { return onbCliRows().find((c) => c.id === id) || null; }
  function onbEngineName(kind) {
    const wk = onbWebKind(kind) || kind || "";
    const eng = onbEngineRows().find((e) => e.kind === wk);
    if (eng && eng.label) return eng.label;
    const cli = onbCliRows().find((c) => c.kind === wk || c.id === wk);
    if (cli && cli.name) return cli.name;
    return CHP_ENGINE_SHORT[wk] || kind || "";
  }
  function onbModelInfo(kind) {
    const cur = onb.models[kind];
    if (cur?.models?.length) return cur;
    const cached = kind ? modelInfoResolved[chpKindKey(kind) + "@"] : null;
    return cached?.models?.length ? cached : (cur || { models: [], default: "" });
  }
  function onbHumanModelId(raw) {
    return friendlyModelDisplay(raw, { keepEffortInName: true }).name;
  }
  function onbModelLabel(kind, modelId) {
    const info = onbModelInfo(kind);
    if (modelId) {
      const fm = friendlyModelDisplay(modelId, { info, kind, keepEffortInName: true });
      if (fm.name) return fm.name;
    }
    return defaultModelName(info) || tx("calico.onb.modelDefault", "默认模型");
  }
  function onbDefaultModelId(kind) {
    const info = onbModelInfo(kind);
    if (info.default) return info.default;
    return (info.models || [])[0]?.id || "";
  }
  function onbDefaultModelLabel(kind) {
    const info = onbModelInfo(kind);
    const m0 = (info.models || [])[0];
    return defaultModelName(info) || (m0 ? friendlyCatalogModelName(m0) : "") || tx("calico.onb.modelDefault", "默认模型");
  }
  function onbPreferredModel(kind) {
    if (onb.selectedKind === kind && onb.selectedModel) return onb.selectedModel;
    const d = onb.data;
    if (d && onbWebKind(d.current) === kind && d.model) return d.model;
    return onbDefaultModelId(kind);
  }
  function onbReadyModel() {
    const d = onb.data, r = sup.router || {}, useSet = chpUseSettingsBase(r);
    const kind = onbWebKind((useSet && chpSettingsBase.router_kind) || r.kind || d?.current || onb.selectedKind);
    const defId = kind ? onbDefaultModelId(kind) : "";
    const modelId = useSet
      ? (chpSettingsBase.router_model || defId || r.model || d?.model || "")
      : (r.model || d?.model || defId);
    return { kind, modelId, label: modelId ? onbModelLabel(kind, modelId) : "" };
  }
  function onbFastRecModel(kind, models, defId, activeId) {
    if (models.length < 2) return { id: "", fast: false };
    const tok = (w) => new RegExp(`(?:^|[-_/:(\\s])${w}(?:$|[-_/:)\\s])`, "i");
    const find = (w) => models.find((m) => m && tok(w).test(`${m.id} ${m.label || ""}`));
    const base = String(activeId || defId || "").match(/^(.+)-(?:off|minimal|low|medium|high|xhigh|max)$/i);
    const hit = (base && models.find((m) => m?.id?.toLowerCase() === base[1].toLowerCase() + "-medium"))
      || find("sonnet") || find("medium")
      || (kind === "cursor" && models.find((m) => m?.id?.toLowerCase() === "auto"))
      || find("(?:mini|flash|fast)");
    if (hit) return { id: hit.id, fast: true };
    return defId && models.some((m) => m?.id === defId) ? { id: defId, fast: false } : { id: "", fast: false };
  }
  function onbReadyQuickModels(kind, activeId) {
    const info = onbModelInfo(kind), all = (info.models || []).filter((m) => m?.id);
    if (all.length < 2) return { list: [], rec: { id: "", fast: false }, hasMore: false };
    const rec = onbFastRecModel(kind, all, info.default || "", activeId);
    if (all.length <= 4) return { list: all, rec, hasMore: false };
    const want = new Set([activeId, rec.id, info.default].filter((id) => id && all.some((m) => m.id === id)));
    for (const m of all) if (want.size < 4 && !/orchestrator/i.test(m.id)) want.add(m.id);
    for (const m of all) if (want.size < 4) want.add(m.id);
    return { list: all.filter((m) => want.has(m.id)), rec, hasMore: all.length > want.size };
  }
  function onbPhase() {
    if (onb.loadState !== "ok") return "loading";
    if (onb.phaseOverride === "pick" || onb.phaseOverride === "none") return onb.phaseOverride;
    const err = onbError();
    if (err && ONB_BADGE[err.code]) return "fail";
    const engines = onbEngineRows();
    if (!engines.length) return "none";
    const cur = onbWebKind(onb.data?.current);
    const rk = onbWebKind(sup.router && sup.router.kind);
    const r = sup.router || {};
    if ((cur && engines.some((e) => e.kind === cur))
      || (rk && engines.some((e) => e.kind === rk))
      || r.alive || r.status === "starting" || r.status === "working") {
      return "ready";
    }
    return "pick";
  }
  function onbDiagnosticText() {
    const err = onbError();
    const lines = ["Calico onboarding diagnostic", "time: " + new Date().toISOString()];
    if (err) {
      lines.push("code: " + err.code);
      if (err.kind) lines.push("engine: " + err.kind);
      if (err.at) lines.push("error_at: " + err.at);
      if (err.retries) lines.push("retries: " + err.retries);
      if (err.detail) lines.push("detail: " + err.detail);
    }
    const d = onb.data;
    if (d) {
      lines.push("current: " + (d.current || ""));
      lines.push("model: " + (d.model || ""));
      lines.push("clis: " + onbCliRows().map((c) =>
        `${c.id}=${c.installed ? (c.path || "installed") : "missing"}${c.version ? "(" + c.version + ")" : ""}`).join(", "));
    }
    return lines.join("\n");
  }
  function onbItemSig() {
    const err = onbError();
    const errSig = err ? [err.code, err.kind || "", err.detail || "", err.at || "", err.retries || 0].join("~") : "";
    const cliSig = onbCliRows().map((c) =>
      [c.id, c.installed ? 1 : 0, c.path || "", c.version || "", c.kind || "", c.router ? 1 : 0,
        c.desktop_installed ? 1 : 0, c.install_cmd ? 1 : 0].join(":")).join(",");
    const engSig = onbEngineRows().map((x) => `${x.kind}=${x.installed ? 1 : 0}/${x.label || ""}`).join(",");
    const modelSig = onbEngineRows().map((x) => {
      const info = onb.models[x.kind] || {};
      const ids = (info.models || []).map((m) => m.id + "|" + (m.label || "")).join(";");
      return `${x.kind}=[${ids}]#def=${info.default || ""}`;
    }).join(",");
    return [
      curLang(),
      onbPhase(),
      onb.loadState,
      onb.phaseOverride,
      onb.launching ? 1 : 0,
      onb.launchKind,
      onb.scanning ? 1 : 0,
      onb.copiedCli,
      onb.copiedDiag ? 1 : 0,
      onb.diagOpen ? 1 : 0,
      onb.guideCli,
      onb.selectedKind,
      onb.selectedModel,
      onb.readySavingModel,
      onbReadyModel().modelId,
      onb.data ? [onb.data.current || "", onb.data.model || "", onb.data.scanned_at || ""].join("|") : "",
      cliSig,
      engSig,
      modelSig,
      errSig,
      (sup.router && sup.router.status) || "",
      sup.router && sup.router.alive ? 1 : 0,
      sup.router && sup.router.pending ? 1 : 0,
      shouldShowMobileNudge() ? 1 : 0,
    ].join("§");
  }
  function onbBodyPart() { return "onb:" + onbItemSig(); }

  async function ensureOnbModels(kind) {
    if (!kind) return onb.models[kind] || { models: [] };
    if (onb.modelsLoaded[kind]) return onb.models[kind] || { models: [] };
    try {
      const info = await modelsFor(chpKindKey(kind), "");
      onb.models[kind] = info || { models: [] };
    } catch {
      onb.models[kind] = { models: [] };
    }
    onb.modelsLoaded[kind] = true;
    return onb.models[kind];
  }

  async function loadOnboarding(force, silent) {
    if (!force && onb.loadState !== "") return;
    const seq = ++onb.fetchSeq;
    if (!silent) onb.loadState = "loading";
    try {
      let d = null;
      for (let attempt = 0; attempt < 2; attempt += 1) {
        if (seq !== onb.fetchSeq) return;
        try {
          d = await api("/api/super/onboarding", { timeout: 8000 });
          break;
        } catch (err) {
          if (attempt === 1) throw err;
          d = null;
        }
      }
      if (seq !== onb.fetchSeq) return;
      if (!d || !Array.isArray(d.clis)) throw new Error("bad onboarding payload");
      onb.data = d;
      onb.loadState = "ok";
      const kinds = onbEngineRows().map((e) => e.kind);
      const curKind = onbWebKind((sup.router && sup.router.kind) || d.current);
      if (curKind && !kinds.includes(curKind)) kinds.push(curKind);
      if (!onb.selectedKind || !kinds.includes(onb.selectedKind)) {
        const cur = onbWebKind(d.current);
        onb.selectedKind = cur && kinds.includes(cur) ? cur : (kinds[0] || "");
      }
      if (!onb.selectedModel) onb.selectedModel = "";
      try { renderSuper({ force: true }); } catch {}
      await Promise.all(kinds.map((kind) => ensureOnbModels(kind)));
      if (seq !== onb.fetchSeq) return;
      try { renderSuper({ force: true }); } catch {}
    } catch {
      if (seq !== onb.fetchSeq) return;
      if (!silent) {
        onb.loadState = "fail";
        try { renderSuper({ force: true }); } catch {}
      }
    }
  }

  function onbRenderLoading(enterCls) {
    return `<div class="onb-shell${enterCls}" data-onb-phase="loading">
      <div class="onb-surface">
        <div class="onb-head-center">
          <span class="onb-mark-wrap is-lg" aria-hidden="true">${ONB_MARK}</span>
          <div class="onb-loading-row"><span class="btn-spin" aria-hidden="true"></span><span>${esc(tx("calico.onb.loading", "正在检测本机引擎…"))}</span></div>
        </div>
      </div>
    </div>`;
  }

  function onbRenderReady(enterCls) {
    const rm = onbReadyModel();
    const sub = rm.label
      ? tx("calico.onb.readySub", "当前使用 {model}。直接发一句话，它会理解上下文并在本机并行推进。", { model: rm.label })
      : tx("calico.onb.readySubNoModel", "已检测到本机可用引擎。直接发一句话，它会理解上下文并在本机并行推进。");
    const engName = onbEngineName(rm.kind || onb.selectedKind);
    const quick = onbReadyQuickModels(rm.kind || onb.selectedKind, rm.modelId);
    const busy = !!(onb.readySavingModel || chpModelSaving !== null);
    let quickHtml = "";
    if (quick.list.length >= 2) {
      const hasChk = quick.list.some((m) => m.id === rm.modelId);
      const chk = `<svg class="ready-model-chk" viewBox="0 0 16 16" aria-hidden="true"><path d="M3.2 8.4l3.1 3.1 6.5-6.8"/></svg>`;
      const chips = quick.list.map((m, i) => {
        const on = m.id === rm.modelId, isRec = quick.rec.id === m.id;
        const recTag = isRec ? `<span class="ready-model-rec">${esc(quick.rec.fast ? tx("calico.onb.fastRecTag", "快 · 推荐") : tx("calico.onb.recPill", "推荐"))}</span>` : "";
        const ttl = isRec && quick.rec.fast ? ` title="${esc(tx("calico.onb.fastRecTitle", "推荐快速档"))}"` : "";
        const dispM = friendlyCatalogModelName(m) || m.id;
        return `<button type="button" class="ready-model-chip${onb.readySavingModel === m.id ? " is-saving" : ""}${isRec ? " is-rec" : ""}" role="radio" aria-checked="${on}" tabindex="${on || (!hasChk && !i) ? 0 : -1}" data-onb-ready-model="${esc(m.id)}"${ttl}${busy ? " disabled" : ""}>${on ? chk : ""}<span class="ready-model-name">${esc(dispM)}</span>${recTag}</button>`;
      }).join("");
      const more = quick.hasMore ? `<button type="button" class="ready-model-more" data-onb-open-pop>${esc(tx("calico.onb.moreModels", "更多"))}</button>` : "";
      quickHtml = `<div class="ready-models-row"><div class="ready-models" role="radiogroup" aria-label="${esc(tx("calico.onb.readyModelsAria", "常用模型快选"))}">${chips}</div>${more}</div>`;
    }
    const ideas = ONB_IDEAS.map((idea) => `
          <button type="button" class="idea-btn" data-idea="${esc(tx(idea.promptKey, idea.promptZh))}">
            <span>${esc(tx(idea.labelKey, idea.labelZh))}</span>
          </button>`).join("");
    return `<div class="onb-shell is-ready-shell${enterCls}" data-onb-phase="ready">
      <div class="onb-surface">
        <div class="onb-head-center">
          <span class="onb-mark-wrap is-lg" aria-hidden="true">${ONB_MARK}</span>
          <button type="button" class="ready-status-btn" data-onb-open-pop aria-expanded="false" aria-controls="calico-head-pop" aria-label="${esc(tx("calico.onb.openPopAria", "打开引擎与模型切换"))}">
            <span class="dot sm online" aria-hidden="true"></span>
            <span>${esc(tx("calico.onb.readyPrefix", "Calico 已就绪"))} · <span class="ready-engine-name">${esc(engName)}</span></span>
            <span class="ready-switch-hint"><span>${esc(tx("calico.onb.switchHint", "换引擎"))}</span>${ONB_CHEV_SVG}</span>
          </button>
          <p class="onb-sub onb-ready-sub">${esc(sub)}</p>
        </div>${quickHtml}
        <div class="ready-ideas" role="group" aria-label="${esc(tx("calico.onb.ideasAria", "一键开聊示例"))}">${ideas}
        </div>${renderMobileNudgeHtml("onb")}
      </div>
    </div>`;
  }

  function onbRenderPick(enterCls) {
    const engines = onbEngineRows();
    if (!onb.selectedKind || !engines.some((e) => e.kind === onb.selectedKind)) {
      const cur = onbWebKind(onb.data?.current);
      onb.selectedKind = cur && engines.some((e) => e.kind === cur) ? cur : (engines[0]?.kind || "");
    }
    const selKind = onb.selectedKind;
    const rows = engines.map((eng) => {
      const kind = eng.kind;
      const selected = kind === selKind;
      const info = onbModelInfo(kind);
      const models = info.models || [];
      const activeId = (onb.selectedModel && selected) ? onb.selectedModel : (info.default || models[0]?.id || "");
      const cli = onbCliById(kind);
      const defaultLabel = defaultModelName(info) || models[0]?.label || tx("calico.onb.modelDefault", "默认模型");
      const chips = selected ? `<div class="engine-models-bar" role="group" aria-label="${esc(tx("calico.onb.modelAria", "{engine} 推荐模型", { engine: eng.label || onbEngineName(kind) }))}">
            <span class="engine-models-label">${esc(tx("calico.onb.modelLabel", "模型"))}</span>
            ${models.length ? models.map((m) => `
            <button type="button" class="model-chip" data-onb-model="${esc(kind + ":" + m.id)}" title="${esc(m.id)}" aria-pressed="${(onb.selectedModel || activeId) === m.id}">${esc(friendlyCatalogModelName(m) || m.id)}</button>`).join("")
        : `<button type="button" class="model-chip" data-onb-model="${esc(kind + ":")}" aria-pressed="true">${esc(tx("calico.onb.modelDefault", "默认模型"))}</button>`}
          </div>` : "";
      return `
        <div class="engine-row${selected ? " is-selected" : ""}">
          <button type="button" class="engine-row-btn" role="radio" aria-checked="${selected ? "true" : "false"}" data-onb-select="${esc(kind)}"${onb.launching ? " disabled" : ""}>
            <span class="engine-left">
              <span class="radio-circle" aria-hidden="true"></span>
              <span class="engine-info">
                <span class="engine-name-line">
                  <span class="engine-ico" aria-hidden="true">${engineGlyph(kind)}</span>
                  <span class="engine-name">${esc(eng.label || onbEngineName(kind))}</span>
                  <span class="engine-cmd">${esc(cli?.bin || chpKindKey(kind))}</span>
                  ${cli?.recommended ? `<span class="engine-rec-pill">${esc(tx("calico.onb.recPill", "推荐"))}</span>` : ""}
                </span>
                <span class="engine-sub">${esc(tx("calico.onb.rowDefaultSub", "默认 · {model}", { model: defaultLabel }))}</span>
              </span>
            </span>
            <span class="engine-state-tag"><span class="dot sm online" aria-hidden="true"></span>${esc(tx("calico.onb.engineReadyTag", "可用"))}</span>
          </button>
          ${chips}
        </div>`;
    }).join("");
    return `<div class="onb-shell${enterCls}" data-onb-phase="pick">
      <div class="onb-surface">
        <div class="onb-head-left">
          <span class="onb-mark-wrap" aria-hidden="true">${ONB_MARK}</span>
          <div class="onb-head-copy">
            <h2 class="onb-title">${esc(tx("calico.onb.pickTitle", "选一个本机引擎，马上开始"))}</h2>
            <p class="onb-sub">${esc(tx("calico.onb.pickSub", "检测到 {n} 个本机可用引擎，直接复用现有登录凭据，不会改动原配置。", { n: engines.length }))}</p>
          </div>
        </div>
        <div class="engine-list" role="radiogroup" aria-label="${esc(tx("calico.onb.pickAria", "选择本机 CLI 引擎"))}">${rows}
        </div>
        <div class="onb-foot">
          <span class="onb-foot-note">${esc(tx("calico.onb.footNotePick", "随时可在左上角顶栏切换引擎与模型"))}</span>
          <button type="button" class="btn primary" data-onb-launch${onb.launching || !selKind ? " disabled" : ""}>
            ${onb.launching
              ? `<span class="btn-spin" aria-hidden="true"></span><span>${esc(tx("calico.onb.launching", "正在启动 Calico，马上就能开始对话…"))}</span>`
              : `<span>${esc(tx("calico.onb.launch", "用它启动 Calico"))}</span>`}
          </button>
        </div>
      </div>
    </div>`;
  }

  function onbRenderNone(enterCls) {
    const clis = onbCliRows();
    const routerInstalled = clis.filter((c) => c.router && c.installed);
    const found = routerInstalled.length > 0;
    const names = routerInstalled.map((c) => c.name).join(curLang() === "en" ? ", " : "、");
    const rows = clis.map((cli) => {
      const copied = onb.copiedCli === cli.id;
      const desktopOnly = !cli.installed && !!cli.desktop_installed;
      const hasCmd = !!cli.install_cmd;
      const guideOpen = onb.guideCli === cli.id;
      let dotCls = "idle", statusTxt = tx("calico.onb.cliMissing", "未安装"), statusCls = "";
      if (cli.installed) {
        dotCls = "online";
        statusCls = "is-ok";
        statusTxt = cli.version || tx("calico.onb.cliInstalled", "已安装");
      }
      let right;
      if (cli.router && cli.installed) {
        right = `<button type="button" class="btn sm primary" data-onb-quick-launch="${esc(cli.kind)}"${onb.launching ? " disabled" : ""}>${esc(tx("calico.onb.quickLaunch", "直接启动"))}</button>`;
      } else if (cli.installed) {
        right = `<span class="cli-state-ok">${esc(cli.version || tx("calico.onb.cliInstalled", "已安装"))}</span>`;
      } else if (hasCmd) {
        right = `<button type="button" class="cli-copy-btn${copied ? " is-copied" : ""}" data-onb-copy-cli="${esc(cli.id)}">${esc(tx("calico.onb.copyInstall", "复制安装命令"))}</button>`;
      } else {
        right = `<button type="button" class="cli-copy-btn cli-guide-btn" data-onb-guide-cli="${esc(cli.id)}" aria-expanded="${guideOpen ? "true" : "false"}" aria-controls="cli-guide-${esc(cli.id)}">${esc(tx("calico.onb.guideBtn", "查看安装指引"))}</button>`;
      }
      const desktopHint = desktopOnly
        ? `<span class="cli-desktop-hint">${esc(tx("calico.onb.desktopHint", "检测到已装桌面端，仍需安装 CLI"))}</span>` : "";
      const guidePanel = (!cli.installed && !hasCmd && guideOpen)
        ? `<div class="cli-guide" id="cli-guide-${esc(cli.id)}">${esc(tx("calico.onb.guideHint", "「{name}」暂无一键安装命令，请从其官方网站下载命令行版本并加入 PATH，安装完成后点下方「重新检测」。", { name: cli.name }))}</div>`
        : "";
      return `
        <div class="cli-row${desktopOnly ? " has-desktop-hint" : ""}">
          <div class="cli-left">
            <span class="dot sm ${dotCls}" aria-hidden="true"></span>
            <div class="cli-text">
              <div class="cli-name-row">
                <span class="cli-name">${esc(cli.name)}</span>
                <span class="cli-bin">${esc(cli.bin)}</span>
              </div>
              <span class="cli-status-txt ${statusCls}">${esc(statusTxt)}</span>
              ${desktopHint}
              ${guidePanel}
            </div>
          </div>
          ${right}
        </div>`;
    }).join("");
    const banner = found ? `<div class="cli-found-banner">
          <span class="cli-found-msg"><span class="dot sm online" aria-hidden="true"></span>${esc(tx("calico.onb.foundBanner", "已检测到 {names}", { names }))}</span>
          <button type="button" class="btn sm" data-onb-goto-pick>${esc(tx("calico.onb.gotoPick", "去选引擎"))}</button>
        </div>` : "";
    return `<div class="onb-shell${enterCls}" data-onb-phase="none">
      <div class="onb-surface">
        <div class="onb-head-left">
          <span class="onb-mark-wrap is-muted" aria-hidden="true">${ONB_MARK}</span>
          <div class="onb-head-copy">
            <h2 class="onb-title">${esc(found ? tx("calico.onb.foundTitle", "已找到可用 CLI 引擎") : tx("calico.onb.noneTitle", "未检测到可用的本机 CLI"))}</h2>
            <p class="onb-sub">${esc(found ? tx("calico.onb.foundSub", "点右侧「直接启动」即可原地开聊，或点「去选引擎」挑选默认模型。") : tx("calico.onb.noneSub", "Calico 通过命令行驱动 Agent：仅装桌面端 App（如 IDE 或桌面客户端）无法直接启动；请先安装任意一个 CLI，再点「重新检测」。"))}</p>
          </div>
        </div>
        <div class="cli-list" role="group" aria-label="${esc(tx("calico.onb.cliAria", "支持的本机 CLI 状态列表"))}">${rows}
        </div>
        ${banner}
        <div class="onb-foot">
          <span class="onb-foot-note">${esc(tx("calico.onb.footNoteNone", "支持本机 PATH 中任意已安装的代理 CLI"))}</span>
          <button type="button" class="btn primary" data-onb-rescan${onb.scanning ? " disabled" : ""}>
            ${onb.scanning
              ? `<span class="btn-spin" aria-hidden="true"></span><span>${esc(tx("calico.onb.rescanning", "正在扫描本机 CLI…"))}</span>`
              : `<span>${esc(tx("calico.onb.rescan", "重新检测"))}</span>`}
          </button>
        </div>
      </div>
    </div>`;
  }

  function onbRenderFail(enterCls) {
    const err = onbError() || { code: "unknown" };
    const code = ONB_BADGE[err.code] ? err.code : "unknown";
    const errKind = onbWebKind(err.kind || onb.data?.current || onb.launchKind);
    const engineName = errKind ? onbEngineName(errKind) : "";
    const engineVar = { engine: engineName || "Calico" };
    const isNotSignedIn = code === "auth" && err.reason === "not_signed_in";
    const authMeta = cliAuthMeta(errKind, err.login_cmd);
    const badgeText = isNotSignedIn
      ? tx("calico.onb.failBadge.authNotSignedIn", "底层引擎未登录")
      : tx(ONB_BADGE[code].key, ONB_BADGE[code].zh);
    const titleText = isNotSignedIn
      ? tx("calico.onb.failTitle.authNotSignedIn", "底层 {engine} CLI 尚未登录", { engine: authMeta.engine })
      : tx(ONB_TITLE[code].key, ONB_TITLE[code].zh, engineVar);
    const humanText = isNotSignedIn
      ? tx("calico.onb.failHuman.authNotSignedIn", "你已登录 Calico，但底层 {engine} CLI（{bin}）还未在终端登录。请先在本机终端运行 {cmd} 完成登录，再点击下方重试，或直接一键切到其他已就绪引擎。", { engine: authMeta.engine, bin: authMeta.bin, cmd: authMeta.cmd })
      : tx(ONB_HUMAN[code].key, ONB_HUMAN[code].zh, engineVar);
    const hint = (code === "auth" && err.login_cmd)
      ? { cmd: String(err.login_cmd) }
      : onbRetryHint(code, errKind);
    const hintChip = hint.cmd
      ? `<code class="tech-cmd">${esc(hint.cmd)}</code>`
      : `<code>${esc(hint.text || "")}</code>`;
    const altEngines = onbEngineRows().filter((e) => onbWebKind(e.kind) !== errKind);
    const altCtaIdle = esc(tx("calico.onb.altCta", "一键切换 →"));
    const altCtaBusy = esc(tx("calico.onb.altSwitching", "切换中…"));
    const altsHtml = altEngines.map((alt, i) => {
      const altKind = onbWebKind(alt.kind);
      const activeAlt = !!onb.launching && onb.launchAction === "alt" && onb.launchKind === altKind;
      const cta = activeAlt
        ? `<span class="btn-spin alt-cta-spin" aria-hidden="true"></span><span>${altCtaBusy}</span>`
        : `<span>${altCtaIdle}</span>`;
      return `
          <button type="button" class="alt-btn${i === 0 ? " is-primary-alt" : ""}${activeAlt ? " is-alt-active" : ""}" data-onb-switch-recover="${esc(alt.kind)}"${onb.launching ? " disabled" : ""}>
            <span class="alt-btn-left">
              <span class="dot sm online" aria-hidden="true"></span>
              <span class="alt-btn-txt">
                <span class="alt-btn-name">${esc(alt.label || onbEngineName(alt.kind))}</span>
                <span class="alt-btn-sub">${esc(tx("calico.onb.altReadySub", "{model} · 已就绪", { model: onbDefaultModelLabel(alt.kind) }))}</span>
              </span>
            </span>
            <span class="alt-btn-cta">${cta}</span>
          </button>`;
    }).join("");
    const retryLabel = !onb.launching
      ? (errKind ? tx("calico.onb.retry", "重试启动 {engine}", { engine: engineName || "Calico" }) : tx("calico.onb.retryDefault", "重试启动"))
      : onb.launchAction === "retry"
        ? tx("calico.onb.launchRetry", "正在重试启动…")
        : tx("calico.onb.launchStarting", "正在启动…");
    return `<div class="onb-shell${enterCls}" data-onb-phase="fail" data-onb-code="${esc(code)}">
      <div class="onb-surface">
        <div class="err-pill"><span class="dot sm err" aria-hidden="true"></span><span>${esc(badgeText)}</span></div>
        <div class="onb-head-left">
          <span class="onb-mark-wrap is-muted" aria-hidden="true">${ONB_MARK}</span>
          <div class="onb-head-copy">
            <h2 class="onb-title">${esc(titleText)}</h2>
            <p class="onb-sub">${esc(humanText)}</p>
          </div>
        </div>
        <details class="tech-details"${onb.diagOpen ? " open" : ""}>
          <summary>${esc(tx("calico.onb.techDetails", "查看技术细节"))}</summary>
          <div class="tech-body">
            <pre class="tech-pre">${esc(onbDiagnosticText())}</pre>
            <div class="tech-foot">
              <span class="tech-hint">${esc(tx("calico.onb.techHint", "建议处理："))}${hintChip}</span>
              <button type="button" class="cli-copy-btn${onb.copiedDiag ? " is-copied" : ""}" data-onb-copy-diag>${esc(tx("calico.onb.copyDiag", "复制诊断"))}</button>
            </div>
          </div>
        </details>
        ${altEngines.length ? `<div class="alt-section">
          <div class="alt-label">${esc(tx("calico.onb.altLabel", "本机还有其他已就绪引擎，可直接切换继续对话"))}</div>
          <div class="alt-grid">${altsHtml}
          </div>
        </div>` : ""}
        <div class="fail-actions">
          <button type="button" class="btn primary" data-onb-retry${onb.launching ? " disabled" : ""}>
            ${onb.launching ? `<span class="btn-spin" aria-hidden="true"></span>` : ""}<span>${esc(retryLabel)}</span>
          </button>
          <button type="button" class="btn ghost" data-onb-goto-pick${onb.launching ? " disabled" : ""}>${esc(tx("calico.onb.viewAll", "查看全部引擎"))}</button>
        </div>
      </div>
    </div>`;
  }

  function renderOnboardingItem() {
    onbEnsureBound();
    const phase = onbPhase();
    const enterCls = onb.renderedPhase !== phase ? " is-entering" : "";
    onb.renderedPhase = phase;
    if (phase === "ready") return onbRenderReady(enterCls);
    if (phase === "pick") return onbRenderPick(enterCls);
    if (phase === "none") return onbRenderNone(enterCls);
    if (phase === "fail") return onbRenderFail(enterCls);
    return onbRenderLoading(enterCls);
  }

  function onbOpenHeadPop() {
    const btn = chpBtnEl();
    try {
      if (btn && typeof btn.click === "function") { btn.click(); return; }
    } catch {}
    const pop = chpPopEl();
    try {
      if (pop && typeof pop.showPopover === "function") pop.showPopover();
    } catch {}
  }

  async function onbPickReadyModel(modelId) {
    if (!modelId || onb.readySavingModel || chpModelSaving !== null) return;
    if (modelId === onbReadyModel().modelId) return;
    onb.readySavingModel = modelId;
    try { renderSuper({ force: true }); } catch {}
    try {
      await chpPickModel(modelId);
    } finally {
      onb.readySavingModel = "";
      try { renderSuper({ force: true }); } catch {}
    }
  }

  function onbEnsureBound() {
    if (onb.bound) return;
    const box = $("#super-thread");
    if (!box || typeof box.addEventListener !== "function") return;
    onb.bound = true;
    box.addEventListener("click", (e) => { void onbThreadClick(e); });
    box.addEventListener("keydown", (e) => {
      const chip = e.target?.closest?.(".ready-models [data-onb-ready-model]");
      const chips = chip ? Array.from(chip.closest(".ready-models")?.querySelectorAll?.("[data-onb-ready-model]") || []) : [];
      const i = chips.indexOf(chip);
      if (i < 0 || chips.length < 2) return;
      const n = e.key === "ArrowRight" || e.key === "ArrowDown" ? (i + 1) % chips.length
        : e.key === "ArrowLeft" || e.key === "ArrowUp" ? (i - 1 + chips.length) % chips.length
        : e.key === "Home" ? 0 : e.key === "End" ? chips.length - 1 : -1;
      if (n < 0) return;
      e.preventDefault();
      chips[n].focus?.({ preventScroll: true });
    });
    box.addEventListener("toggle", (e) => {
      const d = e.target && e.target.closest ? e.target.closest("details.tech-details") : null;
      if (d) onb.diagOpen = !!d.open;
    }, true);
  }

  async function onbThreadClick(e) {
    let el = null;
    try {
      el = e.target && e.target.closest ? e.target.closest(
        "[data-onb-open-pop],[data-onb-ready-model],[data-onb-select],[data-onb-model],[data-onb-launch],[data-onb-quick-launch],"
        + "[data-onb-copy-cli],[data-onb-guide-cli],[data-onb-goto-pick],[data-onb-rescan],[data-onb-copy-diag],"
        + "[data-onb-switch-recover],[data-onb-retry]") : null;
    } catch { el = null; }
    if (!el || el.disabled) return;
    try {
      if (el.hasAttribute("data-onb-open-pop")) { onbOpenHeadPop(); return; }
      if (el.hasAttribute("data-onb-ready-model")) {
        void onbPickReadyModel(el.getAttribute("data-onb-ready-model") || "");
        return;
      }
      if (el.hasAttribute("data-onb-select")) {
        const kind = el.getAttribute("data-onb-select");
        if (!kind || onb.launching) return;
        onb.selectedKind = kind;
        onb.selectedModel = "";
        onb.phaseOverride = "";
        void ensureOnbModels(kind).then(() => { try { renderSuper({ force: true }); } catch {} });
        try { renderSuper({ force: true }); } catch {}
        return;
      }
      if (el.hasAttribute("data-onb-model")) {
        const raw = el.getAttribute("data-onb-model") || "";
        const ci = raw.indexOf(":");
        const kind = ci >= 0 ? raw.slice(0, ci) : raw;
        const model = ci >= 0 ? raw.slice(ci + 1) : "";
        if (!kind) return;
        onb.selectedKind = kind;
        onb.selectedModel = model;
        try { renderSuper({ force: true }); } catch {}
        return;
      }
      if (el.hasAttribute("data-onb-launch")) {
        void onbLaunchEngine(onb.selectedKind, onbPreferredModel(onb.selectedKind), { switched: false });
        return;
      }
      if (el.hasAttribute("data-onb-quick-launch")) {
        const kind = el.getAttribute("data-onb-quick-launch");
        void onbLaunchEngine(kind, onbPreferredModel(kind), { switched: false });
        return;
      }
      if (el.hasAttribute("data-onb-switch-recover")) {
        const kind = el.getAttribute("data-onb-switch-recover");
        void onbLaunchEngine(kind, onbPreferredModel(kind), { switched: true });
        return;
      }
      if (el.hasAttribute("data-onb-retry")) { void onbRetryLaunch(); return; }
      if (el.hasAttribute("data-onb-rescan")) { void onbRescan(); return; }
      if (el.hasAttribute("data-onb-guide-cli")) {
        const id = el.getAttribute("data-onb-guide-cli") || "";
        onb.guideCli = onb.guideCli === id ? "" : id;
        try { renderSuper({ force: true }); } catch {}
        return;
      }
      if (el.hasAttribute("data-onb-copy-cli")) {
        const id = el.getAttribute("data-onb-copy-cli");
        const cli = onbCliById(id);
        if (!cli || !cli.install_cmd) return;
        const ok = await copyText(cli.install_cmd);
        if (ok) {
          onb.copiedCli = id;
          toast(tx("calico.onb.toast.copyOk", "安装命令已复制"), "ok");
          clearTimeout(onb.copyTimer);
          onb.copyTimer = setTimeout(() => {
            onb.copiedCli = "";
            try { renderSuper({ force: true }); } catch {}
          }, 1500);
          try { renderSuper({ force: true }); } catch {}
        } else {
          toast(tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
        }
        return;
      }
      if (el.hasAttribute("data-onb-copy-diag")) {
        const ok = await copyText(onbDiagnosticText());
        if (ok) {
          onb.copiedDiag = true;
          toast(tx("calico.onb.toast.diagOk", "诊断信息已复制"), "ok");
          clearTimeout(onb.diagTimer);
          onb.diagTimer = setTimeout(() => {
            onb.copiedDiag = false;
            try { renderSuper({ force: true }); } catch {}
          }, 1500);
          try { renderSuper({ force: true }); } catch {}
        } else {
          toast(tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
        }
        return;
      }
      if (el.hasAttribute("data-onb-goto-pick")) {
        onb.phaseOverride = onbEngineRows().length ? "pick" : "none";
        try { renderSuper({ force: true }); } catch {}
        return;
      }
    } catch (err) {
      try { toast(err?.message || tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn"); } catch {}
    }
  }

  function onbWatchLaunch(kind, errSig0) {
    if (onb.launchTimer) { clearInterval(onb.launchTimer); onb.launchTimer = 0; }
    const startedAt = Date.now();
    onb.launchErrSig = errSig0 || "";
    onb.launchTimer = setInterval(() => {
      const err = onbError();
      const sig = err ? [err.code, err.kind || "", err.at || ""].join("~") : "";
      if (err && sig !== onb.launchErrSig) { onbLaunchSettled(); return; }
      const r = sup.router || {};
      const rk = onbWebKind(r.kind);
      const target = onbWebKind(kind);
      if ((r.alive || r.status === "starting" || r.status === "working") && (!target || !rk || rk === target)) {
        onbLaunchSettled();
        return;
      }
      if (Date.now() - startedAt > 90000) onbLaunchSettled();
    }, 1000);
  }
  function onbLaunchSettled() {
    if (onb.launchTimer) { clearInterval(onb.launchTimer); onb.launchTimer = 0; }
    onb.launching = false;
    onb.launchAction = "";
    try { renderSuper({ force: true }); } catch {}
  }

  async function onbLaunchEngine(kind, model, opts = {}) {
    const wk = onbWebKind(kind);
    if (onb.launching || !wk) return;
    onb.launching = true;
    onb.launchKind = wk;
    onb.launchAction = opts.launchAction || (opts.switched ? "alt" : "launch");
    onb.phaseOverride = "";
    const err0 = onbError();
    const errSig0 = err0 ? [err0.code, err0.kind || "", err0.at || ""].join("~") : "";
    try { renderSuper({ force: true }); } catch {}
    onbWatchLaunch(wk, errSig0);
    const engineName = onbEngineName(wk);
    toast(opts.switched
      ? tx("calico.onb.toast.switched", "已切换到 {engine}，正在启动…", { engine: engineName })
      : tx("calico.onb.toast.launchStarted", "正在用 {engine} 启动 Calico…", { engine: engineName }));
    try {
      await api("/api/super/router/engine", {
        method: "POST",
        body: { kind: wk, model: model || "", effort: "", confirm: true },
      });
    } catch (err) {
      onbLaunchSettled();
      toast(err?.message || tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
      return;
    }
    try { await loadOnboarding(true, true); } catch {}
    try { const snap = await api("/api/super"); applyLiveSuper(snap); } catch {}
    try { renderSuper({ force: true }); } catch {}
  }

  async function onbRetryLaunch() {
    if (onb.launching) return;
    const err = onbError();
    const kind = onbWebKind(err?.kind || onb.data?.current || onb.launchKind || onb.selectedKind);
    if (!kind) return;
    onb.launching = true;
    onb.launchKind = kind;
    onb.launchAction = "retry";
    onb.phaseOverride = "";
    const errSig0 = err ? [err.code, err.kind || "", err.at || ""].join("~") : "";
    try { renderSuper({ force: true }); } catch {}
    onbWatchLaunch(kind, errSig0);
    try {
      await api("/api/super/router/restart", { method: "POST", body: { resume: true } });
    } catch (err2) {
      onbLaunchSettled();
      toast(err2?.message || tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
      return;
    }
    try { await loadOnboarding(true, true); } catch {}
    try { const snap = await api("/api/super"); applyLiveSuper(snap); } catch {}
    try { renderSuper({ force: true }); } catch {}
  }

  async function onbRescan() {
    if (onb.scanning) return;
    onb.scanning = true;
    try { renderSuper({ force: true }); } catch {}
    try {
      const d = await api("/api/super/onboarding/detect", { method: "POST" });
      if (d && Array.isArray(d.clis)) {
        onb.data = d;
        onb.loadState = "ok";
        const kinds = (d.engines || []).map((e) => e.kind).filter(Boolean);
        if (!onb.selectedKind || !kinds.includes(onb.selectedKind)) {
          const cur = onbWebKind(d.current);
          onb.selectedKind = cur && kinds.includes(cur) ? cur : (kinds[0] || "");
        }
        onb.selectedModel = "";
        onb.modelsLoaded = {};
        await Promise.all(kinds.map((kind) => ensureOnbModels(kind)));
        const n = kinds.length;
        toast(n
          ? tx("calico.onb.toast.rescanDone", "检测完成：发现 {n} 个可用引擎", { n })
          : tx("calico.onb.toast.rescanNone", "仍未检测到可用的本机 CLI"));
      } else {
        toast(tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
      }
    } catch (err) {
      toast(err?.message || tx("calico.onb.toast.actionFailed", "操作失败，请稍后重试"), "attn");
    } finally {
      onb.scanning = false;
      try { renderSuper({ force: true }); } catch {}
    }
  }

  function applyOnbComposer(phase) {
    const form = $("#super-composer");
    const input = superInputEl();
    if (!form || !input) return;
    const send = (typeof $(".send", form) === "object" && $(".send", form)) || (form.querySelector ? form.querySelector(".send") : null);
    const gated = phase === "pick" || phase === "none" || phase === "fail";
    for (const b of form.querySelectorAll?.(".cite-mark") || []) b.disabled = gated;
    if (gated) {
      const ph = ONB_COMPOSER_PH[phase];
      input.disabled = true;
      if (input.dataset) input.dataset.onbGated = "1";
      input.placeholder = tx(ph.key, ph.zh);
      if (send) {
        send.disabled = true;
        if (send.dataset) send.dataset.onbGated = "1";
      }
      if (form.classList && form.classList.add) form.classList.add("is-onb-gated");
    } else if (input.dataset && input.dataset.onbGated === "1") {
      delete input.dataset.onbGated;
      input.disabled = false;
      input.placeholder = tx("calico.inputPlaceholder", "告诉 Calico 你要做什么…");
      if (send) {
        if (send.dataset) delete send.dataset.onbGated;
        send.disabled = false;
      }
      if (form.classList && form.classList.remove) form.classList.remove("is-onb-gated");
    } else if (form.classList && form.classList.remove) {
      form.classList.remove("is-onb-gated");
    }
  }

