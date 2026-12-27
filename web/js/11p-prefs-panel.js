  // ───────────────────────────── settings & appearance __S.view panel (lazy app-panels.js)
  let prefsSettingsSeq = 0;
  const PHRASE_PREVIEW_ROTATE_MS = 2500;
  const PHRASE_PREVIEW_FADE_MS = 160;
  let phrasePreviewTimer = 0;
  let phrasePreviewFadeTimer = 0;
  let phrasePreviewPaused = false;
  let phrasePreviewDeck = [];
  let phrasePreviewDeckKey = "";
  let phrasePreviewIdx = -1;
  let phraseCustomHideSeq = 0;
  function stopPhrasePreview() {
    if (phrasePreviewTimer) { clearTimeout(phrasePreviewTimer); phrasePreviewTimer = 0; }
    if (phrasePreviewFadeTimer) { clearTimeout(phrasePreviewFadeTimer); phrasePreviewFadeTimer = 0; }
  }
  function getPhrasePreviewTimer() { return phrasePreviewTimer; }
  function isPhrasePreviewVisible() {
    return __S.view === "prefs" && __S.prefsTab === "appearance" && !document.hidden;
  }
  function syncPhrasePreviewForVisibility() {
    if (isPhrasePreviewVisible() && !phrasePreviewPaused) schedulePhrasePreview();
    else stopPhrasePreview();
  }
  function phrasePreviewToggleIconHTML(paused) {
    return paused
      ? '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M5 3.5l7.5 4.5-7.5 4.5z" fill="currentColor" stroke="none"/></svg>'
      : '<svg viewBox="0 0 16 16" aria-hidden="true"><rect x="4" y="3.5" width="2.6" height="9" rx="0.8" fill="currentColor" stroke="none"/><rect x="9.4" y="3.5" width="2.6" height="9" rx="0.8" fill="currentColor" stroke="none"/></svg>';
  }
  function syncPhrasePreviewPauseBtn(canRotate) {
    const btn = $("#prefs-phrase-preview-pause");
    if (!btn) return;
    btn.hidden = !canRotate;
    const label = phrasePreviewPaused
      ? tx("prefs.phrasesPreviewPlay", "继续轮播预览")
      : tx("prefs.phrasesPreviewPause", "暂停轮播预览");
    btn.setAttribute?.("aria-label", label);
    btn.title = label;
    btn.innerHTML = phrasePreviewToggleIconHTML(phrasePreviewPaused);
  }
  function formatPhraseCustomMeta(raw) {
    const info = inspectCustomThinkingPhrases(raw);
    if (!info.items.length) {
      return {
        text: tx("prefs.phrasesCustomFallback", "0 / {max} 句 · 留空自动回退三花默认词库", { max: THINKING_PHRASE_MAX_LINES }),
        fallback: true,
        info,
      };
    }
    const parts = [tx("prefs.phrasesCustomCount", "{n} / {max} 句", { n: info.items.length, max: THINKING_PHRASE_MAX_LINES })];
    if (info.truncatedLines > 0) {
      parts.push(tx("prefs.phrasesCustomTrimNote", "单句上限 {maxChars} 字，超出已自动截断", { maxChars: THINKING_PHRASE_MAX_RUNES }));
    }
    if (info.droppedLines > 0) {
      parts.push(tx("prefs.phrasesCustomCapNote", "超出 {max} 句部分已忽略", { max: THINKING_PHRASE_MAX_LINES }));
    }
    return { text: parts.join(" · "), fallback: false, info };
  }
  function schedulePhrasePreview(delayMs = PHRASE_PREVIEW_ROTATE_MS) {
    if (!isPhrasePreviewVisible() || phrasePreviewPaused) {
      stopPhrasePreview();
      return;
    }
    const pool = resolveThinkingPhrasePool();
    if (!hasDistinctThinkingPhrases(pool.items)) {
      stopPhrasePreview();
      return;
    }
    if (phrasePreviewTimer) return;
    phrasePreviewTimer = setTimeout(() => {
      phrasePreviewTimer = 0;
      if (!isPhrasePreviewVisible() || phrasePreviewPaused) return;
      const curPool = resolveThinkingPhrasePool();
      if (!hasDistinctThinkingPhrases(curPool.items)) return;
      const key = superWorkingPoolSig(curPool);
      if (key !== phrasePreviewDeckKey) {
        phrasePreviewDeckKey = key;
        phrasePreviewDeck.length = 0;
        phrasePreviewIdx = -1;
      }
      const prevText = curPool.items[phrasePreviewIdx];
      let nextIdx = drawNextShuffledIdx(phrasePreviewDeck, phrasePreviewIdx, curPool.items.length);
      if (curPool.items[nextIdx] === prevText) {
        for (let tries = 0; tries < curPool.items.length; tries++) {
          const cand = drawNextShuffledIdx(phrasePreviewDeck, nextIdx, curPool.items.length);
          if (curPool.items[cand] !== prevText) { nextIdx = cand; break; }
        }
      }
      phrasePreviewIdx = nextIdx;
      const nextText = curPool.items[nextIdx] || tx("calico.banner.wk.0", "竖起耳朵琢磨…");
      const wrapEl = $("#prefs-phrase-preview-wrap");
      const textEl = $("#prefs-phrase-preview-t");
      if (!textEl) return;
      if (!wrapEl || prefersReducedMotion()) {
        wrapEl?.classList?.remove("is-swap-out");
        textEl.textContent = nextText;
        schedulePhrasePreview();
        return;
      }
      if (phrasePreviewFadeTimer) { clearTimeout(phrasePreviewFadeTimer); phrasePreviewFadeTimer = 0; }
      wrapEl.classList?.add("is-swap-out");
      phrasePreviewFadeTimer = setTimeout(() => {
        phrasePreviewFadeTimer = 0;
        wrapEl.classList?.remove("is-swap-out");
        if (!isPhrasePreviewVisible()) return;
        textEl.textContent = nextText;
        schedulePhrasePreview();
      }, PHRASE_PREVIEW_FADE_MS);
    }, delayMs);
  }
  function syncPhrasePreviewNow(opts = {}) {
    stopPhrasePreview();
    const pool = resolveThinkingPhrasePool();
    const key = superWorkingPoolSig(pool);
    if (opts.reset || key !== phrasePreviewDeckKey || phrasePreviewIdx < 0 || phrasePreviewIdx >= pool.items.length) {
      phrasePreviewDeckKey = key;
      phrasePreviewDeck.length = 0;
      phrasePreviewIdx = drawNextShuffledIdx(phrasePreviewDeck, -1, pool.items.length);
    }
    const text = pool.items[phrasePreviewIdx] || tx("calico.banner.wk.0", "竖起耳朵琢磨…");
    const wrapEl = $("#prefs-phrase-preview-wrap");
    const textEl = $("#prefs-phrase-preview-t");
    if (wrapEl) wrapEl.classList?.remove("is-swap-out");
    if (textEl) textEl.textContent = text;
    syncPhrasePreviewPauseBtn(hasDistinctThinkingPhrases(pool.items));
    schedulePhrasePreview();
  }
  function setPhraseCustomBoxOpen(box, open, opts = {}) {
    if (!box) return;
    const seq = ++phraseCustomHideSeq;
    if (open) {
      box.removeAttribute?.("data-closing");
      box.hidden = false;
      return;
    }
    if (box.hidden && !box.hasAttribute?.("data-closing")) return;
    if (opts.immediate || prefersReducedMotion() || document.hidden || canTransitionDisplay() || typeof box.getAnimations !== "function") {
      box.removeAttribute?.("data-closing");
      box.hidden = true;
      return;
    }
    box.setAttribute("data-closing", "");
    const anims = box.getAnimations();
    if (!anims.length) {
      box.removeAttribute("data-closing");
      box.hidden = true;
      return;
    }
    Promise.race([
      Promise.allSettled(anims.map((a) => a.finished)),
      new Promise((r) => setTimeout(r, 260)),
    ]).then(() => {
      if (seq !== phraseCustomHideSeq) return;
      if (box.hasAttribute?.("data-closing")) {
        box.removeAttribute("data-closing");
        box.hidden = true;
      }
    });
  }
  function syncPhraseCustomMetaUI(raw = prefs.phraseCustom()) {
    const cntEl = $("#prefs-phrase-count");
    if (!cntEl) return;
    const meta = formatPhraseCustomMeta(raw);
    cntEl.textContent = meta.text;
    cntEl.classList?.toggle("is-fallback", meta.fallback);
  }
  function syncPhrasePickerUI(opts = {}) {
    const body = $("#prefs-body");
    if (!body) return false;
    const pickEl = body.querySelector?.('.phrase-pick[data-pref="phrasePack"]');
    const radios = pickEl && typeof pickEl.querySelectorAll === "function"
      ? [...pickEl.querySelectorAll('button[role="radio"]')]
      : [];
    if (!radios.length) return false;
    const pack = prefs.phrasePack();
    const customRaw = prefs.phraseCustom();
    for (const btn of radios) {
      const on = btn.dataset?.v === pack;
      btn.classList?.toggle("on", on);
      btn.setAttribute?.("aria-checked", on ? "true" : "false");
      btn.tabIndex = on ? 0 : -1;
    }
    const box = $("#prefs-phrase-custom-box");
    setPhraseCustomBoxOpen(box, pack === "custom", { immediate: !!opts.immediate });
    const ta = $("#prefs-phrase-custom");
    if (ta && !opts.preserveTextarea && ta.value !== customRaw) ta.value = customRaw;
    syncPhraseCustomMetaUI(customRaw);
    syncPhrasePreviewNow({ reset: true });
    if (body._prefsSig) body._prefsSig = computePrefsSig();
    return true;
  }
  function selectThinkingPhrasePack(nextPack, opts = {}) {
    const v = normalizeThinkingPhrasePack(nextPack);
    store.set("phrasePack", v);
    resetSuperWorkingPhraseDeck();
    if (__S.superWorkingTurnActive && __S.view === "calico") renderSuper({ immediate: true });
    if (!syncPhrasePickerUI({ immediate: !!opts.immediate })) {
      renderPrefs();
    }
    if (opts.focusRadio) {
      $(`.phrase-pick[data-pref="phrasePack"] button[data-v="${CSS.escape(v)}"]`, $("#prefs-body"))?.focus();
    }
    void syncUIPrefsPatch({ phrase_pack: v }, { silent: true });
  }
  function setPrefsTab(t) {
    const next = normalizePrefsTab(t);
    if (__S.prefsTab === next && $("#prefs-body")?._prefsRendered) {
      syncPrefsTabsUI(next);
      return;
    }
    __S.prefsTab = next;
    store.set("prefsTab", __S.prefsTab);
    if (location.hash.startsWith("#/prefs?")) replaceHash("#/prefs");
    syncPrefsTabsUI(__S.prefsTab);
    const body = $("#prefs-body");
    if (body && body.scrollTop) {
      markProgrammaticScroll();
      body.scrollTop = 0;
    }
    if (!body?._prefsRendered) renderPrefs();
    else syncPhrasePreviewForVisibility();
    if ((__S.prefsTab === "calico" || __S.prefsTab === "notify") && !autoCache.settings?.data) {
      openPrefs();
    }
  }
  function openPrefs(restore = null) {
    __S.prefsTab = normalizePrefsTab(__S.prefsTab);
    syncPrefsTabsUI(__S.prefsTab);
    renderPrefs(restore);
    const seq = ++prefsSettingsSeq;
    const warm = autoCache.settings?.data;
    const body = $("#prefs-body");
    if (!pluginCatalogByMachine.has("")) {
      loadAgentPlugins("", false).then(() => {
        if (__S.view === "prefs" && autoCache.settings?.data) patchSettingsPluginsInPlace($("#prefs-body"), autoCache.settings.data);
      }).catch(() => {});
    }
    if (!__S.uiPrefsSynced) loadUIPrefs();
    fetchSettingsCached().then((r) => {
      if (seq !== prefsSettingsSeq || __S.view !== "prefs" || !r?.settings) return;
      if (!__S.uiPrefsSynced && (Object.prototype.hasOwnProperty.call(r.settings, "delegate_decision_enabled") || Object.prototype.hasOwnProperty.call(r.settings, "delegate_decision_label"))) {
        applyDelegateDecisionPref({
          ...(Object.prototype.hasOwnProperty.call(r.settings, "delegate_decision_enabled") ? { enabled: r.settings.delegate_decision_enabled !== false } : {}),
          ...(Object.prototype.hasOwnProperty.call(r.settings, "delegate_decision_label") ? { label: r.settings.delegate_decision_label || "" } : {}),
        }, { persist: true, rerender: false });
      }
      const wm = r.settings.worker_machine || "";
      if (wm && !pluginCatalogByMachine.has(wm)) {
        loadAgentPlugins(wm, false).then(() => {
          if (__S.view === "prefs" && autoCache.settings?.data) patchSettingsPluginsInPlace($("#prefs-body"), autoCache.settings.data);
        }).catch(() => {});
      }
      const nextSig = computeSettingsSig(r);
      if (!warm || body?._prefsSettingsSig !== nextSig) {
        renderPrefs();
      }
    }).catch(() => {});
  }

  function computePrefsSig() {
    const env = notifyEnvState();
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    const devOn = prefs.devMode();
    const langPref = prefs.lang();
    const setData = autoCache?.settings?.data || null;
    const setSig = setData ? computeSettingsSig(setData) : "";
    const machines = (__S.state.machines || [{ id: "", name: tx("common.localMachine", "本机"), local: true, online: __S.state.ok }]);
    const machSig = machines.map((m) => `${m.id}:${m.alias || m.name}:${m.online ? 1 : 0}`).join(",");
    return [
      curLang(), __S.prefsTab, langPref, prefs.theme(), prefs.coat(), prefs.font(), prefs.text(), prefs.phrasePack(), prefs.phraseCustom(), __S.mode, prefs.sendKey(), prefs.fold(), prefs.thinking(), devOn ? 1 : 0,
      `del:${delegateDecisionPrefSig()}`,
      `dbar:${composerDispatchBarEnabled() ? 1 : 0}`,
      env.active ? 1 : 0, env.supported ? 1 : 0, env.warn ? 1 : 0, env.text, mac ? 1 : 0,
      `id:${identityProfile.rev}:${identityProfile.loaded ? 1 : 0}`,
      `set:${setSig}`, `m:${machSig}`, `pn:1`, `pe:0`,
    ].join("|");
  }
  function renderPrefs(restore = null) {
    const body = $("#prefs-body");
    if (!body) return;
    __S.prefsTab = normalizePrefsTab(__S.prefsTab);
    syncPrefsTabsUI(__S.prefsTab);
    const env = notifyEnvState();
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    const devOn = prefs.devMode();
    const langPref = prefs.lang();
    const setData = autoCache?.settings?.data || null;
    const setSig = setData ? computeSettingsSig(setData) : "";
    const machines = (__S.state.machines || [{ id: "", name: tx("common.localMachine", "本机"), local: true, online: __S.state.ok }]);
    const sig = computePrefsSig();
    if (body._prefsSig === sig && body._prefsRendered) {
      if (restore) restoreSimpleScroll(body, restore);
      syncPhrasePreviewForVisibility();
      return;
    }
    body._prefsSig = sig;
    body._prefsSettingsSig = setSig;
    body._prefsRendered = true;
    const seg = (key, cur, opts) => `<div class="seg" data-pref="${key}">${opts.map(([v, label]) =>
      `<button type="button" data-v="${v}" class="${v === cur ? "on" : ""}">${label}</button>`).join("")}</div>`;
    const langSeg = (cur) => `<div class="seg" role="radiogroup" aria-label="${esc(tx("prefs.lang", "语言"))}" data-pref="lang">${[
      ["auto", esc(tx("prefs.langAuto", "自动"))],
      ["zh", '<span lang="zh-CN">简体中文</span>'],
      ["en", '<span lang="en">English</span>'],
    ].map(([v, label]) =>
      `<button type="button" role="radio" aria-checked="${v === cur}" tabindex="${v === cur ? "0" : "-1"}" data-v="${v}" class="${v === cur ? "on" : ""}">${label}</button>`).join("")}</div>`;
    const coatPick = (cur) => `<div class="coat-pick" role="radiogroup" aria-label="${esc(tx("prefs.coat", "毛色主题"))}" data-pref="coat"><div class="coat-grid">${COATS.map((c) => {
      const on = c.id === cur;
      return `<button type="button" class="coat-opt${on ? " on" : ""}" role="radio" aria-checked="${on}" tabindex="${on ? "0" : "-1"}" data-v="${c.id}"><span class="coat-dot coat-${c.id}" aria-hidden="true"></span><span class="coat-meta"><span class="coat-name"><span>${esc(tx("prefs.coat." + c.id, c.name))}</span>${c.isDefault ? `<span class="coat-def">${esc(tx("prefs.coat.default", "默认"))}</span>` : ""}</span><span class="coat-tone">${esc(tx("prefs.coat." + c.id + ".tone", c.tone))}</span></span><svg class="coat-chk" viewBox="0 0 20 20" aria-hidden="true"><path d="M4.5 10.5l3.5 3.5 7.5-8"/></svg></button>`;
    }).join("")}</div></div>`;
    const fontSeg = (cur) => `<div class="seg font-seg" role="radiogroup" aria-labelledby="pref-font-label" aria-describedby="pref-font-sub" data-pref="font">${FONTS.map(([v, label]) => {
      const on = v === cur;
      return `<button type="button" role="radio" aria-checked="${on}" tabindex="${on ? "0" : "-1"}" data-v="${v}" class="font-opt font-opt-${v}${on ? " on" : ""}">${esc(tx("prefs.font." + v, label))}</button>`;
    }).join("")}</div>`;
    const phrasePackVal = prefs.phrasePack();
    const phraseCustomVal = prefs.phraseCustom();
    const phraseMeta = formatPhraseCustomMeta(phraseCustomVal);
    const phraseInitPool = resolveThinkingPhrasePool(phrasePackVal, phraseCustomVal);
    const phraseInitKey = superWorkingPoolSig(phraseInitPool);
    if (phraseInitKey !== phrasePreviewDeckKey || phrasePreviewIdx < 0 || phrasePreviewIdx >= phraseInitPool.items.length) {
      phrasePreviewDeckKey = phraseInitKey;
      phrasePreviewDeck.length = 0;
      phrasePreviewIdx = drawNextShuffledIdx(phrasePreviewDeck, -1, phraseInitPool.items.length);
    }
    const phraseInitText = phraseInitPool.items[phrasePreviewIdx] || tx("calico.banner.wk.0", "竖起耳朵琢磨…");
    const canPhrasePreviewRotate = hasDistinctThinkingPhrases(phraseInitPool.items);
    const phraseToggleLabel = phrasePreviewPaused
      ? tx("prefs.phrasesPreviewPlay", "继续轮播预览")
      : tx("prefs.phrasesPreviewPause", "暂停轮播预览");
    const phrasePick = (cur) => `<div class="phrase-pick" role="radiogroup" aria-labelledby="pref-phrases-label" aria-describedby="pref-phrases-sub" data-pref="phrasePack"><div class="phrase-grid">${THINKING_PHRASE_PACKS.map((p) => {
      const on = p.id === cur;
      return `<button type="button" class="phrase-opt${on ? " on" : ""}" role="radio" aria-checked="${on}" tabindex="${on ? "0" : "-1"}" data-v="${p.id}"><span class="phrase-meta"><span class="phrase-name"><span>${esc(tx("prefs.phrases." + p.id, p.name))}</span>${p.isDefault ? `<span class="phrase-def">${esc(tx("prefs.phrases.default", "默认"))}</span>` : ""}</span><span class="phrase-desc">${esc(tx("prefs.phrases." + p.id + ".desc", p.desc))}</span></span><svg class="phrase-chk" viewBox="0 0 20 20" aria-hidden="true"><path d="M4.5 10.5l3.5 3.5 7.5-8"/></svg></button>`;
    }).join("")}</div></div>`;
    const phraseRowHtml = `<div class="pref pref-phrases"><div class="pl"><b id="pref-phrases-label">${esc(tx("prefs.phrases", "思考文案风格"))}</b><small id="pref-phrases-sub">${esc(tx("prefs.phrasesSub", "切换 Calico 思考时的轮播风格，或按行写下自己的文案"))}</small></div>${phrasePick(phrasePackVal)}<div class="phrase-preview" id="prefs-phrase-preview" aria-label="${esc(tx("prefs.phrasesPreviewAria", "思考文案实时预览"))}"><span class="avatar phrase-preview-av" aria-hidden="true">${calicoAvatarImgHTML()}</span><span class="phrase-preview-wrap" id="prefs-phrase-preview-wrap"><span class="phrase-preview-t" id="prefs-phrase-preview-t">${esc(phraseInitText)}</span></span><button type="button" class="phrase-preview-pause" id="prefs-phrase-preview-pause" data-phrase-act="toggle-preview" aria-label="${esc(phraseToggleLabel)}" title="${esc(phraseToggleLabel)}"${canPhrasePreviewRotate ? "" : " hidden"}>${phrasePreviewToggleIconHTML(phrasePreviewPaused)}</button></div><div class="phrase-custom-box" id="prefs-phrase-custom-box"${phrasePackVal === "custom" ? "" : " hidden"}><label class="visually-hidden" for="prefs-phrase-custom">${esc(tx("prefs.phrasesCustomLabel", "自定义思考文案"))}</label><textarea id="prefs-phrase-custom" class="phrase-custom-input" rows="4" spellcheck="false" placeholder="${esc(tx("prefs.phrasesCustomPlaceholder", "每行输入一句，留空则自动回退三花默认词库\n例如：\n收到，正在全速推演…\n翻翻上下文找找线索…"))}">${esc(phraseCustomVal)}</textarea><div class="phrase-custom-foot"><span class="phrase-custom-cnt${phraseMeta.fallback ? " is-fallback" : ""}" id="prefs-phrase-count">${esc(phraseMeta.text)}</span><button type="button" class="phrase-fill-btn" data-phrase-act="fill-example">${esc(tx("prefs.phrasesCustomFill", "填入示例"))}</button></div></div></div>`;
    const sw = (key, on, disabled = false) => `<button type="button" class="switch" role="switch" aria-checked="${on}" data-pref="${key}"${disabled ? " disabled" : ""}></button>`;
    const row = (title, sub, ctl, warn = false) => `<div class="pref"><div class="pl"><b>${title}</b>${sub ? `<small${warn ? ' class="pref-hint-warn"' : ""}>${sub}</small>` : ""}</div>${ctl}</div>`;
    const notifyCtl = env.active
      ? `<div class="pref-ctls"><button type="button" class="btn small ghost pref-test-btn" data-act="test-notify">${esc(tx("prefs.testBtn", "测试"))}</button>${sw("notify", true)}</div>`
      : sw("notify", false, !env.supported);
    const s = setData?.settings || null;
    const calicoPanelHtml = setData
      ? settingsCalicoHTML(setData)
      : `<div class="card set-sec"><p class="panel-intro">${esc(tx("common.loading", "读取中…"))}</p></div>`;
    const notifyLevelVal = s?.notify_level === "normal" ? "normal" : "quiet";
    const notifyChanParts = [];
    if (s?.notify_lark) notifyChanParts.push("lark-cli");
    if (s?.notify_webhook) notifyChanParts.push("Webhook");
    const notifyChanSummary = notifyChanParts.length
      ? tx("prefs.notifyChanActive", "已启用：{list}", { list: notifyChanParts.join(" · ") })
      : tx("prefs.notifyChanNone", "暂未配置外部推送渠道，可在「自动化 → 接入」添加飞书或 Webhook");
    const notifyPanelHtml = `<div class="prefs">
      <div class="card"><div class="card-h">${esc(tx("prefs.notify", "通知"))}</div>
        ${row(esc(tx("prefs.browserNotify", "浏览器通知")), esc(env.text), notifyCtl, env.warn)}
        ${row(esc(tx("set.notifyWhenLabel", "什么时候推送")), esc(tx("set.notifyWhenHelp", "你正开着 Calico 的网页时不推")),
          `<select id="prefs-notify-level" class="prefs-sel" aria-label="${esc(tx("set.notifyWhenLabel", "什么时候推送"))}">
            <option value="quiet"${notifyLevelVal === "quiet" ? " selected" : ""}>${esc(tx("set.notifyQuiet", "只在需要你时"))}</option>
            <option value="normal"${notifyLevelVal === "normal" ? " selected" : ""}>${esc(tx("set.notifyNormal", "也推送 Calico 的回复"))}</option>
          </select>`)}
      </div>
      <div class="card"><div class="card-h">${esc(tx("prefs.channelsTitle", "外部推送与移动端"))}</div>
        ${row(esc(tx("prefs.channelsLabel", "飞书 / Webhook 通知渠道")), esc(notifyChanSummary),
          `<button type="button" class="btn small" data-go-tab="integrations" data-go-adv="1">${esc(tx("prefs.manageChannels", "前往配置"))}</button>`)}
        ${row(esc(tx("nudge.sheetTitle", "在手机上接着看")), esc(tx("nudge.sheetSub", "合上电脑后，随时用手机查看进展或拍板确认。")),
          `<button type="button" class="btn small" data-act="open-mobile-connect">${esc(tx("prefs.pairPhone", "手机扫码配对"))}</button>`)}
      </div>
    </div>`;
    // #t17083 restrained personalization card: nickname + cropped avatar.
    const idName = identityProfile.assistant_name || "";
    const idMax = identityProfile.max_name_runes || 32;
    const identityCardHtml = `<div class="card" id="prefs-identity-card">
      <div class="card-h">${esc(tx("prefs.identity", "个性化"))}</div>
      <p class="id-card-sub">${esc(tx("identity.cardSub", "昵称与头像会出现在主聊天和思考状态中，留空使用默认值"))}</p>
      <div class="id-card">
        <div class="id-avatar-col">
          <div class="id-av-preview" id="id-av-preview">${identityPreviewImgHTML()}</div>
          <input type="file" id="id-avatar-file" accept="image/png,image/jpeg,image/webp" hidden>
          <button type="button" class="btn small" id="id-upload-btn" data-identity-act="upload">${esc(tx("identity.upload", "上传头像"))}</button>
          <button type="button" class="btn small ghost" data-identity-act="restore">${esc(tx("identity.restoreDefault", "恢复默认头像"))}</button>
          <div class="id-field-err" id="id-avatar-err" role="alert"></div>
        </div>
        <div class="id-name-col">
          <label class="id-name-label" for="id-name-input">${esc(tx("identity.nameLabel", "昵称"))}</label>
          <div class="id-name-row">
            <input type="text" id="id-name-input" class="id-name-input" maxlength="64" autocomplete="off"
              placeholder="${esc(tx("identity.namePlaceholder", "Calico"))}" value="${esc(idName)}">
            <span class="id-char-cnt" id="id-name-cnt">${runeCount(idName)}/${idMax}</span>
          </div>
          <small class="id-name-hint">${esc(tx("identity.nameHint", "留空使用默认名 Calico，最多 {max} 个字符", { max: idMax }))}</small>
          <div class="id-field-err" id="id-name-err" role="alert"></div>
          <button type="button" class="btn small primary" data-identity-act="save-name">${esc(tx("identity.saveName", "保存昵称"))}</button>
          <small class="id-avatar-hint">${esc(tx("identity.avatarHint", "选择图片后自动居中裁剪为 128×128；仅接受 PNG / JPEG / WebP，服务端解码后不超过 64KB"))}</small>
        </div>
      </div>
    </div>`;
    const onlineCnt = machines.filter((m) => (m.local ? __S.state.ok : m.online)).length;
    const devSummary = machines.length > 1
      ? tx("side.machinesOnline", "{online}/{total} 台电脑在线", { online: onlineCnt, total: machines.length })
      : (onlineCnt > 0 ? tx("side.localOnline", "本机在线") : tx("side.herdrUnavailable", "herdr 不可用"));
    const delEnabled = delegateDecisionEnabled();
    const delCustom = delegateDecisionCustomLabel();
    const delDefault = delegateDecisionDefaultLabel();
    const delPlaceholder = tx("prefs.delegateLabelPlaceholder", "{def}（如：从第一性原理出发）", { def: delDefault });
    const delLabelRowHtml = delEnabled ? `<div class="pref pref-delegate-label"><div class="pl"><label for="prefs-delegate-label"><b>${esc(tx("prefs.delegateLabel", "委托键文案"))}</b></label><small>${esc(tx("prefs.delegateLabelSub", "留空自动回退默认「{def}」，跨设备同步，最多 {max} 字", { def: delDefault, max: DELEGATE_DECISION_MAX_RUNES }))}</small></div><div class="prefs-delegate-ctl"><div class="prefs-delegate-row"><input type="text" id="prefs-delegate-label" class="prefs-delegate-input" maxlength="48" autocomplete="off" placeholder="${esc(delPlaceholder)}" value="${esc(delCustom)}"><span class="prefs-delegate-cnt" id="prefs-delegate-cnt">${runeCount(delCustom)}/${DELEGATE_DECISION_MAX_RUNES}</span><button type="button" class="btn small primary prefs-delegate-save" data-delegate-act="save-label">${esc(tx("prefs.delegateLabelSave", "保存"))}</button></div><div class="prefs-delegate-err" id="prefs-delegate-err" role="alert"></div></div></div>` : "";
    const dispatchBarOn = composerDispatchBarEnabled();
    const appearancePanelHtml = `<div class="prefs">
      ${identityCardHtml}
      <div class="card"><div class="card-h">${esc(tx("prefs.appearance", "外观"))}</div>
        ${row(esc(tx("prefs.lang", "语言")), esc(tx("prefs.langSub", "自动时跟随系统语言，切换后立即生效")), langSeg(langPref))}
        ${row(esc(tx("prefs.theme", "主题")), esc(tx("prefs.themeSub", "跟随系统时，设备切到深色模式这里也跟着变")), seg("theme", prefs.theme(), [["system", `<span class="theme-swatch system"></span>${esc(tx("prefs.themeSystem", "跟随系统"))}`], ["light", `<span class="theme-swatch light"></span>${esc(tx("prefs.themeLight", "浅色"))}`], ["dark", `<span class="theme-swatch dark"></span>${esc(tx("prefs.themeDark", "深色"))}`]]))}
        <div class="pref pref-coat"><div class="pl"><b>${esc(tx("prefs.coat", "毛色主题"))}</b><small>${esc(tx("prefs.coatSub", "微调纸底、气泡、边框与点缀色，浅色与深色模式自动配套"))}</small></div>${coatPick(prefs.coat())}</div>
        <div class="pref pref-font"><div class="pl"><b id="pref-font-label">${esc(tx("prefs.font", "阅读字体"))}</b><small id="pref-font-sub">${esc(tx("prefs.fontSub", "切换界面与正文阅读字体，代码块与终端始终保持等宽"))}</small></div>${fontSeg(prefs.font())}</div>
        ${row(esc(tx("prefs.text", "对话文字")), "", seg("text", prefs.text(), [["small", esc(tx("prefs.textSmall", "小"))], ["normal", esc(tx("prefs.textNormal", "标准"))], ["large", esc(tx("prefs.textLarge", "大"))]]))}
        ${phraseRowHtml}
      </div>
      <div class="card"><div class="card-h">${esc(tx("prefs.chat", "对话"))}</div>
        ${row(esc(tx("prefs.sendKey", "发送消息")), esc(tx("prefs.sendKeySub", "另一种按法用来换行；Shift+Enter 总是换行")), seg("sendKey", prefs.sendKey(), [["enter", "Enter"], ["mod", mac ? "⌘ Enter" : "Ctrl Enter"]]))}
        ${row(esc(tx("prefs.fold", "折叠连续的工具步骤")), esc(tx("prefs.foldSub", "两段文字之间的步骤收成一行，点开看每一步")), sw("fold", prefs.fold()))}
        ${row(esc(tx("prefs.thinking", "显示思考过程")), esc(tx("prefs.thinkingSub", "在步骤里列出模型的思考；关掉时只在思考那会儿提示一下")), sw("thinking", prefs.thinking()))}
        ${row(esc(tx("prefs.delegateDecision", "决策条委托键")), esc(tx("prefs.delegateDecisionSub", "在多选项决策条末尾显示 1 个快捷委托键，一键把决定权交回 Calico")), `<button type="button" class="switch" role="switch" aria-checked="${delEnabled}" data-delegate-pref="enabled" aria-label="${esc(tx("prefs.delegateDecision", "决策条委托键"))}"></button>`)}
        ${delLabelRowHtml}
        ${row(esc(tx("prefs.composerDispatchBar", "输入框临时派活栏")), esc(tx("prefs.composerDispatchBarSub", "在输入框底部显示可折叠的临时派活覆盖胶囊与当前派活模型额度，跨设备同步（默认关闭）")), `<button type="button" class="switch" role="switch" aria-checked="${dispatchBarOn}" data-dispatch-bar-pref="enabled" aria-label="${esc(tx("prefs.composerDispatchBar", "输入框临时派活栏"))}"></button>`)}
      </div>
      <div class="card"><div class="card-h">${esc(tx("dev.title", "设备"))}</div>
        ${row(esc(tx("side.devicesConn", "设备与连接")), esc(devSummary), `<a class="btn small" href="#/devices">${esc(tx("prefs.manageDevices", "管理设备与配对"))}</a>`)}
      </div>
      <div class="card"><div class="card-h">${esc(tx("prefs.dev", "开发者"))}</div>
        ${row(esc(tx("prefs.devMode", "开发者模式")), esc(tx("prefs.devModeSub", "在工作会话中显示底层终端屏幕与原始日志视图")), sw("devMode", devOn))}
        ${devOn ? row(esc(tx("prefs.defaultView", "打开 agent 时默认视图")), esc(tx("prefs.defaultViewSub", "对话：从会话记录整理的消息；屏幕：终端原样；日志：自动换行的滚动输出")), seg("defaultView", __S.mode, [["chat", esc(tx("worker.modeChat", "对话"))], ["screen", esc(tx("worker.modeScreen", "屏幕"))], ["log", esc(tx("worker.modeLog", "日志"))]])) : ""}
      </div>
      <div class="card"><div class="card-h">${esc(tx("prefs.auth", "登录状态"))}</div>
        ${row(esc(tx("prefs.logout", "退出登录")), esc(tx("prefs.logoutSub", "清除当前浏览器的登录凭证，下次需要重新配对或输入访问令牌")), `<button type="button" class="btn small danger-ghost" data-act="logout">${esc(tx("prefs.logout", "退出登录"))}</button>`)}
      </div>
    </div>`;
    stopPhrasePreview();
    body.innerHTML = `
      <div class="prefs-panel" data-prefs-panel="calico"${__S.prefsTab === "calico" ? "" : " hidden"}>${calicoPanelHtml}</div>
      <div class="prefs-panel" data-prefs-panel="notify"${__S.prefsTab === "notify" ? "" : " hidden"}>${notifyPanelHtml}</div>
      <div class="prefs-panel" data-prefs-panel="appearance"${__S.prefsTab === "appearance" ? "" : " hidden"}>${appearancePanelHtml}</div>`;
    if (setData) {
      const form = $("#prefs-settings-form");
      if (form) bindSettings(form);
    }
    if (restore) restoreSimpleScroll(body, restore);
    syncPhrasePreviewForVisibility();
  }
  $("#prefs-body")?.addEventListener("submit", (e) => {
    if (e.target?.id === "prefs-settings-form") {
      e.preventDefault();
      e.target._autoSave?.flush();
    }
  });
  $("#prefs-body")?.addEventListener("change", async (e) => {
    if (e.target?.id === "prefs-notify-level") {
      const nextLevel = e.target.value === "normal" ? "normal" : "quiet";
      try {
        const res = await patchHubSettings({ notify_level: nextLevel });
        cacheSettingsData(res, true);
        toast(tx("common.saved", "已保存"));
      } catch (err) {
        toast(err.message, "attn");
      }
    }
  });
  $("#prefs-body")?.addEventListener("click", async (e) => {
    const goTabBtn = e.target.closest("button[data-go-tab]");
    if (goTabBtn) {
      __S.autoTab = normalizeAutoTab(goTabBtn.dataset.goTab);
      store.set("autoTab", __S.autoTab);
      location.hash = "#/auto";
      if (goTabBtn.dataset.goAdv) {
        const openAdvFold = (tries) => {
          const d = $("#int-adv-fold");
          if (d) {
            d.open = true;
            loadLarkStatus("#int-adv-lark-who", "integrations", false);
          } else if (tries < 25) {
            setTimeout(() => openAdvFold(tries + 1), 100);
          }
        };
        setTimeout(() => openAdvFold(0), 60);
      }
      return;
    }
    const memBtn = e.target.closest('button[data-act="mem-export"], button[data-act="mem-import"]');
    if (memBtn) {
      if (memBtn.dataset.act === "mem-export") exportMemoryZipUI(memBtn);
      else if (memBtn.dataset.act === "mem-import" && memImportFile) {
        memImportFile.value = ""; memImportFile.click();
      }
      return;
    }
    const phraseAct = e.target.closest?.("button[data-phrase-act]");
    if (phraseAct && !phraseAct.disabled) {
      const act = phraseAct.dataset.phraseAct;
      if (act === "toggle-preview") {
        phrasePreviewPaused = !phrasePreviewPaused;
        const pool = resolveThinkingPhrasePool();
        syncPhrasePreviewPauseBtn(hasDistinctThinkingPhrases(pool.items));
        if (phrasePreviewPaused) stopPhrasePreview();
        else schedulePhrasePreview();
      } else if (act === "fill-example") {
        const example = tx("prefs.phrasesCustomExample", "收到，正在全速推演…\n翻翻上下文找找线索…\n先验证几个关键假设…\n把细节再核对一遍…\n正在压缩成一句人话…\n马上给出最终结论…");
        store.set("phraseCustom", example);
        resetSuperWorkingPhraseDeck();
        if (__S.superWorkingTurnActive && __S.view === "calico") renderSuper({ immediate: true });
        const ta = $("#prefs-phrase-custom");
        if (ta) {
          ta.value = example;
          ta.focus?.();
        }
        syncPhraseCustomMetaUI(example);
        syncPhrasePreviewNow({ reset: true });
        if (__S.phraseCustomSyncTimer) { clearTimeout(__S.phraseCustomSyncTimer); __S.phraseCustomSyncTimer = 0; }
        __S.phraseCustomPendingVal = null;
        void syncUIPrefsPatch({ phrase_custom: example }, { silent: true });
      }
      return;
    }
    const phraseBtn = e.target.closest?.('.phrase-pick[data-pref="phrasePack"] button');
    if (phraseBtn && !phraseBtn.disabled) {
      selectThinkingPhrasePack(phraseBtn.dataset.v);
      return;
    }
    const link = e.target.closest("a[data-auto-tab]");
    if (link) __S.autoTab = link.dataset.autoTab;
    const b = e.target.closest(".seg[data-pref] button, .coat-pick[data-pref] button, button.switch[data-pref]");
    if (!b || b.disabled) return;
    if (b.classList.contains("switch")) {
      const key = b.dataset.pref, on = b.getAttribute("aria-checked") !== "true";
      if (key === "notify" && on) {
        const env = notifyEnvState();
        if (!env.supported) { toast(env.text, "attn"); renderPrefs(); return; }
        if (env.permission === "denied") {
          toast(tx("notify.denied", "已被浏览器拦截，请在地址栏左侧站点设置中重新开启"), "attn");
          renderPrefs();
          return;
        }
        if (env.permission !== "granted") {
          let p = "denied";
          try { p = await Notification.requestPermission(); } catch { p = "denied"; }
          if (p !== "granted") {
            toast(p === "denied" ? tx("notify.denied", "已被浏览器拦截，请在地址栏左侧站点设置中重新开启") : tx("notify.notAllowed", "浏览器没有允许通知"), "attn");
            renderPrefs();
            return;
          }
        }
      }
      store.set(key, on);
      if (key === "devMode") syncDevModeUI();
    } else {
      const key = b.closest("[data-pref]").dataset.pref, v = b.dataset.v;
      if (key === "coat") {
        selectCoatPref(v);
        return;
      }
      if (key === "lang") {
        if (window.CalicoI18n) window.CalicoI18n.setLang(v);
        else store.set("lang", v);
      } else if (key === "defaultView") {
        store.set(key, v);
        setMode(v);
      } else {
        store.set(key, v);
      }
      if (key === "theme") {
        applyLook();
        if (syncCoatPickerUI(true)) return;
      } else if (key === "font" || key === "text") {
        applyLook();
      }
      if (key === "sendKey") syncThreadComposerHint();
    }
    renderPrefs();
  });

  let delegateLabelSaving = false;
  let delegateLabelLastReq = null;
  async function saveDelegateDecisionEnabled(nextEnabled) {
    const on = !!nextEnabled;
    applyDelegateDecisionPref({ enabled: on }, { persist: true, rerender: true });
    renderPrefs();
    try {
      await syncUIPrefsPatch({ delegate_decision_enabled: on }, { throwOnError: true });
      toast(tx("common.saved", "已保存"));
    } catch (err) {
      toast(err?.status ? (err.message || tx("common.saveFailed", "保存失败")) : tx("prefs.delegateSavedLocal", "已在当前设备生效（网络恢复后可再次保存同步全端）"), "attn");
    }
  }
  async function saveDelegateDecisionLabel(rawVal, opts = {}) {
    const v = validateDelegateDecisionLabel(rawVal);
    const errEl = $("#prefs-delegate-err");
    if (!v.ok) {
      if (errEl) errEl.textContent = tx("prefs.delegateLabelTooLong", "文案最多 {max} 个字符", { max: DELEGATE_DECISION_MAX_RUNES });
      return false;
    }
    if (errEl) errEl.textContent = "";
    const cur = delegateDecisionCustomLabel();
    if (!opts.explicit && v.value === cur) return true;
    if (delegateLabelSaving && delegateLabelLastReq === v.value) return true;
    delegateLabelSaving = true;
    delegateLabelLastReq = v.value;
    const input = $("#prefs-delegate-label");
    if (input && input.value !== v.value) input.value = v.value;
    const cnt = $("#prefs-delegate-cnt");
    if (cnt) {
      cnt.textContent = `${v.runes}/${DELEGATE_DECISION_MAX_RUNES}`;
      cnt.classList.remove("is-over");
    }
    applyDelegateDecisionPref({ enabled: delegateDecisionEnabled(), label: v.value }, { persist: true, rerender: true });
    try {
      await syncUIPrefsPatch({ delegate_decision_label: v.value }, { throwOnError: true });
      toast(v.value ? tx("common.saved", "已保存") : tx("prefs.delegateLabelResetToast", "已恢复默认委托文案"));
      return true;
    } catch (err) {
      if (err?.status === 400) {
        if (errEl) errEl.textContent = tx("prefs.delegateLabelTooLong", "文案最多 {max} 个字符", { max: DELEGATE_DECISION_MAX_RUNES });
        return false;
      }
      toast(tx("prefs.delegateSavedLocal", "已在当前设备生效（网络恢复后可再次保存同步全端）"), "attn");
      return false;
    } finally {
      delegateLabelSaving = false;
      delegateLabelLastReq = null;
    }
  }
  async function saveComposerDispatchBarEnabled(nextEnabled) {
    const on = !!nextEnabled;
    applyComposerDispatchBarPref(on, { persist: true, rerender: false });
    if (!syncDispatchBarSwitchUI()) renderPrefs();
    try {
      await syncUIPrefsPatch({ composer_dispatch_bar_enabled: on }, { throwOnError: true });
      toast(tx("common.saved", "已保存"));
    } catch (err) {
      toast(err?.status ? (err.message || tx("common.saveFailed", "保存失败")) : tx("prefs.delegateSavedLocal", "已在当前设备生效（网络恢复后可再次保存同步全端）"), "attn");
    }
  }
  $("#prefs-body")?.addEventListener("click", (e) => {
    const swDispatchBar = e.target.closest?.('button.switch[data-dispatch-bar-pref="enabled"]');
    if (swDispatchBar && !swDispatchBar.disabled) {
      const next = swDispatchBar.getAttribute("aria-checked") !== "true";
      void saveComposerDispatchBarEnabled(next);
      return;
    }
    const swDel = e.target.closest?.('button.switch[data-delegate-pref="enabled"]');
    if (swDel && !swDel.disabled) {
      const next = swDel.getAttribute("aria-checked") !== "true";
      void saveDelegateDecisionEnabled(next);
      return;
    }
    const saveDel = e.target.closest?.('button[data-delegate-act="save-label"]');
    if (saveDel && !saveDel.disabled) {
      const inp = $("#prefs-delegate-label");
      void saveDelegateDecisionLabel(inp?.value || "", { explicit: true });
    }
  });
  $("#prefs-body")?.addEventListener("input", (e) => {
    const input = e.target;
    if (!input) return;
    if (input.id === "prefs-phrase-custom") {
      const val = normalizeThinkingPhraseRaw(input.value);
      if (input.value !== val) input.value = val;
      store.set("phraseCustom", val);
      resetSuperWorkingPhraseDeck();
      if (__S.superWorkingTurnActive && __S.view === "calico") renderSuper({ immediate: true });
      syncPhraseCustomMetaUI(val);
      syncPhrasePreviewNow({ reset: true });
      schedulePhraseCustomHubSync(val);
      return;
    }
    if (input.id !== "prefs-delegate-label") return;
    const v = validateDelegateDecisionLabel(input.value);
    const cnt = $("#prefs-delegate-cnt");
    if (cnt) {
      cnt.textContent = `${v.runes}/${DELEGATE_DECISION_MAX_RUNES}`;
      cnt.classList.toggle("is-over", !v.ok);
    }
    const errEl = $("#prefs-delegate-err");
    if (errEl && v.ok) errEl.textContent = "";
  });
  $("#prefs-body")?.addEventListener("keydown", (e) => {
    if (e.target?.id !== "prefs-delegate-label") return;
    if (e.key === "Enter" && !e.isComposing) {
      e.preventDefault();
      void saveDelegateDecisionLabel(e.target.value, { explicit: true });
    }
  });
  $("#prefs-body")?.addEventListener("change", (e) => {
    if (e.target?.id === "prefs-phrase-custom") {
      flushPhraseCustomHubSync();
      return;
    }
    if (e.target?.id !== "prefs-delegate-label") return;
    const v = validateDelegateDecisionLabel(e.target.value);
    if (v.ok && v.value !== delegateDecisionCustomLabel()) {
      void saveDelegateDecisionLabel(e.target.value, { explicit: false });
    }
  });
  $("#prefs-body")?.addEventListener("focusout", (e) => {
    if (e.target?.id === "prefs-phrase-custom") {
      flushPhraseCustomHubSync();
    }
  });

  // ── #t17083 identity card: nickname save / avatar crop-upload / reset ──
  $("#prefs-body")?.addEventListener("click", async (e) => {
    const actEl = e.target.closest?.("[data-identity-act]");
    if (!actEl || !$("#prefs-identity-card")) return;
    const act = actEl.dataset.identityAct;
    const nameErr = $("#id-name-err");
    const avErr = $("#id-avatar-err");
    if (nameErr) nameErr.textContent = "";
    if (avErr) avErr.textContent = "";
    if (act === "upload") {
      $("#id-avatar-file")?.click();
      return;
    }
    if (act === "restore") {
      actEl.disabled = true;
      try {
        await saveIdentityPatch({ reset: true });
        toast(tx("identity.resetToast", "已恢复默认昵称与头像"));
      } catch (err) {
        if (avErr) avErr.textContent = identityErrorText(err);
      } finally {
        actEl.disabled = false;
      }
      return;
    }
    if (act === "save-name") {
      const input = $("#id-name-input");
      const name = (input?.value || "").trim();
      const max = identityProfile.max_name_runes || 32;
      if (runeCount(name) > max) {
        if (nameErr) nameErr.textContent = tx("identity.errNameTooLong", "昵称最多 {max} 个字符", { max });
        return;
      }
      actEl.disabled = true;
      try {
        await saveIdentityPatch({ assistant_name: name });
        toast(tx("identity.nameSavedToast", "昵称已保存"));
      } catch (err) {
        if (nameErr) nameErr.textContent = identityErrorText(err);
      } finally {
        actEl.disabled = false;
      }
    }
  });
  $("#prefs-body")?.addEventListener("change", async (e) => {
    const fi = e.target;
    if (!fi || fi.id !== "id-avatar-file") return;
    const file = fi.files && fi.files[0];
    fi.value = ""; // allow re-selecting the same file
    if (!file) return;
    const avErr = $("#id-avatar-err");
    if (avErr) avErr.textContent = "";
    const btn = $("#id-upload-btn");
    if (btn) { btn.disabled = true; btn.textContent = tx("identity.uploading", "处理中…"); }
    try {
      const dataUrl = await processAvatarFile(file);
      const prev = $("#id-av-preview");
      if (prev) {
        prev.innerHTML = `<img src="${esc(dataUrl)}" alt="${esc(tx("identity.avatarPreviewAlt", "当前 Calico 头像预览"))}" class="av-bitmap">`;
      }
      await saveIdentityPatch({ assistant_avatar: dataUrl });
      toast(tx("identity.avatarSavedToast", "头像已保存"));
    } catch (err) {
      if (avErr) avErr.textContent = identityErrorText(err);
      const prev = $("#id-av-preview");
      if (prev) prev.innerHTML = identityPreviewImgHTML();
    } finally {
      const b = $("#id-upload-btn");
      if (b) { b.disabled = false; b.textContent = tx("identity.upload", "上传头像"); }
    }
  });
  $("#prefs-body")?.addEventListener("input", (e) => {
    const input = e.target;
    if (!input || input.id !== "id-name-input") return;
    const cnt = $("#id-name-cnt");
    const n = runeCount(input.value);
    const max = identityProfile.max_name_runes || 32;
    if (cnt) {
      cnt.textContent = `${n}/${max}`;
      cnt.classList.toggle("is-over", n > max);
    }
    const nameErr = $("#id-name-err");
    if (nameErr && n <= max) nameErr.textContent = "";
  });

  $("#prefs-body")?.addEventListener("keydown", (e) => {
    const group = e.target.closest('.coat-pick[role="radiogroup"], .phrase-pick[role="radiogroup"], .seg[data-pref="lang"][role="radiogroup"], .seg[data-pref="font"][role="radiogroup"]');
    if (!group) return;
    const opts = [...group.querySelectorAll('button[role="radio"]')];
    const idx = opts.indexOf(e.target.closest('button[role="radio"]'));
    if (idx < 0 || !opts.length) return;
    let next = -1;
    if (e.key === "ArrowRight" || e.key === "ArrowDown") next = (idx + 1) % opts.length;
    else if (e.key === "ArrowLeft" || e.key === "ArrowUp") next = (idx - 1 + opts.length) % opts.length;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = opts.length - 1;
    if (next < 0) return;
    e.preventDefault();
    const prefKey = group.dataset.pref;
    const v = opts[next].dataset.v;
    if (prefKey === "lang") {
      if (window.CalicoI18n) window.CalicoI18n.setLang(v);
      else store.set("lang", v);
      renderPrefs();
      $(`.seg[data-pref="lang"] button[data-v="${CSS.escape(v)}"]`, $("#prefs-body"))?.focus();
    } else if (prefKey === "coat") {
      selectCoatPref(v, { focusRadio: true });
    } else if (prefKey === "font") {
      store.set("font", v);
      applyLook();
      renderPrefs();
      $(`.seg[data-pref="font"] button[data-v="${CSS.escape(v)}"]`, $("#prefs-body"))?.focus();
    } else if (prefKey === "phrasePack") {
      selectThinkingPhrasePack(v, { focusRadio: true });
    }
  });
