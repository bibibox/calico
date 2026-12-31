  // ───────────────────────────── preferences (per device, in localStorage)
  // IDs are the persisted/wire values; the first three keep their legacy IDs
  // (border-calico = 三花猫, shiba = 橘猫, husky = 银渐层).
  const COATS = [
    { id: "border-calico", name: "三花猫", tone: "纯白墨黑 · 无彩石墨", isDefault: true, bgLight: "#ffffff", bgDark: "#111113" },
    { id: "shiba", name: "橘猫", tone: "暖米纸 · 赤陶焦糖", isDefault: false, bgLight: "#faf4e8", bgDark: "#1c1713" },
    { id: "husky", name: "银渐层", tone: "冷雾银白 · 冰岩蓝灰", isDefault: false, bgLight: "#f4f7fa", bgDark: "#11161d" },
    { id: "russian-blue", name: "俄蓝", tone: "青雾银灰 · 松烟青", isDefault: false, bgLight: "#f3f6f6", bgDark: "#111616" },
    { id: "ragdoll", name: "布偶", tone: "柔白奶雾 · 海豹紫灰", isDefault: false, bgLight: "#f8f7fb", bgDark: "#14131b" },
    { id: "black-cat", name: "黑猫", tone: "极简浓墨 · 琥珀金", isDefault: false, bgLight: "#f7f7f8", bgDark: "#0d0d0f" },
  ];
  const COAT_BY_ID = new Map(COATS.map((c) => [c.id, c]));
  const FONTS = [
    ["sans", "默认"],
    ["serif", "衬线"],
    ["mono", "等宽"],
  ];
  const VALID_FONTS = new Set(FONTS.map(([v]) => v));
  const prefs = {
    lang: () => (window.CalicoI18n ? window.CalicoI18n.getPref() : store.get("lang", "auto")),
    theme: () => store.get("theme", "system"),
    coat: () => {
      const v = store.get("coat", "border-calico");
      return COAT_BY_ID.has(v) ? v : "border-calico";
    },
    font: () => {
      const v = store.get("font", "sans");
      return VALID_FONTS.has(v) ? v : "sans";
    },
    text: () => store.get("text", "normal"),
    phrasePack: () => getThinkingPhrasePackPref(),
    phraseCustom: () => getThinkingPhraseCustomPref(),
    sendKey: () => store.get("sendKey", "enter"),
    notify: () => store.get("notify", true),
    fold: () => store.get("fold", true),
    thinking: () => store.get("thinking", false),
    devMode: () => !!store.get("devMode", false),
    delegateDecisionEnabled: () => delegateDecisionEnabled(),
    delegateDecisionLabel: () => delegateDecisionCustomLabel(),
    composerDispatchBarEnabled: () => composerDispatchBarEnabled(),
  };
  const darkMQ = matchMedia("(prefers-color-scheme: dark)");
  function makeThemeColorMeta(content, media = "", kind = "") {
    const m = document.createElement("meta");
    m.setAttribute?.("name", "theme-color");
    m.name = "theme-color";
    m.setAttribute?.("content", content);
    m.content = content;
    if (media) {
      m.setAttribute?.("media", media);
      m.media = media;
    }
    if (kind) {
      if (m.dataset) m.dataset.themeColor = kind;
      m.setAttribute?.("data-theme-color", kind);
    }
    return m;
  }
  // A send button's tooltip, by the key that sends. Composers bind before prefs above is set, so it asks the store.
  function sendTitle() {
    return store.get("sendKey", "enter") === "mod" ? tx("common.sendMod", "发送 (⌘/Ctrl + Enter)") : tx("common.sendEnter", "发送 (Enter)");
  }
  // The same while a message would wait for the round to end (12j).
  function queueSendTitle() {
    const mod = store.get("sendKey", "enter") === "mod", keys = mod ? "⌘/Ctrl + Enter" : "Enter";
    return actsOf(find(current)).insert ? tx("queue.sendTitle", "排队 ({keys}) · 插入本轮 ({insert})，或按住", { keys, insert: mod ? "⌘/Ctrl + Shift + Enter" : "⌘/Ctrl + Enter" })
      : tx("queue.sendOnly", "排队 ({keys})", { keys });
  }
  function syncThemeColor(t, dark, coatId = prefs.coat()) {
    const coat = COAT_BY_ID.get(coatId) || COATS[0];
    const lightBg = coat.bgLight, darkBg = coat.bgDark;
    const color = dark ? darkBg : lightBg;
    const scheme = t === "light" || t === "dark" ? t : "light dark";
    const root = document.documentElement;
    if (root?.style) {
      root.style.colorScheme = scheme;
      root.style.backgroundColor = color;
    }
    if (document.body?.style) {
      document.body.style.backgroundColor = color;
    }
    const metas = $$('meta[name="theme-color"]');
    const head = document.head || metas[0]?.parentNode || null;
    if (!head?.appendChild || !document.createElement) return color;
    // iOS standalone PWA caches in-place <meta name="theme-color"> mutations;
    // remove old nodes and append fresh one(s) so WebKit resamples the status bar.
    for (const m of metas) m.remove ? m.remove() : m.parentNode?.removeChild?.(m);
    if (t === "system") {
      head.appendChild(makeThemeColorMeta(lightBg, "(prefers-color-scheme: light)", "light"));
      head.appendChild(makeThemeColorMeta(darkBg, "(prefers-color-scheme: dark)", "dark"));
    } else {
      head.appendChild(makeThemeColorMeta(color));
    }
    return color;
  }
  let lookReady = 0, themeRAF = 0, themeParkedSc = null;
  var _themeSwitchParkFn = null;
  var _themeSwitchUnparkFn = null;
  function applyLook() {
    const root = document.documentElement, sw = "is-theme-switching";
    const t = prefs.theme(), c = prefs.coat(), f = prefs.font(), x = prefs.text();
    const freeze = lookReady && root.classList?.add;
    if (freeze) {
      if (themeRAF) cancelAnimationFrame(themeRAF);
      if (typeof _themeSwitchParkFn === "function") {
        const sc = _themeSwitchParkFn();
        if (sc) themeParkedSc = sc;
      }
      root.classList.add(sw);
    }
    if (t === "system") delete root.dataset.theme; else root.dataset.theme = t;
    if (c === "border-calico") delete root.dataset.coat; else root.dataset.coat = c;
    if (f === "sans") delete root.dataset.font; else root.dataset.font = f;
    delete root.dataset.accent;
    if (x === "normal") delete root.dataset.text; else root.dataset.text = x;
    const scheme = t === "light" || t === "dark" ? t : "light dark";
    const cs = $('meta[name="color-scheme"]');
    if (cs) {
      cs.content = scheme;
      cs.setAttribute?.("content", scheme);
    }
    const dark = t === "dark" || (t === "system" && darkMQ.matches);
    syncThemeColor(t, dark, c);
    if (freeze) {
      void root.offsetHeight;
      const done = () => {
        themeRAF = 0;
        root.classList.remove(sw);
        if (themeParkedSc && typeof _themeSwitchUnparkFn === "function") {
          const sc = themeParkedSc;
          themeParkedSc = null;
          _themeSwitchUnparkFn(sc);
        }
      };
      if (typeof requestAnimationFrame === "function") themeRAF = requestAnimationFrame(() => { themeRAF = requestAnimationFrame(done); });
      else done();
    }
    lookReady = 1;
    dispatchEvent(new Event("calico:theme"));
  }
  darkMQ.addEventListener("change", applyLook);
  addEventListener("storage", (ev) => {
    if (!ev.key || ev.key === "calico.theme" || ev.key === "calico.coat" || ev.key === "calico.font" || ev.key === "calico.text") {
      applyLook();
      if (view === "prefs") renderPrefs();
    }
    if (!ev.key || ev.key === "calico.phrasePack" || ev.key === "calico.phraseCustom") {
      resetSuperWorkingPhraseDeck();
      if (superWorkingTurnActive && view === "calico") renderSuper({ immediate: true });
      if (view === "prefs") {
        const body = $("#prefs-body");
        if (document.activeElement?.id === "prefs-phrase-custom" && body?.querySelectorAll?.('.phrase-pick[data-pref="phrasePack"] button[role="radio"]')?.length) {
          syncPhrasePickerUI({ preserveTextarea: true, immediate: true });
        } else {
          renderPrefs();
        }
      }
    }
    if (!ev.key || ev.key === "calico.devMode") {
      syncDevModeUI();
      if (view === "prefs") renderPrefs();
    }
    if (!ev.key || ev.key === "calico.delegateDecisionEnabled" || ev.key === "calico.delegateDecisionLabel") {
      applyDelegateDecisionPref({
        enabled: store.get("delegateDecisionEnabled", true) !== false,
        label: store.get("delegateDecisionLabel", ""),
      }, { persist: false, rerender: true });
    }
    if (!ev.key || ev.key === "calico.composerDispatchBarEnabled") {
      applyComposerDispatchBarPref(store.get("composerDispatchBarEnabled", false) === true, { persist: false, rerender: true });
    }
  });
  var uiPrefsSynced = false;
  var uiPrefsUpdatedAt = 0;
  var uiPrefsMigrated = false;
  var uiPrefsMigrating = false;
  var uiPrefsFieldSeq = Object.create(null);
  var uiPrefsDirtyFields = new Set();
  var uiPrefsLoadPromise = null;
  var phraseCustomSyncTimer = 0;
  var phraseCustomPendingVal = null;
  const PHRASE_CUSTOM_SYNC_DEBOUNCE_MS = 480;
  function normalizeCoatPref(raw) {
    return typeof raw === "string" && COAT_BY_ID.has(raw) ? raw : "border-calico";
  }
  function resetUIPrefsSyncState() {
    uiPrefsSynced = false;
    uiPrefsUpdatedAt = 0;
    uiPrefsMigrated = false;
    uiPrefsMigrating = false;
    uiPrefsFieldSeq = Object.create(null);
    uiPrefsDirtyFields.clear();
    uiPrefsLoadPromise = null;
    if (phraseCustomSyncTimer) { clearTimeout(phraseCustomSyncTimer); phraseCustomSyncTimer = 0; }
    phraseCustomPendingVal = null;
  }
  function syncCoatPickerUI(isTheme = false) {
    const body = $("#prefs-body");
    const btns = body?.querySelector?.(isTheme ? '.seg[data-pref="theme"]' : '.coat-pick[data-pref="coat"]')?.querySelectorAll?.(isTheme ? "button[data-v]" : 'button[role="radio"]');
    if (!btns?.length) return false;
    const cur = isTheme ? prefs.theme() : prefs.coat();
    for (const btn of btns) {
      const on = btn.dataset.v === cur;
      btn.classList.toggle("on", on);
      if (!isTheme) {
        btn.setAttribute("aria-checked", on ? "true" : "false");
        btn.tabIndex = on ? 0 : -1;
      }
    }
    if (body._prefsSig) body._prefsSig = computePrefsSig();
    return true;
  }
  function syncDispatchBarSwitchUI() {
    const body = $("#prefs-body");
    if (!body) return false;
    const swEl = body.querySelector?.('button.switch[data-dispatch-bar-pref="enabled"]');
    if (!swEl) return false;
    swEl.setAttribute?.("aria-checked", composerDispatchBarEnabled() ? "true" : "false");
    if (body._prefsSig) body._prefsSig = computePrefsSig();
    return true;
  }
  function buildLegacyUIPrefsMigrationPatch(srv) {
    const patch = {};
    const localCoat = prefs.coat();
    const srvCoat = normalizeCoatPref(srv.coat);
    if (localCoat !== "border-calico" && srvCoat === "border-calico") {
      patch.coat = localCoat;
    }
    const localPack = prefs.phrasePack();
    const srvPack = normalizeThinkingPhrasePack(srv.phrase_pack);
    if (localPack !== "calico" && srvPack === "calico") {
      patch.phrase_pack = localPack;
    }
    const localCustom = normalizeThinkingPhraseRaw(prefs.phraseCustom());
    const srvCustom = normalizeThinkingPhraseRaw(srv.phrase_custom || "");
    if (parseCustomThinkingPhrases(localCustom).length > 0 && !srvCustom) {
      patch.phrase_custom = localCustom;
    }
    const localDelEnabled = store.get("delegateDecisionEnabled", true) !== false;
    const srvDelEnabled = srv.delegate_decision_enabled !== false;
    if (localDelEnabled === false && srvDelEnabled === true) {
      patch.delegate_decision_enabled = false;
    }
    const localDelLabel = sanitizeDelegateDecisionLabel(store.get("delegateDecisionLabel", ""));
    const srvDelLabel = sanitizeDelegateDecisionLabel(srv.delegate_decision_label || "");
    if (localDelLabel && !srvDelLabel) {
      patch.delegate_decision_label = localDelLabel;
    }
    const localDispatchBar = store.get("composerDispatchBarEnabled", false) === true;
    const srvDispatchBar = srv.composer_dispatch_bar_enabled === true;
    if (localDispatchBar === true && srvDispatchBar === false) {
      patch.composer_dispatch_bar_enabled = true;
    }
    return patch;
  }
  function applyUIPrefsFromHub(raw, opts = {}) {
    if (!raw || typeof raw !== "object" || opts.hydrating) return false;
    const hasOwn = (k) => Object.prototype.hasOwnProperty.call(raw, k);
    const hasAnyKnown = hasOwn("coat") || hasOwn("phrase_pack") || hasOwn("phrase_custom")
      || hasOwn("delegate_decision_enabled") || hasOwn("delegate_decision_label")
      || hasOwn("composer_dispatch_bar_enabled") || hasOwn("updated_at");
    if (!hasAnyKnown) return false;

    const srvUpdatedAt = typeof raw.updated_at === "number" && Number.isFinite(raw.updated_at) ? raw.updated_at : 0;
    const stale = srvUpdatedAt > 0 && srvUpdatedAt < uiPrefsUpdatedAt;
    if (stale && !opts.fromSave) return false;
    uiPrefsSynced = true;

    let skipMigrationKeys = null;
    if (!opts.fromSave && srvUpdatedAt === 0 && !uiPrefsMigrated && !uiPrefsMigrating) {
      const migPatch = buildLegacyUIPrefsMigrationPatch(raw);
      const migKeys = Object.keys(migPatch);
      uiPrefsMigrated = true;
      if (migKeys.length > 0) {
        uiPrefsMigrating = true;
        skipMigrationKeys = new Set(migKeys);
        void syncUIPrefsPatch(migPatch, { silent: true, isMigration: true });
      }
    }
    if (srvUpdatedAt > uiPrefsUpdatedAt) uiPrefsUpdatedAt = srvUpdatedAt;

    const hasOwnSeq = (obj, k) => Object.prototype.hasOwnProperty.call(obj, k);
    const canApplyField = (field) => {
      if (skipMigrationKeys && skipMigrationKeys.has(field)) return false;
      if (opts.fromSave && opts.seqByField && hasOwnSeq(opts.seqByField, field)) {
        return opts.seqByField[field] === uiPrefsFieldSeq[field];
      }
      return !stale && !uiPrefsDirtyFields.has(field);
    };

    let coatChanged = false;
    if (hasOwn("coat") && typeof raw.coat === "string" && canApplyField("coat")) {
      const nextCoat = normalizeCoatPref(raw.coat);
      const prevCoat = prefs.coat();
      store.set("coat", nextCoat);
      if (nextCoat !== prevCoat) {
        coatChanged = true;
        applyLook();
      }
    }

    let phraseChanged = false;
    const focusedCustom = document.activeElement?.id === "prefs-phrase-custom";
    if (hasOwn("phrase_pack") && typeof raw.phrase_pack === "string" && canApplyField("phrase_pack")) {
      const nextPack = normalizeThinkingPhrasePack(raw.phrase_pack);
      const prevPack = prefs.phrasePack();
      store.set("phrasePack", nextPack);
      if (nextPack !== prevPack) phraseChanged = true;
    }
    if (hasOwn("phrase_custom") && typeof raw.phrase_custom === "string" && canApplyField("phrase_custom")) {
      const nextCustom = normalizeThinkingPhraseRaw(raw.phrase_custom);
      const prevCustom = prefs.phraseCustom();
      if (!(opts.fromSave && focusedCustom)) {
        store.set("phraseCustom", nextCustom);
        if (nextCustom !== prevCustom) phraseChanged = true;
      }
    }
    if (phraseChanged) {
      resetSuperWorkingPhraseDeck();
      if (!opts.deferSuperRender && superWorkingTurnActive && view === "calico") {
        renderSuper({ immediate: true });
      }
    }

    let delChanged = false;
    const hasDelEn = hasOwn("delegate_decision_enabled") && typeof raw.delegate_decision_enabled === "boolean" && canApplyField("delegate_decision_enabled");
    const hasDelLbl = hasOwn("delegate_decision_label") && typeof raw.delegate_decision_label === "string" && canApplyField("delegate_decision_label");
    if (hasDelEn || hasDelLbl) {
      const delPatch = {};
      if (hasDelEn) delPatch.enabled = raw.delegate_decision_enabled !== false;
      if (hasDelLbl) delPatch.label = raw.delegate_decision_label;
      delChanged = applyDelegateDecisionPref(delPatch, { persist: true, rerender: !opts.deferSuperRender });
    }

    let dispatchBarChanged = false;
    if (hasOwn("composer_dispatch_bar_enabled") && typeof raw.composer_dispatch_bar_enabled === "boolean" && canApplyField("composer_dispatch_bar_enabled")) {
      dispatchBarChanged = applyComposerDispatchBarPref(raw.composer_dispatch_bar_enabled === true, { persist: true, rerender: false });
    }

    if (view === "prefs" && (coatChanged || phraseChanged || delChanged || dispatchBarChanged)) {
      const focusedDel = document.activeElement?.id === "prefs-delegate-label";
      const needDelRender = delChanged && opts.deferSuperRender && !focusedDel;
      if (needDelRender && !focusedCustom) {
        const body = $("#prefs-body");
        if (body) body._prefsSig = "";
        renderPrefs();
      } else {
        let needFullRender = false;
        if (coatChanged && !syncCoatPickerUI()) needFullRender = true;
        if (phraseChanged && !syncPhrasePickerUI({ preserveTextarea: focusedCustom, immediate: true })) needFullRender = true;
        if (dispatchBarChanged && !syncDispatchBarSwitchUI()) needFullRender = true;
        if (needFullRender && !focusedCustom && !focusedDel) renderPrefs();
      }
    }
    return coatChanged || phraseChanged || delChanged || dispatchBarChanged;
  }
  async function loadUIPrefs(force = false) {
    if (uiPrefsLoadPromise && !force) return uiPrefsLoadPromise;
    uiPrefsLoadPromise = (async () => {
      try {
        const v = await api("/api/ui-prefs");
        applyUIPrefsFromHub(v, { fromSSE: false });
        return v;
      } catch {
        // Offline, static fallback, or older Hub: keep localStorage seamless.
        return null;
      } finally {
        uiPrefsLoadPromise = null;
      }
    })();
    return uiPrefsLoadPromise;
  }
  async function syncUIPrefsPatch(patch, opts = {}) {
    if (!patch || typeof patch !== "object") return null;
    const keys = Object.keys(patch);
    if (!keys.length) return null;
    const seqByField = Object.create(null);
    for (const k of keys) {
      const nextSeq = (uiPrefsFieldSeq[k] || 0) + 1;
      uiPrefsFieldSeq[k] = nextSeq;
      seqByField[k] = nextSeq;
      uiPrefsDirtyFields.add(k);
    }
    try {
      const res = await patchHubSettings(patch);
      applyUIPrefsFromHub(res?.ui_prefs, { fromSave: true, seqByField });
      return res?.ui_prefs;
    } catch (err) {
      if (opts.throwOnError) throw err;
      return null;
    } finally {
      for (const k of keys) {
        if (uiPrefsFieldSeq[k] === seqByField[k]) uiPrefsDirtyFields.delete(k);
      }
      if (opts.isMigration) uiPrefsMigrating = false;
    }
  }
  function schedulePhraseCustomHubSync(val) {
    phraseCustomPendingVal = val;
    uiPrefsFieldSeq.phrase_custom = (uiPrefsFieldSeq.phrase_custom || 0) + 1;
    uiPrefsDirtyFields.add("phrase_custom");
    if (phraseCustomSyncTimer) clearTimeout(phraseCustomSyncTimer);
    phraseCustomSyncTimer = setTimeout(() => {
      phraseCustomSyncTimer = 0;
      flushPhraseCustomHubSync();
    }, PHRASE_CUSTOM_SYNC_DEBOUNCE_MS);
  }
  function flushPhraseCustomHubSync() {
    if (phraseCustomSyncTimer) { clearTimeout(phraseCustomSyncTimer); phraseCustomSyncTimer = 0; }
    if (phraseCustomPendingVal === null) return;
    const val = phraseCustomPendingVal;
    phraseCustomPendingVal = null;
    void syncUIPrefsPatch({ phrase_custom: val }, { silent: true });
  }
  function selectCoatPref(nextCoat, opts = {}) {
    const v = normalizeCoatPref(nextCoat);
    store.set("coat", v);
    applyLook();
    if (!syncCoatPickerUI()) {
      renderPrefs();
    }
    if (opts.focusRadio) {
      $(`.coat-pick[data-pref="coat"] button[data-v="${CSS.escape(v)}"]`, $("#prefs-body"))?.focus();
    }
    void syncUIPrefsPatch({ coat: v }, { silent: true });
  }
  applyLook();

  function parsePrefsHashTab(h) {
    const s = String(h || "");
    if (!s.startsWith("#/prefs?")) return "";
    try {
      const raw = (new URLSearchParams(s.slice(8)).get("tab") || "").trim().toLowerCase();
      return ["calico", "notify", "appearance"].includes(raw) ? raw : "";
    } catch { return ""; }
  }
  function normalizePrefsTab(t) {
    return ["calico", "notify", "appearance"].includes(t) ? t : "calico";
  }
  let prefsTab = normalizePrefsTab(store.get("prefsTab", "calico"));
  // One tablist, both existing routes. A keyboard switch between panels
  // restores focus after the destination becomes visible.
  const prefsTabsEl = $("#prefs-tabs");
  let focusSettingsTab = false;
  function syncSettingsTabs(page, activeTab) {
    if (view !== page || !prefsTabsEl) return;
    const body = $("#" + page + "-body");
    if (body?.parentElement && prefsTabsEl.nextElementSibling !== body) body.before?.(prefsTabsEl);
    for (const b of $$("#prefs-tabs button")) {
      const on = (b.dataset.prefsTab || b.dataset.tab) === activeTab;
      b.classList.toggle("on", on);
      b.setAttribute("aria-selected", String(on));
      b.tabIndex = on ? 0 : -1;
      if (on && focusSettingsTab) b.focus({ preventScroll: true });
    }
    focusSettingsTab = false;
  }
  function syncPrefsTabsUI(activeTab = prefsTab) {
    syncSettingsTabs("prefs", activeTab);
    const body = $("#prefs-body");
    if (body && typeof body.querySelectorAll === "function") {
      body.querySelectorAll(".prefs-panel[data-prefs-panel]").forEach((p) => {
        p.hidden = p.dataset.prefsPanel !== activeTab;
      });
    }
  }
  if (prefsTabsEl) {
    prefsTabsEl.addEventListener("click", (e) => {
      const btn = e.target.closest("button");
      if (!btn) return;
      const page = btn.dataset.prefsTab ? "prefs" : "auto", tab = btn.dataset.prefsTab || btn.dataset.tab;
      if (page !== view) {
        focusSettingsTab = !e.detail;
        location.hash = "#/" + page + "?tab=" + tab;
      } else if (page === "auto") selectAutomationTab(tab);
      else setPrefsTab(tab);
      btn.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    });
    prefsTabsEl.addEventListener("keydown", (e) => {
      const btns = $$("#prefs-tabs button");
      if (!btns.length) return;
      const cur = btns.indexOf(document.activeElement);
      if (cur < 0) return;
      let next = -1;
      if (e.key === "ArrowRight") next = (cur + 1) % btns.length;
      else if (e.key === "ArrowLeft") next = (cur - 1 + btns.length) % btns.length;
      else if (e.key === "Home") next = 0;
      else if (e.key === "End") next = btns.length - 1;
      if (next < 0) return;
      e.preventDefault();
      btns[next].focus?.({ preventScroll: true });
      btns[next].scrollIntoView?.({ block: "nearest", inline: "nearest" });
      btns[next].click?.();
    });
  }
  let prefsPanelsLoadErr = "";
  let prefsOpenSeq = 0;
  function renderPrefsLoadingStub() {
    const body = $("#prefs-body");
    if (!body) return;
    body.innerHTML = prefsPanelsLoadErr
      ? `<div class="card set-sec"><p class="panel-intro">${esc(prefsPanelsLoadErr)}</p><button type="button" class="btn small" data-act="retry-prefs-panels">${esc(tx("common.retry", "重试"))}</button></div>`
      : `<div class="card set-sec"><p class="panel-intro">${esc(tx("common.loading", "读取中…"))}</p></div>`;
  }
  const prefsBodyRetryEl = $("#prefs-body");
  if (prefsBodyRetryEl) {
    prefsBodyRetryEl.addEventListener("click", (e) => {
      if (isAppPanelsLoaded()) return;
      if (!e.target?.closest?.('button[data-act="retry-prefs-panels"]')) return;
      prefsPanelsLoadErr = "";
      openPrefs();
    });
  }
  function openPrefs(restore = null) {
    prefsTab = normalizePrefsTab(prefsTab);
    syncPrefsTabsUI(prefsTab);
    const apiObj = mountAppPanelsIfRegistered();
    if (apiObj?.openPrefs) return apiObj.openPrefs(restore);
    const seq = ++prefsOpenSeq;
    prefsPanelsLoadErr = "";
    renderPrefsLoadingStub();
    ensureAppPanelsLoaded().then((loaded) => {
      if (seq !== prefsOpenSeq || view !== "prefs") return;
      prefsPanelsLoadErr = "";
      loaded?.openPrefs?.(restore);
    }).catch((err) => {
      if (seq !== prefsOpenSeq || view !== "prefs") return;
      const msg = lazyFailText(err, tx("common.panelLoadFailed", "面板组件加载失败，请重试"));
      prefsPanelsLoadErr = msg;
      toast(msg, "attn");
      renderPrefsLoadingStub();
    });
  }
  function renderPrefs(restore = null) {
    const apiObj = mountAppPanelsIfRegistered();
    if (apiObj?.renderPrefs) return apiObj.renderPrefs(restore);
    if (view === "prefs") openPrefs(restore);
  }
  function setPrefsTab(t) {
    const apiObj = mountAppPanelsIfRegistered();
    if (apiObj?.setPrefsTab) return apiObj.setPrefsTab(t);
    const next = normalizePrefsTab(t);
    prefsTab = next;
    store.set("prefsTab", prefsTab);
    if (location.hash.startsWith("#/prefs?")) replaceHash("#/prefs");
    syncPrefsTabsUI(prefsTab);
    if (view === "prefs") openPrefs();
  }
  function computePrefsSig() { return mountAppPanelsIfRegistered()?.computePrefsSig?.() || ""; }
  function saveDelegateDecisionLabel(...args) { return mountAppPanelsIfRegistered()?.saveDelegateDecisionLabel?.(...args); }
  function saveDelegateDecisionEnabled(...args) { return mountAppPanelsIfRegistered()?.saveDelegateDecisionEnabled?.(...args); }
  function saveComposerDispatchBarEnabled(...args) { return mountAppPanelsIfRegistered()?.saveComposerDispatchBarEnabled?.(...args); }
  function selectThinkingPhrasePack(...args) { return mountAppPanelsIfRegistered()?.selectThinkingPhrasePack?.(...args); }
  function stopPhrasePreview() { return _panelsApi?.stopPhrasePreview?.(); }
  function getPhrasePreviewTimer() { return _panelsApi?.getPhrasePreviewTimer?.() || 0; }
  function syncPhrasePreviewForVisibility() { return _panelsApi?.syncPhrasePreviewForVisibility?.(); }
  function syncPhrasePickerUI(opts = {}) { return _panelsApi?.syncPhrasePickerUI?.(opts) || false; }
