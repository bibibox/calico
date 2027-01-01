
  // This ran; a page has yet to show (cancelBootWatchdog), which a stalled connection can keep from happening.
  try { window.__calicoBootWatchdog?.extend?.(15000); } catch {}
  function cancelBootWatchdog() { try { window.__calicoBootWatchdog?.cancel?.(); } catch {} }

  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => [...el.querySelectorAll(s)];
  const SIDE_PAGE = document.documentElement?.dataset?.sidePage === "1"; // this page is a side chat in its source's panel (12e)
  // A second session keeps its own routing and stream, but belongs to the page that opened it (12g).
  const SPLIT_PAGE = !!window.frameElement?.calicoSplit;
  let splitPassive = false, splitCovered = false;
  if (SPLIT_PAGE) document.documentElement.dataset.splitPage = "1";
  const store = {
    get(k, d) { try { const v = localStorage.getItem("calico." + k); return v == null ? d : JSON.parse(v); } catch { return d; } },
    set(k, v) { try { localStorage.setItem("calico." + k, JSON.stringify(v)); } catch {} },
    del(k) { try { localStorage.removeItem("calico." + k); } catch {} },
  };
  const narrow = () => matchMedia("(max-width: 760px)").matches;
  const isCoarsePrimary = () => typeof matchMedia === "function"
    && (matchMedia("(pointer: coarse)").matches
      || (matchMedia("(hover: none)").matches && matchMedia("(any-pointer: coarse)").matches));
  const shouldAutoFocusInput = () => !narrow() && !isCoarsePrimary();
  const AGENT_LABEL = { claude: "Claude Code", codex: "Codex", "windows-codex": "Windows Codex", agy: "Antigravity", doubao: "Doubao", cursor: "Cursor", pi: "Pi", omp: "Oh My Pi" };
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const kb = (n) => (n / 1024).toFixed(1) + " KB";
  function runeCount(s) { return Array.from(String(s || "")).length; }
  function lazyAssetUrl(fileName, refSel, refFile) {
    const version = globalThis.__calicoAssets?.[fileName];
    if (version) return "/" + fileName + "?v=" + version;
    try {
      const el = document.querySelector?.(refSel);
      const raw = el?.getAttribute?.(refSel.startsWith("link") ? "href" : "src") || "";
      const idx = raw.indexOf(refFile);
      if (idx >= 0) return raw.slice(0, idx) + fileName + raw.slice(idx + refFile.length);
    } catch {}
    return "/" + fileName;
  }
  // A file of this build, at the version the page itself loaded: kept for good by the browser.
  const assetUrl = (fileName) => lazyAssetUrl(fileName, 'script[src*="app.js"]', "app.js");
  const ICON_SRC = assetUrl("icon.svg");
  const tilde = (p) => (p || "").replace(/^\/Users\/[^/]+|^\/home\/[^/]+/, "~");
  const interp = (tpl, vars) => (!vars ? String(tpl ?? "") : String(tpl ?? "").replace(/\{([a-zA-Z0-9_]+)\}/g, (m, k) => (vars[k] !== undefined && vars[k] !== null ? String(vars[k]) : m)));
  const tx = (key, zh, vars) => (window.CalicoI18n ? window.CalicoI18n.t(key, vars, zh) : interp(zh, vars));
  const curLang = () => (window.CalicoI18n ? window.CalicoI18n.getLang() : "zh");
  // Sig key for cached {assistant} copy: the language, plus the nickname once it isn't the default.
  const copyLang = () => {
    const name = window.CalicoI18n?.getAssistantName?.() || "Calico";
    return name === "Calico" ? curLang() : `${curLang()}~${name}`;
  };
  const curLocale = () => (window.CalicoI18n ? window.CalicoI18n.locale() : "zh-CN");
  const locInt = (s) => (window.CalicoI18n?.localizeIntegrationField ? window.CalicoI18n.localizeIntegrationField(s) : String(s ?? ""));
  const locEv = (s) => (window.CalicoI18n?.localizeEventText ? window.CalicoI18n.localizeEventText(s) : String(s ?? ""));
  let FMT_HHMM = null, FMT_MD = null, FMT_FULL = null;
  const _hhmmCache = new Map();
  const _fullTimeCache = new Map();
  const _mdCache = new Map();
  function rebuildTimeFormatters() {
    const loc = curLocale();
    FMT_HHMM = typeof Intl !== "undefined" ? new Intl.DateTimeFormat(loc, { hour: "2-digit", minute: "2-digit", hour12: false }) : null;
    FMT_MD = typeof Intl !== "undefined" ? new Intl.DateTimeFormat(loc, { month: "numeric", day: "numeric" }) : null;
    FMT_FULL = typeof Intl !== "undefined" ? new Intl.DateTimeFormat(loc, { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false }) : null;
    _hhmmCache.clear();
    _fullTimeCache.clear();
    _mdCache.clear();
  }
  rebuildTimeFormatters();

  const CALICO_DEFAULT_ICON_HTML = `<img src="${ICON_SRC}" alt="">`;
  const IDENTITY_AVATAR_PX = 128;
  const IDENTITY_AVATAR_MAX_BYTES = 48 * 1024;
  const IDENTITY_AVATAR_DATA_RE = /^data:image\/(?:png|jpeg|webp);base64,[A-Za-z0-9+/]+={0,2}$/;
  const identityProfile = {
    name: "Calico", assistant_name: "", assistant_avatar: "",
    default_name: "Calico", max_name_runes: 32, max_avatar_bytes: 65536,
    loaded: false, rev: 0,
  };
  let identityLoadPromise = null;

  function isSafeIdentityAvatar(src) {
    const s = String(src || "");
    return IDENTITY_AVATAR_DATA_RE.test(s);
  }
  function identityDisplayName() {
    const custom = String(identityProfile.assistant_name || "").trim();
    return custom || identityProfile.default_name || "Calico";
  }
  function calicoAvatarSrc() {
    return isSafeIdentityAvatar(identityProfile.assistant_avatar) ? identityProfile.assistant_avatar : ICON_SRC;
  }
  function avatarIsRasterSrc(src) {
    return /^data:image\/(?:png|jpeg|webp);base64,/i.test(String(src || ""));
  }
  // Calico avatar <img>; default keeps legacy markup.
  function calicoAvatarImgHTML() {
    const src = calicoAvatarSrc();
    if (src === ICON_SRC) return CALICO_DEFAULT_ICON_HTML;
    return `<img src="${esc(src)}" alt=""${avatarIsRasterSrc(src) ? ' class="av-bitmap"' : ""}>`;
  }
  function identityPreviewImgHTML() {
    const src = calicoAvatarSrc();
    if (src === ICON_SRC) return CALICO_DEFAULT_ICON_HTML;
    return `<img src="${esc(src)}" alt="${esc(tx("identity.avatarPreviewAlt", "当前 Calico 头像预览"))}"${avatarIsRasterSrc(src) ? ' class="av-bitmap"' : ""}>`;
  }
  function applyIdentityView(v) {
    if (!v || typeof v !== "object") return;
    identityProfile.default_name = v.default_name || "Calico";
    identityProfile.name = v.name || identityProfile.default_name;
    identityProfile.assistant_name = typeof v.assistant_name === "string" ? v.assistant_name : "";
    identityProfile.assistant_avatar = isSafeIdentityAvatar(v.assistant_avatar) ? v.assistant_avatar : "";
    identityProfile.max_name_runes = Number(v.max_name_runes) > 0 ? Number(v.max_name_runes) : 32;
    identityProfile.max_avatar_bytes = Number(v.max_avatar_bytes) > 0 ? Number(v.max_avatar_bytes) : 65536;
    identityProfile.loaded = true;
    identityProfile.rev++;
  }
  async function loadIdentity(force) {
    if (identityLoadPromise && !force) return identityLoadPromise;
    identityLoadPromise = (async () => {
      try {
        const prevName = identityDisplayName();
        const prevAvatar = calicoAvatarSrc();
        const v = await api("/api/identity");
        applyIdentityView(v);
        if (force || identityDisplayName() !== prevName || calicoAvatarSrc() !== prevAvatar) {
          applyIdentityToChrome();
        }
      } catch {
        // Old hub / offline: built-in defaults keep the UI usable.
        identityProfile.loaded = true;
      } finally {
        identityLoadPromise = null;
      }
    })();
    return identityLoadPromise;
  }
  async function saveIdentityPatch(patch) {
    const v = await api("/api/identity", { method: "POST", body: patch });
    applyIdentityView(v);
    applyIdentityToChrome();
    return v;
  }
  function identityErrorText(err) {
    const code = err?.identityKey || err?.message || "";
    if (code === "assistant_name_invalid" || code === "identity.errNameInvalid") {
      return tx("identity.errNameInvalid", "昵称包含不允许的字符");
    }
    if (code === "assistant_avatar_invalid" || code === "identity.errBadImage") {
      return tx("identity.errBadImage", "仅支持 PNG / JPEG / WebP 图片，且文件内容必须与格式一致");
    }
    if (code === "identity.errImageTooBig") {
      return tx("identity.errImageTooBig", "裁剪压缩后仍超过 48KB，请换一张画面更简单的图片");
    }
    if (code === "identity.errProcess") return tx("identity.errProcess", "图片处理失败，请换一张试试");
    if (code === "identity.errNameTooLong") {
      return tx("identity.errNameTooLong", "昵称最多 {max} 个字符", { max: identityProfile.max_name_runes });
    }
    return tx("identity.saveFailed", "保存失败，请稍后重试");
  }
  // Crop -> 128x128 -> WebP/JPEG <= 48 KiB; throws identityKey errors.
  async function processAvatarFile(file) {
    const fail = (key) => { const e = new Error(key); e.identityKey = key; return e; };
    if (!file || !/^image\//i.test(String(file.type || ""))) throw fail("identity.errBadImage");
    let rawBuf;
    try { rawBuf = await file.arrayBuffer(); } catch { throw fail("identity.errProcess"); }
    if (!rawBuf || rawBuf.byteLength < 8) throw fail("identity.errBadImage");
    const magic = sniffImageMime(rawBuf);
    if (magic !== "image/png" && magic !== "image/jpeg" && magic !== "image/webp") {
      throw fail("identity.errBadImage");
    }
    const sourceBlob = new Blob([rawBuf], { type: magic });
    let source = null;
    let sw = 0, sh = 0;
    try {
      if (typeof createImageBitmap === "function") {
        source = await createImageBitmap(sourceBlob);
        sw = source.width; sh = source.height;
      } else if (typeof URL !== "undefined" && URL.createObjectURL && typeof Image === "function") {
        const url = URL.createObjectURL(sourceBlob);
        try {
          source = await new Promise((resolve, reject) => {
            const im = new Image();
            im.onload = () => resolve(im);
            im.onerror = () => reject(new Error("decode"));
            im.src = url;
          });
          sw = im.naturalWidth || im.width;
          sh = im.naturalHeight || im.height;
        } finally {
          URL.revokeObjectURL(url);
        }
      } else {
        throw new Error("no image decoder");
      }
    } catch {
      throw fail("identity.errProcess");
    }
    if (!sw || !sh) { try { source?.close?.(); } catch {} throw fail("identity.errProcess"); }
    const side = Math.min(sw, sh);
    const sx = (sw - side) / 2;
    const sy = (sh - side) / 2;
    const canvas = document.createElement("canvas");
    canvas.width = IDENTITY_AVATAR_PX;
    canvas.height = IDENTITY_AVATAR_PX;
    const ctx = canvas.getContext("2d");
    if (!ctx) { try { source?.close?.(); } catch {} throw fail("identity.errProcess"); }
    ctx.imageSmoothingEnabled = true;
    try { ctx.imageSmoothingQuality = "high"; } catch {}
    const drawCropped = (c, cctx, matte) => {
      if (matte) {
        cctx.fillStyle = "#ffffff";
        cctx.fillRect(0, 0, IDENTITY_AVATAR_PX, IDENTITY_AVATAR_PX);
      }
      cctx.drawImage(source, sx, sy, side, side, 0, 0, IDENTITY_AVATAR_PX, IDENTITY_AVATAR_PX);
    };
    const toBlob = (c, mime, quality) => new Promise((resolve) => {
      try { c.toBlob((b) => resolve(b), mime, quality); } catch { resolve(null); }
    });
    drawCropped(canvas, ctx, false);
    let outBlob = null;
    let outMime = "";
    for (const q of [0.92, 0.85, 0.78, 0.7, 0.6, 0.5, 0.4]) {
      const b = await toBlob(canvas, "image/webp", q);
      if (b && b.size > 0 && b.size <= IDENTITY_AVATAR_MAX_BYTES) { outBlob = b; outMime = "image/webp"; break; }
    }
    if (!outBlob) {
      // JPEG has no alpha: composite the crop over a white matte first.
      const jc = document.createElement("canvas");
      jc.width = IDENTITY_AVATAR_PX;
      jc.height = IDENTITY_AVATAR_PX;
      const jctx = jc.getContext("2d");
      if (jctx) {
        jctx.imageSmoothingEnabled = true;
        try { jctx.imageSmoothingQuality = "high"; } catch {}
        drawCropped(jc, jctx, true);
        for (const q of [0.92, 0.85, 0.78, 0.7, 0.6, 0.5, 0.4]) {
          const b = await toBlob(jc, "image/jpeg", q);
          if (b && b.size > 0 && b.size <= IDENTITY_AVATAR_MAX_BYTES) { outBlob = b; outMime = "image/jpeg"; break; }
        }
      }
    }
    try { source?.close?.(); } catch {}
    if (!outBlob) throw fail("identity.errImageTooBig");
    const outBuf = await outBlob.arrayBuffer();
    if (sniffImageMime(outBuf) !== outMime) throw fail("identity.errProcess");
    const bytes = new Uint8Array(outBuf);
    let bin = "";
    for (let i = 0; i < bytes.length; i += 0x8000) {
      bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
    }
    return `data:${outMime};base64,${btoa(bin)}`;
  }
  // Sidebar chat entry + collapsed rail follow the nickname. Also runs from
  // renderSide(), which repaints after applyDOM() resets data-i18n on a
  // language switch.
  function syncNavCalicoLabel() {
    const label = tx("side.chatCalicoName", "和 {name} 对话", { name: identityDisplayName() });
    const navName = $("#nav-calico .name");
    if (navName && navName.textContent !== identityDisplayName()) navName.textContent = identityDisplayName();
    const rail = $("#rail-calico");
    if (rail) {
      if (rail.title !== label) rail.title = label;
      if (rail.getAttribute("aria-label") !== label) rail.setAttribute("aria-label", label);
    }
  }
  // Invalidate caches and repaint all identity surfaces.
  function applyIdentityToChrome() {
    // {assistant} copy (static data-i18n and cached views) repaints via the language-change path.
    try { window.CalicoI18n?.setAssistantName?.(identityDisplayName()); } catch {}
    try {
      const title = $(".plan-title");
      if (title) title.textContent = identityDisplayName();
    } catch {}
    try {
      const prev = $("#id-av-preview");
      if (prev) prev.innerHTML = identityPreviewImgHTML();
    } catch {}
    try {
      const navIco = $("#nav-calico .nav-ico");
      if (navIco) navIco.innerHTML = calicoAvatarImgHTML();
    } catch {}
    try { syncNavCalicoLabel(); } catch {}
    for (const sel of ["#super-thread"]) {
      const el = $(sel);
      if (el) { el._html = ""; el._sig = ""; }
    }
    try { renderSide(); } catch {}
    try { renderSuper({ force: true }); } catch {}
    try { invalidateCalicoThreadsMenu?.(); renderCalicoThreadsMenu?.(); } catch {}
    try { window.__calicoRefreshSearchResults?.(); } catch {}
    try { syncReplyDraftWho(); } catch {}
    try { if (typeof view !== "undefined" && view === "prefs") renderPrefs(); } catch {}
  }

  let _dayBoundsAt = 0, _todayStart = 0, _yestStart = 0, _tomorrowStart = 0, _todayYear = 0, _dayStamp = "";
  function pad2(n) { return String(n).padStart(2, "0"); }
  function dayBounds() {
    const now = Date.now();
    if (now < _todayStart || now >= _tomorrowStart || now - _dayBoundsAt > 30000 || now < _dayBoundsAt || !_todayStart) {
      const d = new Date(now);
      const y = d.getFullYear(), m = d.getMonth(), day = d.getDate();
      _todayYear = y;
      _todayStart = new Date(y, m, day).getTime();
      _yestStart = new Date(y, m, day - 1).getTime();
      _tomorrowStart = new Date(y, m, day + 1).getTime();
      _dayBoundsAt = now;
      _dayStamp = `${y}-${m}-${day}`;
    }
    return _dayStamp;
  }
  function toValidTs(t) {
    if (t == null || t === "" || t === false) return 0;
    const ms = typeof t === "number" ? t : (t instanceof Date ? t.getTime() : Date.parse(String(t)));
    return Number.isFinite(ms) && ms > 0 ? ms : 0;
  }
  function formatHHMM24(t) {
    const ms = toValidTs(t);
    if (!ms) return "";
    const d = new Date(ms);
    return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  }
  function localCalendarDayKey(t) {
    const ms = toValidTs(t);
    if (!ms) return "";
    const d = new Date(ms);
    return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
  }
  function formatSubtleDayLabel(t, opts = null) {
    const ms = toValidTs(t);
    if (!ms) return "";
    dayBounds();
    if (ms >= _todayStart && ms < _tomorrowStart) {
      return opts && opts.hideToday ? "" : tx("mem.bucketToday", "今天");
    }
    if (ms >= _yestStart && ms < _todayStart) {
      return tx("mem.bucketYesterday", "昨天");
    }
    const d = new Date(ms);
    const md = `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
    return d.getFullYear() === _todayYear ? md : `${d.getFullYear()}-${md}`;
  }
  function formatCompactElapsed(startedAt, nowMs) {
    const ms = toValidTs(startedAt);
    if (!ms) return "";
    const now = typeof nowMs === "number" && Number.isFinite(nowMs) ? nowMs : Date.now();
    const sec = Math.max(0, Math.floor((now - ms) / 1000));
    if (sec < 60) return "<1m";
    if (sec < 3600) return `${Math.floor(sec / 60)}m`;
    if (sec < 86400) return `${Math.floor(sec / 3600)}h`;
    return `${Math.floor(sec / 86400)}d`;
  }
  function formatCalendarTimeCompact(t) {
    const ms = toValidTs(t);
    if (!ms) return "";
    const hm = formatHHMM24(ms);
    const day = formatSubtleDayLabel(ms, { hideToday: true });
    return day ? `${day} ${hm}` : hm;
  }
  const hhmm = (t) => {
    const ms = typeof t === "number" ? t : +new Date(t);
    if (!Number.isFinite(ms)) return "";
    const min = Math.floor(ms / 60000);
    let out = _hhmmCache.get(min);
    if (out === undefined) {
      const d = new Date(ms);
      out = FMT_HHMM ? FMT_HHMM.format(d) : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
      if (_hhmmCache.size > 4000) _hhmmCache.clear();
      _hhmmCache.set(min, out);
    }
    return out;
  };
  // 21:52 today, 昨天 18:30, 11月18日 18:30 before that.
  const sepTime = (t) => {
    const ms = typeof t === "number" ? t : +new Date(t);
    if (!Number.isFinite(ms)) return "";
    dayBounds();
    const hm = hhmm(ms);
    if (ms >= _todayStart && ms < _tomorrowStart) return hm;
    if (ms >= _yestStart && ms < _todayStart) return tx("common.yesterdayTime", "昨天 {hm}", { hm });
    const d = new Date(ms);
    return tx("common.monthDayTime", "{m}月{d}日 {hm}", { m: d.getMonth() + 1, d: d.getDate(), hm });
  };
  // Local YYYY-MM-DD key & minimal cross-day divider label (今天 / 昨天 / M月D日).
  const localDayKey = (ms) => {
    const d = new Date(ms);
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
  };
  const daySepLabel = (t) => {
    const ms = typeof t === "number" ? t : +new Date(t);
    if (!Number.isFinite(ms)) return "";
    dayBounds();
    if (ms >= _todayStart && ms < _tomorrowStart) return tx("mem.bucketToday", "今天");
    if (ms >= _yestStart && ms < _todayStart) return tx("mem.bucketYesterday", "昨天");
    const d = new Date(ms);
    return tx("calico.daySepMonthDay", "{m}月{d}日", { m: d.getMonth() + 1, d: d.getDate() });
  };
  const ago = (t) => {
    const s = (Date.now() - new Date(t)) / 1000;
    return s < 90 ? tx("common.justNow", "刚刚") : s < 3600 ? tx("common.minsAgo", "{n} 分钟前", { n: Math.round(s / 60) }) : s < 86400 ? tx("common.hoursAgo", "{n} 小时前", { n: Math.round(s / 3600) }) : tx("common.daysAgo", "{n} 天前", { n: Math.round(s / 86400) });
  };
  const fullTime = (t) => {
    const ms = typeof t === "number" ? t : +new Date(t);
    if (!Number.isFinite(ms)) return "";
    const min = Math.floor(ms / 60000);
    let out = _fullTimeCache.get(min);
    if (out === undefined) {
      const d = new Date(ms);
      out = FMT_FULL ? FMT_FULL.format(d) : d.toLocaleString([], { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
      if (_fullTimeCache.size > 4000) _fullTimeCache.clear();
      _fullTimeCache.set(min, out);
    }
    return out;
  };
  const when = (t) => {
    const ms = typeof t === "number" ? t : +new Date(t);
    if (!Number.isFinite(ms)) return "";
    dayBounds();
    if (ms >= _todayStart && ms < _tomorrowStart) return hhmm(ms);
    const day = Math.floor(ms / 86400000);
    let mdStr = _mdCache.get(day);
    if (mdStr === undefined) {
      const d = new Date(ms);
      mdStr = FMT_MD ? FMT_MD.format(d) : d.toLocaleDateString([], { month: "numeric", day: "numeric" });
      if (_mdCache.size > 500) _mdCache.clear();
      _mdCache.set(day, mdStr);
    }
    return mdStr + " " + hhmm(ms);
  };
  const setHTML = (el, html) => {
    if (!el) return false;
    if (el._html === html) return false;
    el._html = html;
    el.innerHTML = html;
    return true;
  };
  const setText = (el, txt) => {
    if (!el) return;
    const s = String(txt ?? "");
    if (el._html) {
      el._html = "";
      el.textContent = s;
    } else if (el.textContent !== s) {
      el.textContent = s;
    }
  };

  // ───────────────────────────── icons & labels
  const svgF = (b) => `<svg class="eng-fill" viewBox="-1.5 -1.5 27 27" fill-rule="evenodd" aria-hidden="true" focusable="false">${b}</svg>`;
  const svgS = (b) => `<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">${b}</svg>`;
  const GLYPHS = {
    claude: svgF('<path d="M4.71 15.96l4.72-2.65.08-.23-.08-.13H9.2l-.79-.05-2.7-.07-2.34-.1-2.27-.12-.57-.12L0 11.78l.06-.35.48-.32.69.06 1.52.1 2.28.16 1.65.1 2.45.26h.39l.06-.16-.13-.1-.1-.1-2.36-1.6-2.55-1.69-1.34-.97-.72-.49-.36-.46-.16-1.01.66-.72.88.06.23.06.89.69 1.91 1.48 2.49 1.83.37.3.14-.1.02-.07-.16-.27-1.35-2.45-1.45-2.49-.64-1.03-.17-.62a2.97 2.97 0 01-.1-.73L6.28.13 6.7 0l1 .13.42.36.62 1.41 1 2.23 1.56 3.03.46.9.24.83.09.26h.16V9.01l.13-1.71.24-2.1.23-2.69.08-.76.38-.91.75-.49.58.28.48.69-.07.44-.29 1.85-.56 2.9-.36 1.94h.21l.24-.24.99-1.31 1.65-2.06.73-.82.85-.9.55-.43h1.03l.76 1.13-.34 1.17-1.06 1.35-.88 1.14-1.26 1.7-.79 1.36.07.11.19-.02 2.86-.61 1.54-.28 1.84-.31.83.39.09.4-.33.81-1.97.49-2.31.46-3.44.81-.04.03.05.06 1.55.15.66.04h1.62l3.02.23.79.52.47.64-.08.49-1.22.62-1.64-.39-3.83-.91-1.31-.33h-.18v.11l1.09 1.07 2.01 1.81 2.51 2.33.13.58-.32.46-.34-.05-2.2-1.66-.85-.75-1.93-1.62h-.13v.17l.44.65 2.35 3.52.12 1.08-.17.35-.61.21-.67-.12-1.37-1.92-1.41-2.17-1.14-1.94-.14.08-.67 7.25-.32.37-.73.28-.61-.46-.32-.75.32-1.48.39-1.92.32-1.53.29-1.9.17-.63-.01-.04-.14.02-1.43 1.97-2.18 2.95-1.73 1.85-.41.16-.72-.37.07-.66.4-.59 2.39-3.04 1.44-1.88.93-1.09-.01-.16h-.05L4.13 18.56l-1.13.15-.49-.46.06-.75.23-.24 1.91-1.31z"/>'),
    codex: svgF('<path d="M9.2 8.7v-2.3c0-.2.1-.3.2-.4l4.5-2.6c.6-.4 1.4-.5 2.1-.5 2.9 0 4.7 2.2 4.7 4.6 0 .2 0 .4 0 .5l-4.7-2.8a.8.8 0 00-.9 0l-6 3.5zm10.6 8.8V12.1c0-.3-.1-.6-.4-.7l-6-3.5 2-1.1a.4.4 0 01 .5 0l4.5 2.6c1.3.8 2.2 2.4 2.2 3.9 0 1.8-1.1 3.5-2.8 4.2zM7.8 12.7l-1.9-1.1c-.2-.1-.2-.2-.2-.4V5.9c0-2.5 2-4.5 4.6-4.5 1 0 1.9.3 2.7.9L8.2 5.1c-.3.2-.4.4-.4.7v6.9zM12 15.1l-2.8-1.6v-3.3L12 8.7l2.8 1.6v3.3L12 15.1zm1.8 7.2c-1 0-1.9-.3-2.7-.9l4.7-2.7c.3-.2.4-.4.4-.7v-6.9l2 1.1c.2.1.2.2.2.4v5.2c0 2.5-2 4.5-4.6 4.5zm-5.6-5.3-4.5-2.6c-1.3-.8-2.2-2.4-2.2-3.9A4.5 4.5 0 01 4.2 6.3v5.4c0 .3.1.6.4.7l5.9 3.4-1.9 1.1a.4.4 0 01-.5 0zm-.3 3.9c-2.7 0-4.7-2-4.7-4.5 0-.2 0-.4 0-.6l4.7 2.7c.3.2.6.2.9 0l6-3.4v2.3c0 .2-.1.3-.2.4l-4.5 2.6c-.6.4-1.4.5-2.1.5zm5.9 2.8a5.9 5.9 0 00 5.8-4.8C22.3 18.3 24 15.8 24 13.3c0-1.7-.7-3.3-2-4.4.1-.5.2-1 .2-1.5 0-3.4-2.8-5.9-5.9-5.9-.6 0-1.3.1-1.9.3A6 6 0 00 10.2 0a5.9 5.9 0 00-5.8 4.8C1.7 5.4 0 7.9 0 10.5c0 1.7.7 3.3 2 4.4-.1.5-.2 1-.2 1.5 0 3.4 2.8 5.9 5.9 5.9.6 0 1.3-.1 1.9-.3a6 6 0 00 4.2 1.7z"/>'),
    "windows-codex": svgF('<path d="M1.5 4.4l9.3-1.3v8.2H1.5zm10.7-1.5L22.5 1.5v9.8H12.2zM1.5 12.7h9.3v8.2l-9.3-1.3zm10.7 0h10.3v9.8l-10.3-1.4z"/>'),
    agy: svgS('<path d="M3.8 20.1c3.4-4.5 3.9-16.5 8.2-16.5s4.8 12 8.2 16.5c-4-2.8-4.7-7.3-8.2-7.3s-4.2 4.5-8.2 7.3z"/>'),
    gemini: svgS('<path d="M12 3c.6 5.1 3.9 8.4 9 9-5.1.6-8.4 3.9-9 9-.6-5.1-3.9-8.4-9-9 5.1-.6 8.4-3.9 9-9z"/>'),
    opencode: svgS('<path d="M8.5 5H6.5a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h2M15.5 5h2a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2h-2M10.2 9.5L7.8 12l2.4 2.5M13.8 9.5L16.2 12l-2.4 2.5"/>'),
    doubao: svgS('<path d="M10 3.5c-3.6 0-5.8 2.8-5.8 6.7v4.1c0 3.6 2.3 6.2 5.6 6.2 2.8 0 6.2-2.1 8.4-4.4 1.8-1.9 2.1-3.8 1.2-5.2-1.8-2.6-5.7-7.4-9.4-7.4z"/><path d="M4.6 15.4c1.9-4.1 5.5-6.6 9.7-6.3 2.1.2 3.8 1 5.1 2.1M13.7 9.1c.4 3.4-.4 7.4-2.8 10.9"/>'),
    cursor: svgS('<path d="M12 3l7.8 4.5v9L12 21l-7.8-4.5v-9z"/><path d="M4.2 7.5h15.6L12 21v-9z"/>'),
    pi: svgS('<path d="M5 7.5h14M9 7.5v10c0 1.2-.5 2-1.7 2M15 7.5v9.2c0 1.6.8 2.8 2.2 2.8.6 0 1.1-.2 1.6-.5"/>'),
    omp: svgS('<circle cx="12" cy="12" r="9"/><path d="M8 9.2h8M10.2 9.2v5.8c0 .8-.3 1.3-1 1.5M13.8 9.2v5.4c0 1 .5 1.6 1.4 1.6"/>'),
    agent: svgS('<path d="M12 3.2L19.6 7.6v8.8L12 20.8 4.4 16.4V7.6z"/><circle cx="12" cy="12" r="2.2" fill="currentColor" stroke="none"/>'),
    plugin: svgS('<path d="M9 4.5v4.5M15 4.5v4.5M6.5 9h11v2.5a5.5 5.5 0 0 1-11 0V9zM12 17v3"/>'),
    code: svgS('<path d="M8.5 7.5L4 12l4.5 4.5M15.5 7.5L20 12l-4.5 4.5M13.5 5.5l-3 13"/>'),
    spark: svgS('<path d="M12 3.5l2.1 6.4L20.5 12l-6.4 2.1L12 20.5l-2.1-6.4L3.5 12l6.4-2.1z"/>'),
    shell: svgS('<rect x="3.5" y="5" width="17" height="14" rx="2.5"/><path d="M7.5 10l3 2.2-3 2.2M12 14.5h4.5"/>'),
    calico: `<img src="${ICON_SRC}" alt="" style="width:20px;height:20px">`,
  };
  const KIND_GLYPH_ALIAS = { antigravity: "agy", "gemini-cli": "gemini", "open-code": "opencode", "cursor-agent": "cursor", "oh-my-pi": "omp", openai: "codex" };
  // Names of engines with a mark of their own, the longer ones and the likelier ones first.
  const BRAND_TOKENS = ["windows-codex", "gemini-cli", "open-code", "cursor-agent", "oh-my-pi", "antigravity", "claude", "codex", "agy", "gemini", "opencode", "doubao", "cursor", "omp", "pi"];
  // The engine a name stands for, by whole words ("my-codex", never "codexample"), else "".
  function inferBrandGlyphKey(raw) {
    const s = String(raw || "").trim().toLowerCase(), words = `-${s.replace(/[_./:\s]/g, "-")}-`;
    const hit = s === "openai" ? s : BRAND_TOKENS.find((t) => words.includes(`-${t}-`));
    return hit ? KIND_GLYPH_ALIAS[hit] || hit : "";
  }
  function engineGlyph(kind) {
    const raw = String(kind || "").trim().toLowerCase();
    const k = KIND_GLYPH_ALIAS[raw] || raw;
    if (k && GLYPHS[k]) return GLYPHS[k];
    if (raw && pluginById.has(raw)) return pluginGlyph(pluginById.get(raw));
    return GLYPHS[inferBrandGlyphKey(raw) || "agent"];
  }
  const KIND_LABEL = { claude: "claude", codex: "codex", "windows-codex": "windows-codex", agy: "antigravity", antigravity: "antigravity", gemini: "gemini", "gemini-cli": "gemini", opencode: "opencode", "open-code": "opencode", doubao: "doubao", cursor: "cursor", pi: "pi", omp: "omp", "oh-my-pi": "omp" };
  const ENGINE_DISPLAY_NAME = { agy: "Antigravity", opencode: "OpenCode", omp: "Oh My Pi", "windows-codex": "Windows Codex" };
  const MODEL_INFO_TTL_MS = 10 * 60 * 1000;
  const modelInfo = {};
  const modelInfoResolved = {};
  const modelInfoAt = {};
  const modelWarmRetryAt = {};
  const modelWarmBackoffMs = {};
  function engineDisplayName(kind) {
    const raw = String(kind || "").trim();
    if (!raw) return "";
    const low = raw.toLowerCase();
    const k = KIND_GLYPH_ALIAS[low] || low;
    if (ENGINE_DISPLAY_NAME[k]) return ENGINE_DISPLAY_NAME[k];
    if (KIND_LABEL[k]) return k.charAt(0).toUpperCase() + k.slice(1);
    const p = pluginById.get(raw) || pluginById.get(low);
    if (p && p.label) return String(p.label).trim();
    return raw.charAt(0).toUpperCase() + raw.slice(1);
  }
  function normalizeEffortValue(raw) {
    const eff = String(raw || "").trim().toLowerCase();
    if (!eff || eff === "default") return "";
    return eff;
  }
  function catalogModelLabelOf(rawId, info, kind) {
    if (!rawId) return "";
    const plugin = kind && (pluginById.get(kind) || pluginById.get(String(kind).toLowerCase()));
    // Its agent's catalogs, on whichever computer; any agent's when it isn't known.
    const own = kind ? modelCatalogKind(normModelKind(kind), rawId) + "@" : "";
    const known = Object.keys(modelInfoResolved).filter((k) => k.startsWith(own)).map((k) => modelInfoResolved[k]?.models);
    for (const list of [info?.models, plugin?.models, ...known]) {
      const hit = Array.isArray(list) && list.find((m) => m && m.id === rawId), name = hit && modelLabel(hit);
      if (name) return name;
    }
    return "";
  }
  const modelLabel = (m) => String(m.label || m.displayName || m.display_name || "").trim();
  // A Claude Code session keeps its Magpie on the model ID (magpie_engines.go). Its agent kind stays "claude".
  const MAGPIE_SOURCE_RE = /@([a-z0-9][a-z0-9-]*-[0-9a-f]{10})$/;
  function modelCatalogKind(kind, model) {
    const source = kind === "claude" && MAGPIE_SOURCE_RE.exec(model)?.[1];
    return source ? "claude-" + source : kind;
  }
  // A catalog entry's name as its agent or Magpie gives it, to the letter, else its ID (less the Magpie Calico keeps on it).
  const catalogModelName = (m) => modelLabel(m) || m.id.replace(MAGPIE_SOURCE_RE, "");
  // The same for a model known by its ID, from its agent's catalogs (any agent's when kind isn't known). "" for none picked.
  function modelNameOf(rawId, { info, kind } = {}) {
    const id = String(rawId || "").trim();
    if (!id || id.toLowerCase() === "default") return "";
    return catalogModelLabelOf(id, info, kind) || catalogModelName({ id });
  }
  // The effort to say beside a model's name: none when the name has it already ("Gemini Neon (High)").
  const effortBeside = (name, effort) => (name.toLowerCase().endsWith(`(${effort})`) ? "" : effort);
  function resolveWorkerRunTuple(v, supW, past) {
    const pickStr = (...vals) => {
      for (const x of vals) {
        const s = String(x || "").trim();
        if (s) return s;
      }
      return "";
    };
    const model = pickStr(v?.run?.[0], v?.model, supW?.run?.[0], supW?.model, past?.model);
    const effort = normalizeEffortValue(pickStr(v?.run?.[1], v?.effort, supW?.run?.[1], supW?.effort, past?.effort));
    const hasRun = Array.isArray(v?.run) || Array.isArray(supW?.run) || !!model || !!effort;
    return hasRun ? [model, effort] : undefined;
  }
  function resolveCompactModelAndEffort(opts = {}) {
    const kind = String(opts.kind || "").trim();
    const machine = String(opts.machine || "").trim();
    let rawModel = String(opts.model || "").trim();
    let rawEffort = String(opts.effort || "").trim();
    if (!rawModel && Array.isArray(opts.run) && opts.run[0]) rawModel = String(opts.run[0]).trim();
    if (!rawEffort && Array.isArray(opts.run) && opts.run[1]) rawEffort = String(opts.run[1]).trim();
    if (rawModel.toLowerCase() === "default") rawModel = "";
    let effort = normalizeEffortValue(rawEffort);
    const info = opts.info || (
      kind && typeof normModelKind === "function" && typeof modelInfoResolved !== "undefined"
        ? modelInfoResolved[modelCatalogKind(normModelKind(kind), rawModel) + "@" + machine] || null
        : null
    );
    let modelId = rawModel;
    let isDefaultModel = false;
    if (!modelId && opts.allowCatalogDefault !== false && info?.default) {
      modelId = String(info.default).trim();
      if (modelId.toLowerCase() === "default") modelId = "";
      isDefaultModel = !!modelId;
    }
    if (!effort && opts.allowCatalogDefault !== false && info?.default_effort && typeof effortsFor === "function") {
      const defEff = normalizeEffortValue(info.default_effort);
      if (defEff && effortsFor(info, kind, modelId).includes(defEff)) effort = defEff;
    }
    const modelName = modelNameOf(modelId, { info, kind });
    return { kind, engineName: engineDisplayName(kind), modelId, modelName, isDefaultModel, effort, effortLabel: effortBeside(modelName, effort) };
  }
  function renderEngineModelBadge(opts = {}) {
    const info = resolveCompactModelAndEffort(opts);
    const { kind, engineName, modelId, modelName, effortLabel } = info;
    if (!kind && !modelName && !effortLabel) return { ...info, html: "", text: "", tip: "" };
    const cls = opts.className ? `eng-meta ${opts.className}` : "eng-meta";
    const parts = [];
    if (kind && !opts.omitIcon) {
      parts.push(`<span class="eng-ico"${engineName ? ` role="img" title="${esc(engineName)}" aria-label="${esc(engineName)}"` : ' aria-hidden="true"'}>${engineGlyph(kind)}</span>`);
    }
    if (modelName) parts.push(`<span class="eng-model">${esc(modelName)}</span>`);
    if (effortLabel) parts.push(`${modelName ? '<span class="eng-sep" aria-hidden="true">·</span>' : ""}<span class="eng-effort">${esc(effortLabel)}</span>`);
    const tip = [engineName, modelName, modelId !== modelName ? modelId : "", effortLabel].filter(Boolean).join(" · ");
    const html = parts.length ? `<span class="${esc(cls)}" data-engine-kind="${esc(kind)}"${tip ? ` title="${esc(tip)}"` : ""}>${parts.join("")}</span>` : "";
    return { ...info, html, text: [modelName, effortLabel].filter(Boolean).join(" · "), tip };
  }
  const pluginCatalogByMachine = new Map();
  const pluginById = new Map();
  const pluginInFlight = new Map();
  const pluginGlyph = (p) => GLYPHS[pluginGlyphKey(p)];
  // A plugin's own mark: the one it names; for a mark that says nothing of its own, the engine it runs or is named for.
  function pluginGlyphKey(p) {
    const ic = String(p?.icon || "").trim().toLowerCase(), brand = inferBrandGlyphKey(ic);
    if (brand || ic === "code" || ic === "spark") return brand || ic;
    if (ic === "bot" || ic === "agent") return "agent";
    if (["", "terminal", "shell", "cpu", "plug"].includes(ic)) {
      const engine = inferBrandGlyphKey(p?.detect_as) || inferBrandGlyphKey(p?.id);
      if (engine) return engine;
    }
    return ic === "terminal" || ic === "shell" ? "shell" : "plugin";
  }
  function standalonePluginsFor(machine = "") {
    const rec = pluginCatalogByMachine.get(machine || "");
    if (!rec || !Array.isArray(rec.plugins)) return [];
    return rec.plugins.filter((p) => p && p.id && !p.builtin_override);
  }
  function builtinFileOverrideFor(canonKind, machine = "") {
    const rec = pluginCatalogByMachine.get(machine || "");
    if (!rec || !Array.isArray(rec.plugins)) return null;
    return rec.plugins.find((p) => p && p.builtin_override && p.id === canonKind) || null;
  }
  function pluginLabelOf(kind) {
    const p = pluginById.get(kind);
    return (p && p.label) || KIND_LABEL[kind] || kind || "";
  }
  async function loadAgentPlugins(machine = "", force = false) {
    const key = machine || "";
    const cached = pluginCatalogByMachine.get(key);
    if (!force && cached && Date.now() - cached.at < 30000) return cached;
    if (!force && pluginInFlight.has(key)) return pluginInFlight.get(key);
    const q = key ? "?" + new URLSearchParams({ machine: key }) : "";
    const req = api("/api/agent-plugins" + q).then((data) => {
      const rec = {
        dir: (data && data.dir) || "~/.calico/agents",
        plugins: Array.isArray(data?.plugins) ? data.plugins : [],
        errors: Array.isArray(data?.errors) ? data.errors : [],
        at: Date.now(),
      };
      pluginCatalogByMachine.set(key, rec);
      dropTranscriptKeyCaches();
      for (const p of rec.plugins) {
        if (p && p.id && !p.builtin_override) pluginById.set(p.id, p);
      }
      return rec;
    }).catch(() => cached || { dir: "~/.calico/agents", plugins: [], errors: [], at: 0 })
      .finally(() => { pluginInFlight.delete(key); });
    pluginInFlight.set(key, req);
    return req;
  }
  const STATUS_ZH = {
    idle: "空闲", working: "工作中", waiting: "在等后台任务", blocked: "等你确认", done: "已完成", error: "出错", retrying: "重试中", unknown: "运行中", shell: "终端",
    asleep: "休眠中", starting: "启动中", gone: "已退出", failed: "启动失败", compacting: "正在压缩",
  };
  const STATUS_LABEL = new Proxy(STATUS_ZH, {
    get(target, prop) {
      if (typeof prop !== "string" || !Object.prototype.hasOwnProperty.call(target, prop)) return target[prop];
      return tx("st." + prop, target[prop]);
    },
  });
  const ROUTER = "calico";
  // Map "done" to idle for the single Calico conversation view.
  const CALICO_STATUS_ZH = { asleep: "休眠中", starting: "正在唤醒", working: "在想…", blocked: "等你确认", failed: "出错了", dreaming: "在做梦…" };
  const SOURCE_ZH = { worker: "派出的 agent", chat: "对话", timer: "定时", system: "Calico" };
  const SOURCE_LABEL = new Proxy(SOURCE_ZH, {
    get(target, prop) {
      if (typeof prop !== "string" || !Object.prototype.hasOwnProperty.call(target, prop)) return target[prop];
      return tx("src." + prop, target[prop]);
    },
  });
  const calicoStatus = (s) => (Object.prototype.hasOwnProperty.call(CALICO_STATUS_ZH, s) ? tx("calico.st." + s, CALICO_STATUS_ZH[s]) : tx("calico.st.idle", "空闲"));
  const calicoDot = (s) => (s === "done" || s === "unknown" ? "idle" : s === "dreaming" ? "starting" : s || "asleep");
  // Side-list router avatar follows the active custom nickname avatar.
  function calicoGlyphHTML() {
    const src = calicoAvatarSrc();
    if (src === ICON_SRC) return GLYPHS.calico;
    return `<img src="${esc(src)}" alt="" style="width:20px;height:20px" class="av-bitmap">`;
  }
  const glyph = (v) => v.name === ROUTER ? calicoGlyphHTML() : !v.is_agent ? GLYPHS.shell : engineGlyph(v.kind);

  // ───────────────────────────── api (offer reload once on hub web version change)
  let webBuild = null;
  function noteBuild(v) {
    if (!v) return;
    if (webBuild === null) { webBuild = v; return; }
    if (v === webBuild || updateFlow.phase === "restarting" || document.getElementById("update-bar")) return;
    const bar = document.createElement("button");
    bar.id = "update-bar"; bar.type = "button"; bar.className = "toast";
    bar.innerHTML = `<span class="toast-msg">${esc(tx("common.updateReady", "Calico 有新版本"))}</span><span class="toast-act">${esc(tx("common.reload", "刷新"))}</span>`;
    bar.onclick = () => reloadForUpdate();
    document.body.append(bar);
  }
  let hubs = [];              // [{ key, name, url, token }], kept on this hub
  const remote = new Map();   // key -> a linked Hub's sessions (00a, 01's connectHub): { hub, es, online, raw, trusted, state, ext, hist, lists }
  const tagged = (v, k) => (v || "") + "!" + k;
  const hubMarks = (h) => ["!" + h.key, "%21" + h.key];
  const hubOf = (text) => hubs.find((h) => hubMarks(h).some((m) => text.includes(m))) || null;
  const untag = (text, h) => hubMarks(h).reduce((t, m) => t.split(m).join(""), text);
  // local: this hub's own data (e.g. projects), never routed by a "!peer" mark in free text.
  function routeReq(path, body, hub, local = false) {
    const b = body === undefined ? undefined : JSON.stringify(body);
    const h = local ? null : hub || hubOf(path + (b || ""));
    if (!h) return { url: path, body: b, hub: null };
    return { url: h.url + untag(path, h), body: b && untag(b, h), hub: h };
  }
  // Ids in a remote hub's answers get its tag, so follow-up requests route back.
  function tagIds(v, k, depth = 0) {
    if (depth > 3 || !v || typeof v !== "object") return v;
    if (Array.isArray(v)) return v.map((x) => tagIds(x, k, depth + 1));
    const out = { ...v };
    for (const f of ["pane_id", "workspace_id"]) if (typeof out[f] === "string" && out[f]) out[f] = tagged(out[f], k);
    if (typeof out.machine === "string") out.machine = tagged(out.machine, k);
    for (const [f, x] of Object.entries(out)) if (x && typeof x === "object") out[f] = tagIds(x, k, depth + 1);
    return out;
  }
  function timeoutSignal(ms) {
    if (!(ms > 0)) return { signal: undefined, clear() {} };
    if (typeof AbortSignal !== "undefined" && typeof AbortSignal.timeout === "function") {
      return { signal: AbortSignal.timeout(ms), clear() {} };
    }
    if (typeof AbortController !== "function") return { signal: undefined, clear() {} };
    const ctrl = new AbortController();
    const id = setTimeout(() => {
      const err = typeof DOMException === "function"
        ? new DOMException("Timed out", "TimeoutError")
        : Object.assign(new Error("Timed out"), { name: "TimeoutError" });
      ctrl.abort(err);
    }, ms);
    return { signal: ctrl.signal, clear: () => clearTimeout(id) };
  }
  const AUTH_TOKEN_KEY = "calico.authToken";
  const authBackup = {
    get() { try { return (localStorage.getItem(AUTH_TOKEN_KEY) || "").trim(); } catch { return ""; } },
    set(tok) {
      const v = String(tok || "").trim();
      try { if (v) localStorage.setItem(AUTH_TOKEN_KEY, v); else localStorage.removeItem(AUTH_TOKEN_KEY); } catch {}
    },
    clear() { try { localStorage.removeItem(AUTH_TOKEN_KEY); } catch {} },
  };
  // Local instant-paint snapshot cache state (bridged with web/cache.js).
  let hydratedFromCache = false;
  let cachePreAuth = false;
  let cacheTailFloorId = "";
  let cacheDeferredOlder = [];
  let cacheDeferredHasMore = false;
  function clearCacheTailDefer() {
    cacheTailFloorId = "";
    cacheDeferredOlder = [];
    cacheDeferredHasMore = false;
    if (typeof clearOlderChunkBuf === "function") clearOlderChunkBuf();
  }
  let liveSuperSynced = false;
  let liveSuperGen = 0;
  let loginSeq = 0;
  let userScrolledSinceCacheHydrate = false;
  let calicoUserGestureSinceHydrate = false;
  let cachedUnreadFirstId = "";
  let offlineBootPending = false;
  let lastHiddenAt = 0;
  let lastResumeRevalidateAt = 0;
  let resumeRevalidateInFlight = null;
  const RESUME_REVALIDATE_MS = 1500;
  const RESUME_SSE_RECYCLE_MS = 60000;
  function snapCacheOpts() {
    return { origin: location.origin, token: authBackup.get() };
  }
  function readSnapCache() {
    try { return window.__calicoCache?.read?.(snapCacheOpts()) || null; } catch { return null; }
  }
  function scheduleSnapCacheWrite() {
    if (!liveSuperSynced) return;
    try { window.__calicoCache?.scheduleWrite?.(() => ({ sup, state: localState }), snapCacheOpts()); } catch {}
  }
  function flushSnapCacheWrite() {
    if (!liveSuperSynced) return;
    try { window.__calicoCache?.flush?.(); } catch {}
  }
  function clearSnapCache() {
    try { window.__calicoCache?.clear?.(snapCacheOpts()); } catch {}
    if (typeof ncClearStored === "function") ncClearStored();
    if (typeof clearSidePluginsCache === "function") clearSidePluginsCache();
  }
  function resetCachedHydration() {
    if (!hydratedFromCache && !cachePreAuth) return;
    hydratedFromCache = false;
    cachePreAuth = false;
    clearCacheTailDefer();
    userScrolledSinceCacheHydrate = false;
    calicoUserGestureSinceHydrate = false;
    cachedUnreadFirstId = "";
    sup = { router: { status: "asleep" }, entries: [], workers: [], ended_worker_index: [], pending: [], topics: [], queued: 0 };
    older = [];
    olderMore = null;
    cancelOlderTrimTimer();
    stickyRenderedQuotes.clear();
    _lastRenderedSuperEntries = null;
    superBodyKey = "";
    superSig = "";
    const box = $("#super-thread");
    if (box) {
      box._calicoNodes = null;
      while (box.firstChild) box.removeChild(box.firstChild);
    }
    try { renderPendingBar({ skipJump: true }); } catch {}
  }
  let restoreInFlight = null;
  let restoreInFlightTok = "";
  function resetSessionRestoreInFlight() {
    restoreInFlight = null;
    restoreInFlightTok = "";
  }
  const isPageLoopback = () => ["127.0.0.1", "localhost", "::1", "[::1]"].includes(String(location.hostname || "").toLowerCase());
  async function readRespJSONSafe(res) {
    if (!res) return {};
    try {
      const target = typeof res.clone === "function" ? res.clone() : res;
      if (typeof target.text === "function") {
        const raw = await target.text();
        if (raw) { try { return JSON.parse(raw); } catch { return {}; } }
        return {};
      }
      if (typeof target.json === "function") {
        return (await target.json()) || {};
      }
    } catch {}
    return {};
  }
  function isNonJSONContentType(res) {
    const ct = String(res?.headers?.get?.("Content-Type") || "").trim().toLowerCase();
    return !!(ct && ct.includes("/") && !ct.includes("json"));
  }
  function parseJSONBody(res, raw) {
    if (!res || res.type === "opaqueredirect" || (res.status >= 300 && res.status < 400)) {
      return { ok: false, raw: raw || "", data: {} };
    }
    let data = {}, parsed = true;
    if (raw && raw.trim()) {
      try { data = JSON.parse(raw); } catch { parsed = false; }
    }
    const jsonOk = !isNonJSONContentType(res) && parsed && data !== null && typeof data === "object";
    return { ok: jsonOk, raw: raw || "", data: (data && typeof data === "object") ? data : {} };
  }
  async function readJSONResp(res) {
    if (!res || res.type === "opaqueredirect" || (res.status >= 300 && res.status < 400)) {
      return { ok: false, raw: "", data: {} };
    }
    if (typeof res.text === "function") {
      try { return parseJSONBody(res, await res.text()); } catch { return { ok: false, raw: "", data: {} }; }
    }
    if (typeof res.json === "function") {
      try {
        const data = (await res.json()) ?? {};
        const ok = !isNonJSONContentType(res) && data !== null && typeof data === "object";
        return { ok, raw: "", data: ok ? data : {} };
      } catch { return { ok: false, raw: "", data: {} }; }
    }
    return parseJSONBody(res, "");
  }
  // Strictly require the server's X-Calico-Auth header to classify genuine auth
  // rejections; headerless JSON 401/403 or gateway HTML/302 responses stay transient.
  function isLocalAuth401(res) {
    if (!res || res.status !== 401) return false;
    const hdr = String(res.headers?.get?.("X-Calico-Auth") || "").trim().toLowerCase();
    return hdr === "required" || hdr === "revoked";
  }
  function isCalicoLoginRevoked401(res) {
    if (!res || res.status !== 401) return false;
    const hdr = String(res.headers?.get?.("X-Calico-Auth") || "").trim().toLowerCase();
    return hdr === "revoked" || hdr === "required" || hdr === "invalid";
  }
  function isLocalAuth403(res) {
    if (!res || res.status !== 403) return false;
    const hdr = String(res.headers?.get?.("X-Calico-Auth") || "").trim().toLowerCase();
    return hdr === "owner_required" || hdr === "forbidden" || hdr === "required" || hdr === "revoked";
  }
  // ── this Hub out of reach, or a gateway in front of it that wants its own sign-in again
  // Whatever call runs into either throws the same words, so toast() knows them by their text: one notice however
  // many calls fail, gone once the Hub answers (hubAnswered).
  const hubLostText = () => tx("common.hubReconnecting", "暂时连不上 Hub，重连中…");
  const gatewayAuthText = () => tx("common.gatewayAuthExpired", "访问网关登录态已过期，请刷新页面恢复连接");
  const GW_RELOAD_AT_KEY = "calico.gwAuthReloadAt";
  function connToast(text) {
    if (text === hubLostText()) return { key: "hub-offline" };
    if (text !== gatewayAuthText()) return null;
    return { key: "gateway-auth", stay: 864e5, action: { label: tx("common.reloadNow", "立即刷新"), run: reloadForGatewayAuth } };
  }
  function hubAnswered() {
    dismissToastsWhere((el) => el.dataset?.toastKey === "hub-offline" || el.dataset?.toastKey === "gateway-auth");
  }
  const hubLostError = (cause) => Object.assign(new Error(hubLostText(), { cause }), { transient: true, hubLost: true });
  // An answer made on the way, not by this Hub (it signs its own with X-Calico-Web): the app proxy's (local_ui.go; one
  // older than its code says so in words) or a gateway's 502, 503 or 504.
  function isHubLost(res, data) {
    if (data?.code === "hub_unreachable" || /^连不上 hub/.test(data?.error || "")) return true;
    return res.status >= 502 && res.status <= 504 && !res.headers?.get?.("X-Calico-Web")
      && (!data?.error || /^(?:50[234]\b|bad gateway|service unavailable|gateway time-?out)/i.test(data.error));
  }
  // Whether it reached the Hub nobody can say (00b's deliveryOf, 12b's withdrawQueued): not transient, and no code, which
  // is the Hub's own word.
  const hubLostAnswer = (res, data) => Object.assign(new Error(hubLostText()), { status: res.status, data, hubLost: true });
  // A sign-in wall: a redirect or a page in an API's place, or a refusal that isn't this Hub's own.
  function isGatewayAuth(res, data) {
    if (res.type === "opaqueredirect" || (res.status >= 300 && res.status < 400 && res.status !== 304)) return true;
    if (res.ok) return isNonJSONContentType(res);
    if (res.status === 401) return !isLocalAuth401(res);
    return res.status === 403 && !isLocalAuth403(res) && [data?.error, data?.code].some((x) => /^(?:auth_required|login_required|unauthenticated)$/i.test(x || ""));
  }
  const gatewayAuthError = (res) => Object.assign(new Error(gatewayAuthText()), { status: res.status || 0, transient: true, gateway: true, gatewayAuth: true });
  function reloadForGatewayAuth() {
    flushSnapCacheWrite();
    (SIDE_PAGE ? parent : window).location.reload(); // a side chat's frame is let in with its page
  }
  // Only a page load gets past the wall. The page in front of the user, once it had the Hub's state, does it by
  // itself, once a minute at most and never over something unsent; else the notice offers it.
  function passGatewayAuth() {
    if (liveSuperSynced && !SIDE_PAGE && !SPLIT_PAGE && !document.hidden && navigator.onLine !== false && !hasUpdateDraft(false) && !document.querySelector("dialog[open]")) {
      try {
        if (Date.now() - Number(sessionStorage.getItem(GW_RELOAD_AT_KEY)) >= 60000) {
          sessionStorage.setItem(GW_RELOAD_AT_KEY, String(Date.now()));
          reloadForGatewayAuth();
          return true;
        }
      } catch {} // no memory of the last one: it could go on for ever
    }
    toast(gatewayAuthText(), "attn");
    return false;
  }
  // Signing in again got no answer: the call itself never ran.
  function signInLost() {
    setConnDotState(false);
    scheduleSessionAutoRecover();
    return Object.assign(hubLostError(), { status: 503 });
  }
  async function restoreSessionState() {
    const tok = authBackup.get();
    if (!tok && !isPageLoopback()) return "revoked";
    if (restoreInFlight && restoreInFlightTok === tok) return restoreInFlight;
    const p = (async () => {
      const t = timeoutSignal(tok ? 10000 : 8000);
      try {
        let tryLoopbackRestore = !tok && isPageLoopback();
        if (tok) {
          const res = await fetch("/api/login", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            credentials: "same-origin",
            body: JSON.stringify({ token: tok }),
            signal: t.signal,
          });
          const body = await readJSONResp(res);
          if (res.ok) return body.ok ? "ok" : "transient";
          if (isCalicoLoginRevoked401(res)) {
            if (authBackup.get() === tok) authBackup.clear();
            if (!isPageLoopback()) return "revoked";
            // Under loopback localUIProxy, stale localStorage authBackup must still
            // fall back to /api/local-ui/restore rather than kicking to the pair gate.
            tryLoopbackRestore = true;
          } else {
            // Non-Calico 401/403 (upstream proxy/SSO/WAF) or 5xx/429:
            // transient outage — preserve authBackup.
            return "transient";
          }
        }
        if (tryLoopbackRestore) {
          const res = await fetch("/api/local-ui/restore", {
            method: "POST",
            credentials: "same-origin",
            signal: t.signal,
          });
          const body = await readJSONResp(res);
          if (res.ok) return body.ok ? "ok" : "transient";
          if (res.status === 404 || res.status === 405) return "revoked";
          if (isCalicoLoginRevoked401(res) || isLocalAuth403(res)) {
            return "revoked";
          }
          return "transient";
        }
        return "revoked";
      } catch {
        // Network error / timeout / hub restart — preserve authBackup.
        return "transient";
      } finally {
        t.clear();
        if (restoreInFlight === p) {
          restoreInFlight = null;
          restoreInFlightTok = "";
        }
      }
    })();
    restoreInFlight = p;
    restoreInFlightTok = tok;
    return p;
  }
  async function restoreSession() {
    return (await restoreSessionState()) === "ok";
  }
  // A same-origin API never redirects: one that does is a gateway's (following it would fail as cross-origin).
  async function authFetch(url, init, isRemoteHub = false) {
    if (isRemoteHub) return fetch(url, init);
    const ask = () => fetch(url, { redirect: "manual", ...init }).catch((err) => { throw err?.name === "TypeError" ? hubLostError(err) : err; });
    let res = await ask();
    if (isLocalAuth401(res)) {
      const st = await restoreSessionState();
      if (st === "ok") res = await ask();
      else if (st === "transient") throw signInLost();
    }
    if (!res.ok) {
      const data = await readRespJSONSafe(res);
      if (isGatewayAuth(res, data)) throw gatewayAuthError(res);
      if (isHubLost(res, data)) throw hubLostAnswer(res, data);
    }
    if (isLocalAuth401(res) || isLocalAuth403(res)) clearSnapCache();
    hubAnswered();
    return res;
  }
  const apiEtags = new Map();
  const API_NOT_MODIFIED = Object.freeze({ _notModified: true });
  // Unified live snapshot receiver state for /api/super + SSE "super",
  // /api/state + SSE "state"/"state_delta", and this Hub's sidebar lists.
  // Every REST fetch mints a monotonic client request
  // sequence paired with the channel's SSE generation and current loginSeq;
  // payload + ETag commit atomically only if no newer SSE frame, newer REST
  // response, or login reset landed in between.
  const snapshotChannels = {
    super: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
    state: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
    external: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
    history: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
    sidebar: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
  };
  let snapshotSseConnSeq = 0;
  let snapshotActiveSseConnId = 0;
  const restSnapshotTickets = new WeakMap();
  const SNAPSHOT_PATHS = { "/api/super": "super", "/api/state": "state", "/api/external": "external", "/api/history": "history" };
  function snapshotKindForApi(path, method, isRemoteHub, etagKey) {
    if (isRemoteHub || method !== "GET") return "";
    if (Object.hasOwn(snapshotChannels, etagKey)) return etagKey;
    return Object.hasOwn(SNAPSHOT_PATHS, path) ? SNAPSHOT_PATHS[path] : "";
  }
  function beginSnapshotRestRequest(kind) {
    const ch = snapshotChannels[kind];
    if (!ch) return null;
    return {
      kind,
      source: "rest",
      reqSeq: ++ch.reqSeq,
      sseGen: ch.sseGen,
      loginSeq,
      etag: "",
      hasEtag: false,
    };
  }
  function attachSnapshotRestResponse(ticket, data, etag) {
    if (!ticket) return;
    const clean = typeof etag === "string" ? etag.trim() : "";
    ticket.etag = clean;
    ticket.hasEtag = !!clean;
    if (data && typeof data === "object") {
      restSnapshotTickets.set(data, ticket);
    }
  }
  function getSnapshotRestTicket(kind, payload) {
    if (!payload || typeof payload !== "object") return null;
    const ticket = restSnapshotTickets.get(payload) || null;
    if (!ticket || (kind && ticket.kind !== kind)) return null;
    return ticket;
  }
  function isSnapshotRestTicketFresh(kind, ticket) {
    const ch = snapshotChannels[kind];
    if (!ch || !ticket || ticket.kind !== kind) return false;
    if (ticket.loginSeq !== loginSeq) return false;
    if (ticket.sseGen !== ch.sseGen) return false;
    if (ticket.reqSeq <= ch.appliedReqSeq) return false;
    return true;
  }
  function commitSnapshotEtag(kind, etag, isTransport) {
    const clean = typeof etag === "string" ? etag.trim() : "";
    if (clean) {
      apiEtags.set(kind, clean);
    } else if (isTransport) {
      apiEtags.delete(kind);
    }
  }
  function commitSnapshotChannel(kind, meta = {}) {
    const ch = snapshotChannels[kind];
    if (!ch) return;
    const src = meta.source || "direct";
    if (src === "sse") {
      ch.sseGen++;
      ch.appliedReqSeq = ch.reqSeq;
      ch.lastAppliedSource = "sse";
      commitSnapshotEtag(kind, meta.etag, true);
      return;
    }
    if (src === "rest" && meta.ticket) {
      if (meta.ticket.reqSeq > ch.appliedReqSeq) ch.appliedReqSeq = meta.ticket.reqSeq;
      ch.lastAppliedSource = "rest";
      commitSnapshotEtag(kind, meta.ticket.etag, true);
      return;
    }
    if (!meta.hydrating) {
      ch.appliedReqSeq = ch.reqSeq;
      ch.lastAppliedSource = "direct";
    }
    commitSnapshotEtag(kind, meta.etag, false);
  }
  function commitSnapshotRestTicket(kind, ticket) {
    if (!ticket) return;
    commitSnapshotChannel(kind, { source: "rest", ticket });
  }
  function acknowledgeSameSseSnapshot(kind, opts = {}) {
    const ch = snapshotChannels[kind];
    if (!ch) return false;
    if (opts.sseConnId && opts.sseConnId !== snapshotActiveSseConnId) return false;
    if (typeof opts.loginSeq === "number" && opts.loginSeq !== loginSeq) return false;
    ch.sseGen++;
    ch.appliedReqSeq = ch.reqSeq;
    ch.lastAppliedSource = "sse";
    const clean = typeof opts.etag === "string" ? opts.etag.trim() : "";
    if (clean) apiEtags.set(kind, clean);
    return true;
  }
  function openSnapshotSseConnection() {
    snapshotActiveSseConnId = ++snapshotSseConnSeq;
    return snapshotActiveSseConnId;
  }
  function resetSnapshotReceiver() {
    snapshotActiveSseConnId = ++snapshotSseConnSeq;
    for (const [kind, ch] of Object.entries(snapshotChannels)) {
      ch.appliedReqSeq = ch.reqSeq;
      ch.sseGen++;
      ch.lastAppliedSource = "";
      apiEtags.delete(kind);
    }
  }
  function getSnapshotReceiverState() {
    return {
      activeSseConnId: snapshotActiveSseConnId,
      loginSeq,
      super: { ...snapshotChannels.super, etag: apiEtags.get("super") || "" },
      state: { ...snapshotChannels.state, etag: apiEtags.get("state") || "" },
    };
  }
  async function api(path, opts = {}) {
    // opts.peer: the linked Hub a session command names (00b), path and body already as that Hub has them.
    const r = opts.peer ? { url: opts.peer.url + path, body: JSON.stringify(opts.body), hub: opts.peer } : routeReq(path, opts.body, opts.hub, !!opts.local);
    const method = (opts.method || (opts.body ? "POST" : "GET")).toUpperCase();
    // opts.headers: a session command's own (00b's X-Calico-Operation), the same again once signed in after a 401.
    const headers = { ...(opts.body ? { "Content-Type": "application/json" } : {}), ...opts.headers };
    if (r.hub) headers.Authorization = "Bearer " + r.hub.token;
    const etagKey = !r.hub && method === "GET" && opts.etagKey ? String(opts.etagKey) : "";
    const snapKind = snapshotKindForApi(path, method, !!r.hub, etagKey);
    const snapTicket = snapKind ? beginSnapshotRestRequest(snapKind) : null;
    // This page's own session lists come versioned (00a); other Hubs are asked as any client asks.
    if (snapKind && snapKind !== "super") headers["X-Calico-Sessions"] = "1";
    const etag = etagKey && apiEtags.get(etagKey);
    // A list conditional is valid only with the exact snapshot that earned it.
    // Keep the request's own base even if another response lands in between.
    if (etag && (opts.listBase === undefined || getSnapshotRestTicket(snapKind, opts.listBase)?.etag === etag)) {
      headers["If-None-Match"] = etag;
      if (opts.listBase) headers["X-Calico-Session-Delta"] = "1";
    }
    const t = timeoutSignal(opts.timeout);
    let signal = t.signal;
    let combinedAbort = null;
    const aborted = (cause) => Object.assign(new Error("aborted", { cause }), { name: "AbortError", aborted: true });
    if (opts.signal) {
      if (opts.signal.aborted) {
        t.clear();
        throw aborted();
      }
      // Without a timeout, pass the signal through to the body as well as the headers.
      if (t.signal && typeof AbortController !== "undefined") {
        const ac = new AbortController();
        const onExt = () => ac.abort(opts.signal.reason);
        const onTmo = () => ac.abort(t.signal.reason);
        opts.signal.addEventListener("abort", onExt, { once: true });
        t.signal.addEventListener("abort", onTmo, { once: true });
        signal = ac.signal;
        combinedAbort = () => {
          opts.signal.removeEventListener("abort", onExt);
          t.signal.removeEventListener("abort", onTmo);
        };
      } else {
        signal = opts.signal;
      }
    }
    let res;
    try {
      // A request started by the page still goes through the usual response
      // and login checks. A retry after restoring the cookie must go to the Hub.
      if (opts.preload && !opts._retried) res = await opts.preload;
      if (!res) res = await fetch(r.url, {
        method,
        headers, body: r.body,
        credentials: r.hub ? "omit" : "same-origin",
        ...(opts.keepalive ? { keepalive: true } : {}),
        ...(opts.priority ? { priority: opts.priority } : {}),
        ...(r.hub ? {} : { redirect: "manual" }),
        signal,
      });
    } catch (err) {
      if (opts.signal?.aborted) throw aborted(err);
      if (err?.name === "TimeoutError" || err?.name === "AbortError") {
        const e = new Error(opts.timeoutMessage || tx("common.networkTimeout", "请求超时，请检查网络后重试"), { cause: err });
        e.transient = true;
        throw e;
      }
      const e = r.hub ? Object.assign(new Error(tx("common.networkLost", "网络连接中断，请检查服务是否在线后重试"), { cause: err }), { transient: true }) : hubLostError(err);
      if (opts.networkMessage) e.message = opts.networkMessage;
      throw e;
    } finally {
      if (combinedAbort) combinedAbort();
      t.clear();
    }
    if (!r.hub) noteBuild(res.headers?.get?.("X-Calico-Web"));
    if (res.status === 304 && etagKey) {
      hubAnswered();
      // A newer revalidation also supersedes older in-flight list reads.
      if (opts.listBase && etag === apiEtags.get(etagKey) && isSnapshotRestTicketFresh(snapKind, snapTicket)) {
        attachSnapshotRestResponse(snapTicket, null, etag);
        commitSnapshotRestTicket(snapKind, snapTicket);
      }
      return API_NOT_MODIFIED;
    }
    let raw = "", data = {}, jsonOk = false;
    if (typeof res.text === "function") {
      raw = await res.text().catch((err) => {
        if (opts.signal?.aborted) throw aborted(err);
        throw r.hub ? err : Object.assign(hubLostError(err), { transient: false }); // cut off halfway: it ran
      });
      const parsed = parseJSONBody(res, raw);
      data = parsed.data;
      jsonOk = parsed.ok;
    } else if (typeof res.json === "function") {
      try {
        const j = await res.json();
        data = j && typeof j === "object" ? j : {};
        jsonOk = !isNonJSONContentType(res) && j !== null && typeof j === "object";
      } catch {}
    } else {
      jsonOk = !isNonJSONContentType(res);
    }
    if (res.status === 401) {
      if (r.hub) throw Object.assign(new Error(tx("common.remoteHubUnauth", "{name} 不认这个浏览器了，在「设备」里重新添加它", { name: r.hub.name })), { status: 401 });
      if (isLocalAuth401(res)) {
        if (!opts._retried) {
          const st = await restoreSessionState();
          if (st === "ok") {
            return api(path, { ...opts, _retried: true });
          }
          if (st === "transient") throw signInLost();
        }
        clearSnapCache();
        showLogin();
        const err = new Error("unauthorized");
        err.status = 401;
        err.authRevoked = true;
        throw err;
      }
    }
    if (res.status === 403 && !r.hub && isLocalAuth403(res)) {
      clearSnapCache();
      if (cachePreAuth || path === "/api/session" || (hydratedFromCache && !liveSuperSynced && (path === "/api/super" || path === "/api/state"))) {
        showLogin();
        throw new Error("forbidden");
      }
    }
    if (!r.hub) {
      const err = isGatewayAuth(res, data) ? gatewayAuthError(res) : isHubLost(res, data) ? hubLostAnswer(res, data) : null;
      if (err) throw opts.networkMessage ? Object.assign(err, { message: opts.networkMessage }) : err;
      hubAnswered();
    }
    if (res.type === "opaqueredirect" || (res.status >= 300 && res.status < 400) || (res.ok && !jsonOk)) {
      const err = new Error(opts.networkMessage || tx("common.networkLost", "网络连接中断，请检查服务是否在线后重试"));
      err.status = res.status;
      err.transient = true;
      err.gateway = true;
      throw err;
    }
    if (method === "POST" && data?.backend) data = liveSessionView(data);
    if (!res.ok) {
      const fallback = raw && !/^\s*</.test(raw) ? raw.trim().slice(0, 240) : "";
      const err = new Error(data.error || fallback || res.statusText || `HTTP ${res.status}`);
      err.status = res.status;
      if (!r.hub && (res.status === 401 || (res.status === 403 && !isLocalAuth403(res)))) {
        err.transient = true;
      }
      if (data && typeof data.code === "string") err.code = data.code;
      err.data = data;
      throw err;
    }
    if (snapTicket) {
      if (opts.listBase !== undefined && Object.hasOwn(data, "patch")) {
        data = applyListDelta(snapKind, opts.listBase, data);
        if (!data) {
          // Retry once, whole, unless another request has already taken over.
          if (opts.listBase && snapTicket.reqSeq === snapshotChannels[snapKind].reqSeq && isSnapshotRestTicketFresh(snapKind, snapTicket)) {
            return api(path, { ...opts, listBase: null });
          }
          throw new Error("Invalid session list delta");
        }
      }
      attachSnapshotRestResponse(snapTicket, data, res.headers?.get?.("ETag") || "");
    } else if (etagKey) {
      const et = res.headers?.get?.("ETag");
      if (et) apiEtags.set(etagKey, et);
    }
    if (!r.hub && method !== "GET" && (String(path).startsWith("/api/super/") || String(path).startsWith("/api/memory/"))) {
      // These immutable bases are revalidated on every read, including right
      // after an archive or a move. Other views may have been edited in place.
      for (const key of apiEtags.keys()) if (key !== "external" && key !== "history" && key !== "sidebar") apiEtags.delete(key);
    }
    return r.hub ? tagIds(data, r.hub.key) : data;
  }
  // A Hub's /api/events through sse-worker.js, one connection for all tabs. It answers as the
  // EventSource it stands for, one handler a type, and is one where tabs can't share: no SharedWorker,
  // its script not loaded, or a phone (one page, whose browser suspends workers).
  function openEvents(url, superTag = "") {
    const direct = () => new EventSource(superTag ? url + (url.includes("?") ? "&" : "?") + "super_etag=" + encodeURIComponent(superTag) : url);
    if (typeof SharedWorker !== "function" || !matchMedia("(pointer: fine)").matches) return direct();
    const heard = {};
    let own = null, closed = false;
    const hear = (m) => {
      if (closed) return;
      if (m.type === "open") { es.readyState = 1; es.onopen?.(m); }
      else if (m.type === "error") { es.readyState = own ? own.readyState : m.state; es.onerror?.(m); }
      else heard[m.type]?.(m);
    };
    const worker = new SharedWorker(lazyAssetUrl("sse-worker.js", 'script[src*="app.js"]', "app.js"), "calico-events");
    const es = {
      readyState: 0, onopen: null, onerror: null,
      addEventListener(type, fn) { heard[type] = fn; },
      close() {
        if (closed) return;
        closed = true;
        es.readyState = 2;
        removeEventListener("pagehide", leave);
        removeEventListener("pageshow", back);
        if (own) own.close();
        else leave();
      },
    };
    // A page put away hears nothing meanwhile; one brought back (bfcache) joins again.
    const leave = () => worker.port.postMessage({}), join = (tag) => worker.port.postMessage({ url, tag });
    const back = (e) => { if (e.persisted && !own) join(""); };
    worker.port.onmessage = (e) => hear(e.data);
    worker.onerror = () => {
      if (closed || own) return;
      own = direct();
      own.onopen = own.onerror = hear;
      for (const type in heard) own.addEventListener(type, hear);
    };
    addEventListener("pagehide", leave);
    addEventListener("pageshow", back);
    join(superTag);
    return es;
  }
  // EventSource can't set headers: a remote hub takes its token in the URL.
  function openES(path, hub) {
    const r = routeReq(path, undefined, hub), url = !r.hub ? path : r.url + (r.url.includes("?") ? "&" : "?") + "access_token=" + encodeURIComponent(r.hub.token);
    return path === "/api/events" ? openEvents(url) : new EventSource(url);
  }
  const paneURL = (id, rest) => `/api/panes/${encodeURIComponent(id)}/${rest}`;
  const hasNativePopover = typeof HTMLElement !== "undefined" && Object.hasOwn(HTMLElement.prototype, "popover");
  function initManualPopover(el) {
    if (hasNativePopover && el && typeof el.setAttribute === "function") {
      el.setAttribute("popover", "manual");
    }
  }
  function isPopoverShown(el) {
    if (!el) return false;
    try { return !!el.matches?.(":popover-open"); } catch { return false; }
  }
  function showManualPopover(el) {
    if (!el) return;
    el.hidden = false;
    if (hasNativePopover && typeof el.showPopover === "function") {
      try {
        if (!isPopoverShown(el)) el.showPopover();
      } catch {}
    }
  }
  function hideManualPopover(el) {
    if (!el) return;
    if (hasNativePopover && typeof el.hidePopover === "function") {
      try {
        if (isPopoverShown(el)) el.hidePopover();
      } catch {}
    }
    el.hidden = true;
  }
  function isPopoverOpen(pop) {
    return !!(pop && (pop.matches?.(":popover-open") || pop.classList?.contains(":popover-open")));
  }
  // Generic popover close-pin primitives: freeze an anchored popover at its
  // last open viewport rect during close fade-out so it stays in place instead
  // of snapping to (0, 0) once its anchor tears down.
  function releasePopoverClosePin(pop) {
    const pin = pop?._closePin;
    if (!pin) return;
    pop._closePin = null;
    clearTimeout(pin.timer);
    try { pop.removeEventListener("transitionend", pin.onEnd); } catch {}
    const s = pop.style;
    for (const [key, value] of Object.entries(pin.prev)) {
      try {
        if (value === "") s.removeProperty(key);
        else s.setProperty(key, value);
      } catch {}
    }
  }
  function pinPopoverForClose(pop) {
    if (!pop?.style || pop._closePin || pop._skipClosePin) return;
    let rect = null;
    try { rect = pop.getBoundingClientRect(); } catch {}
    const lastRect = pop._lastOpenRect;
    const looksSnappedToOrigin = rect && rect.left <= 1 && rect.top <= 1 && lastRect && (lastRect.left > 8 || lastRect.top > 8);
    if (!rect || (!rect.width && !rect.height) || looksSnappedToOrigin) {
      rect = lastRect || rect;
    }
    if (!rect || (!rect.width && !rect.height)) return;
    const s = pop.style;
    const prev = {
      position: s.getPropertyValue("position"),
      left: s.getPropertyValue("left"),
      top: s.getPropertyValue("top"),
      right: s.getPropertyValue("right"),
      bottom: s.getPropertyValue("bottom"),
      margin: s.getPropertyValue("margin"),
      width: s.getPropertyValue("width"),
      "min-width": s.getPropertyValue("min-width"),
      "max-width": s.getPropertyValue("max-width"),
      "position-area": s.getPropertyValue("position-area"),
      "position-anchor": s.getPropertyValue("position-anchor"),
    };
    s.setProperty("position", "fixed");
    s.setProperty("left", `${Math.round(rect.left)}px`);
    s.setProperty("top", `${Math.round(rect.top)}px`);
    s.setProperty("right", "auto");
    s.setProperty("bottom", "auto");
    s.setProperty("margin", "0");
    if (rect.width) {
      s.setProperty("width", `${Math.round(rect.width)}px`);
      s.setProperty("min-width", `${Math.round(rect.width)}px`);
    }
    s.setProperty("position-area", "none");
    s.setProperty("position-anchor", "auto");
    // Match the safety window to the actual (possibly slowed/tested) fade.
    let maxDur = 160;
    try {
      for (const part of getComputedStyle(pop).transitionDuration.split(",")) {
        const ms = parseFloat(part) * (part.includes("ms") ? 1 : 1000);
        if (Number.isFinite(ms)) maxDur = Math.max(maxDur, ms);
      }
    } catch {}
    const pin = { prev, timer: 0, onEnd: null };
    pin.onEnd = (ev) => {
      if (ev.target !== pop) return;
      if (ev.propertyName === "display" || ev.propertyName === "overlay") {
        releasePopoverClosePin(pop);
      } else if (ev.propertyName === "opacity") {
        // Clear fixed insets one frame after opacity hits 0.
        requestAnimationFrame(() => {
          if (pop._closePin === pin && !isPopoverOpen(pop)) releasePopoverClosePin(pop);
        });
      }
    };
    pop.addEventListener("transitionend", pin.onEnd);
    pin.timer = setTimeout(() => releasePopoverClosePin(pop), Math.min(2600, maxDur + 180));
    pop._closePin = pin;
  }
  // Run pinPopoverForClose() synchronously before hidePopover(), since toggle is dispatched async.
  function guardPopoverClosePin(pop) {
    if (!pop || pop.__closePinGuarded || typeof pop.hidePopover !== "function") return;
    pop.__closePinGuarded = true;
    const nativeHidePopover = pop.hidePopover;
    pop.hidePopover = function guardedHidePopover(...args) {
      try { pinPopoverForClose(pop); } catch {}
      return nativeHidePopover.apply(this, args);
    };
  }
  guardPopoverClosePin($("#wd-more-menu"));
  guardPopoverClosePin($("#wd-topic-menu"));
  function syncOverlayLayer(pop, back, { showPop, showBack, host }) {
    const targetHost = host || document.body;
    if (showPop) {
      if (pop.parentNode !== targetHost) {
        hideManualPopover(pop);
        hideManualPopover(back);
        targetHost.append(back, pop);
      }
      if (showBack) {
        if (hasNativePopover && isPopoverShown(pop) && !isPopoverShown(back)) {
          hideManualPopover(pop);
        }
        showManualPopover(back);
      } else {
        hideManualPopover(back);
      }
      showManualPopover(pop);
    } else {
      hideManualPopover(pop);
      hideManualPopover(back);
      if (document.body && pop.parentNode && pop.parentNode !== document.body) {
        // Reparenting cancels a top-layer transition. An interrupted exit must never
        // pull a reopened picker (possibly in another dialog) out of its new host.
        const owner = pop.parentNode;
        // Inline directory fields live inside the form without a backdrop or a popover.
        const exit = back.parentNode === owner && pop.getAnimations?.().find((a) => a.transitionProperty === "display");
        if (!exit) document.body.append(back, pop);
        else {
          const restore = () => {
            if (pop.hidden && pop.parentNode === owner && back.parentNode === owner) document.body.append(back, pop);
          };
          exit.finished.then(restore, restore);
        }
      }
    }
  }
  let overlayAnimRAF = 0;
  function cancelOverlayAnimTrack() {
    if (overlayAnimRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(overlayAnimRAF);
    }
    overlayAnimRAF = 0;
  }
  function trackOverlayDuringDialogAnim(dialog, repositionFn) {
    cancelOverlayAnimTrack();
    if (!dialog || typeof requestAnimationFrame !== "function") return;
    const isAnimating = () => {
      try {
        if (typeof dialog.getAnimations === "function" && dialog.getAnimations().some((a) => a.playState === "running")) {
          return true;
        }
        const tf = typeof getComputedStyle === "function" ? getComputedStyle(dialog).transform : "none";
        return !!tf && tf !== "none";
      } catch {
        return false;
      }
    };
    if (!isAnimating()) return;
    const deadline = (typeof performance !== "undefined" ? performance.now() : Date.now()) + 400;
    const tick = () => {
      overlayAnimRAF = 0;
      repositionFn();
      const now = typeof performance !== "undefined" ? performance.now() : Date.now();
      if (now < deadline && isAnimating()) {
        overlayAnimRAF = requestAnimationFrame(tick);
      } else {
        overlayAnimRAF = requestAnimationFrame(() => {
          overlayAnimRAF = 0;
          repositionFn();
        });
      }
    };
    overlayAnimRAF = requestAnimationFrame(tick);
  }
  function supportsNativeAnchorPositioning(opts = {}) {
    try {
      if (typeof CSS === "undefined" || typeof CSS.supports !== "function") return false;
      const hasArea = CSS.supports("position-area: block-end") || CSS.supports("position-area", "block-end");
      if (!hasArea) return false;
      if (opts.anchorSize) return !!CSS.supports("width: anchor-size(width)");
      return true;
    } catch {
      return false;
    }
  }
  function setPopoverStyle(style, prop, val, cssProp = prop) {
    if (!style) return;
    if (val === "" || val == null) {
      if (typeof style.removeProperty === "function") {
        try { style.removeProperty(cssProp); } catch {}
      }
      try { if (style[prop]) style[prop] = ""; } catch {}
      return;
    }
    const str = String(val);
    if (typeof style.setProperty === "function") {
      try { style.setProperty(cssProp, str); } catch {}
    }
    try { if (style[prop] !== str) style[prop] = str; } catch {}
  }
  function clearPopoverAnchorStyles(pop, props = ["left", "right", "top", "bottom", "width", "min-width", "max-width", "max-height"]) {
    if (!pop?.style || pop._closePin) return;
    const camelMap = { "min-width": "minWidth", "max-width": "maxWidth", "max-height": "maxHeight" };
    for (const k of props) {
      setPopoverStyle(pop.style, camelMap[k] || k, "", k);
    }
  }
  // Unified viewport-aware floating popover anchor primitive.
  // Keeps Top Layer / popover="auto" / <dialog> popover="manual" ownership on callers
  // while centralizing viewport metrics, edge clamping, vertical flip, and sizing.
  function anchorPopover(pop, anchorEl, opts = {}) {
    if (!pop || !anchorEl) return null;
    if (opts.checkNativeAnchor) {
      const needSize = opts.checkNativeAnchor === "area+size";
      if (supportsNativeAnchorPositioning({ anchorSize: needSize })) {
        if (opts.clearOnNative) clearPopoverAnchorStyles(pop, opts.clearOnNative);
        return { native: true };
      }
    }
    const r = opts.anchorRect || (typeof anchorEl.getBoundingClientRect === "function" ? anchorEl.getBoundingClientRect() : null);
    if (!r || (opts.requireAnchorWidth && !r.width)) return null;
    const style = pop.style;
    if (opts.fixed) setPopoverStyle(style, "position", "fixed");
    const margin = opts.margin ?? 8;
    const vMargin = opts.vMargin ?? margin;
    const gap = opts.gap ?? 6;
    const vv = opts.useVisualViewport ? window.visualViewport : null;
    const fallbackVW = opts.fallbackVW ?? 1280;
    const fallbackVH = opts.fallbackVH ?? 800;
    const vw = opts.useVisualViewport
      ? (document.documentElement?.clientWidth || innerWidth || fallbackVW)
      : (window.innerWidth || document.documentElement?.clientWidth || fallbackVW);
    const vh = opts.useVisualViewport
      ? (vv ? vv.height : (innerHeight || fallbackVH))
      : (window.innerHeight || document.documentElement?.clientHeight || fallbackVH);
    const vtop = vv ? vv.offsetTop : 0;
    const layoutH = document.documentElement?.clientHeight || innerHeight || vh;

    if (opts.matchTriggerWidth) {
      const w = Math.min(Math.round(r.width), vw - margin * 2);
      setPopoverStyle(style, "width", `${w}px`);
      setPopoverStyle(style, "minWidth", `${w}px`, "min-width");
      setPopoverStyle(style, "maxWidth", `${w}px`, "max-width");
    } else {
      if (opts.clearWidthProps) clearPopoverAnchorStyles(pop, ["width", "min-width", "max-width"]);
      if (opts.width != null) setPopoverStyle(style, "width", `${Math.round(opts.width)}px`);
      if (opts.minWidth != null) setPopoverStyle(style, "minWidth", `${Math.round(opts.minWidth)}px`, "min-width");
      if (opts.maxWidth != null) setPopoverStyle(style, "maxWidth", `${Math.round(opts.maxWidth)}px`, "max-width");
    }
    if (opts.resetOppositeAxis) {
      setPopoverStyle(style, "right", "auto");
      setPopoverStyle(style, "bottom", "auto");
    }

    if (opts.maxHeight) {
      const below = Math.max(0, vh - (r.bottom - vtop) - vMargin);
      const above = Math.max(0, (r.top - vtop) - vMargin);
      const openBelow = below >= opts.maxHeight.preferBelow || below >= above;
      const avail = Math.min(opts.maxHeight.max, Math.max(opts.maxHeight.min, (openBelow ? below : above) - gap));
      setPopoverStyle(style, "maxHeight", `${Math.round(avail)}px`, "max-height");
      const w = opts.width != null ? opts.width : (pop.offsetWidth || opts.estWidth || 0);
      const h = Math.min(pop.offsetHeight || avail, avail);
      const left = Math.min(Math.max(margin, opts.align === "end" ? r.right - w : r.left), vw - w - margin);
      setPopoverStyle(style, "left", `${Math.round(left)}px`);
      const originX = Math.max(0, Math.min(w, r.left + r.width / 2 - left));
      setPopoverStyle(style, "transformOrigin", Math.round(originX) + "px " + (openBelow ? "top" : "bottom"), "transform-origin");
      if (openBelow) {
        setPopoverStyle(style, "top", `${Math.round(r.bottom + gap)}px`);
        setPopoverStyle(style, "bottom", "auto");
      } else if (opts.aboveMode === "bottom") {
        setPopoverStyle(style, "top", "auto");
        setPopoverStyle(style, "bottom", `${Math.round(layoutH - r.top + gap)}px`);
      } else {
        setPopoverStyle(style, "top", `${Math.max(margin, Math.round(r.top - h - gap))}px`);
        setPopoverStyle(style, "bottom", "auto");
      }
      return { placement: openBelow ? "bottom" : "top", left: Math.round(left), maxHeight: Math.round(avail) };
    }

    const pr = opts.measureRect && typeof pop.getBoundingClientRect === "function" ? pop.getBoundingClientRect() : null;
    const rawW = (pr && pr.width) || pop.offsetWidth || (opts.matchTriggerWidth ? r.width : (opts.estWidth || 0));
    const rawH = (pr && pr.height) || pop.offsetHeight || opts.estHeight || 0;
    const pw = opts.capWidthMargin != null ? Math.min(rawW, vw - opts.capWidthMargin) : rawW;
    const ph = opts.capHeightMargin != null ? Math.min(rawH, vh - opts.capHeightMargin) : rawH;

    let placedAbove = false;
    let top;
    if (opts.placement === "top") {
      if (r.top - ph - gap < margin) {
        top = Math.min(vh - ph - margin, r.bottom + gap);
        placedAbove = false;
      } else {
        top = r.top - ph - gap;
        placedAbove = true;
      }
    } else {
      top = r.bottom + gap;
      if (top + ph > vh - margin && r.top - gap - ph >= margin) {
        top = r.top - ph - gap;
        placedAbove = true;
      } else if (opts.clampTop !== false) {
        top = Math.max(margin, Math.min(top, vh - ph - margin));
      }
    }
    if (opts.clampTop === true && opts.placement !== "top" && placedAbove) {
      top = Math.max(margin, Math.min(top, vh - ph - margin));
    }

    if (opts.transformOrigin) {
      const edge = opts.align === "end" ? "right" : "left";
      setPopoverStyle(style, "transformOrigin", (placedAbove ? "bottom " : "top ") + edge, "transform-origin");
    }

    if (opts.align === "right-inset") {
      const right = Math.max(margin, Math.round(vw - r.right));
      setPopoverStyle(style, "left", "auto");
      setPopoverStyle(style, "right", `${right}px`);
      setPopoverStyle(style, "top", `${Math.round(top)}px`);
      return { placement: placedAbove ? "top" : "bottom", right, top: Math.round(top) };
    }

    let left = opts.align === "end" ? (r.right - pw) : r.left;
    left = Math.max(margin, Math.min(left, vw - pw - margin));
    setPopoverStyle(style, "left", `${Math.round(left)}px`);
    setPopoverStyle(style, "top", `${Math.round(top)}px`);
    return { placement: placedAbove ? "top" : "bottom", left: Math.round(left), top: Math.round(top) };
  }

  function anchorVisibleInViewport(el, rect) {
    if (!rect || !rect.width || !rect.height) return false;
    const vv = window.visualViewport;
    const vh = vv ? vv.height : innerHeight;
    const vtop = vv ? vv.offsetTop : 0;
    if (rect.bottom <= vtop + 2 || rect.top >= vtop + vh - 2) return false;
    const scroller = el?.closest?.(".sheet-body, .tm-sheet-body, .int-sheet-body, .mem-io-body");
    if (scroller) {
      const sr = scroller.getBoundingClientRect();
      if (sr.height > 0 && (rect.bottom <= sr.top + 2 || rect.top >= sr.bottom - 2)) return false;
    }
    return true;
  }

  const pickPop = document.createElement("div");
  pickPop.className = "pick-pop"; pickPop.hidden = true; pickPop.setAttribute("role", "listbox");
  initManualPopover(pickPop);
  const pickBack = document.createElement("div");
  pickBack.className = "pick-back"; pickBack.hidden = true;
  initManualPopover(pickBack);
  document.body.append(pickBack, pickPop);
  let pickOpen = null;
  const optIcon = (o) => o.dataset.glyph ? `<span class="pi" aria-hidden="true">${engineGlyph(o.dataset.glyph)}</span>`
    : o.dataset.dot ? `<span class="pi" aria-hidden="true"><span class="dot ${esc(o.dataset.dot)}"></span></span>` : "";
  function syncPick(sel) {
    const b = sel._pick;
    if (!b) return;
    const o = sel.selectedOptions?.[0];
    b.querySelector(".pv").innerHTML = o ? optIcon(o) + `<span class="pt">${esc(o.dataset?.short || o.textContent)}</span>` : "";
    b.disabled = sel.disabled;
    b.hidden = sel.hidden;
  }
  function enhance(sel) {
    if (sel._pick || "native" in sel.dataset) return;
    const b = document.createElement("button");
    b.type = "button";
    b.className = "pick" + (sel.dataset.pick ? " " + sel.dataset.pick : "");
    if (sel.title) b.title = sel.title;
    b.setAttribute("aria-haspopup", "listbox");
    b.setAttribute("aria-expanded", "false");
    b.innerHTML = `<span class="pv"></span><svg class="pc" viewBox="0 0 24 24"><path d="M7 10l5 5 5-5"/></svg>`;
    sel._pick = b;
    sel.classList.add("picked");
    sel.tabIndex = -1;
    sel.setAttribute("aria-hidden", "true");
    sel.after(b);
    sel.addEventListener("focus", () => b.focus({ preventScroll: true }));
    b.addEventListener("click", (e) => { e.preventDefault(); e.stopPropagation(); pickOpen === sel ? closePick() : openPick(sel); });
    b.addEventListener("keydown", (e) => {
      if ((e.key === "ArrowDown" || e.key === "ArrowUp") && pickOpen !== sel) { e.preventDefault(); openPick(sel); }
    });
    syncPick(sel);
  }
  function clearPickDesktopStyles() {
    clearPopoverAnchorStyles(pickPop, ["left", "right", "top", "bottom", "min-width", "max-width", "max-height"]);
  }
  function positionPick() {
    if (!pickOpen || pickPop.hidden) return;
    const sel = pickOpen;
    const sheetMode = narrow();
    pickPop.classList.toggle("sheet", sheetMode);
    const host = sel.closest("dialog[open]") || document.body;
    syncOverlayLayer(pickPop, pickBack, { showPop: true, showBack: sheetMode, host });
    if (sheetMode) {
      clearPickDesktopStyles();
      return;
    }
    const r = sel._pick.getBoundingClientRect();
    if (!anchorVisibleInViewport(sel._pick, r)) {
      closePick(false);
      return;
    }
    const vw = document.documentElement?.clientWidth || innerWidth;
    const rich = [...sel.options].some((o) => o.dataset.sub);
    const maxW = Math.min(360, vw - 16);
    const rawH = Math.min(pickPop.scrollHeight + 10, 380);
    anchorPopover(pickPop, sel._pick, {
      anchorRect: r,
      useVisualViewport: true,
      align: "start",
      gap: 6,
      margin: 8,
      vMargin: 10,
      minWidth: Math.min(Math.max(Math.round(r.width), rich ? 200 : 196), maxW),
      maxWidth: maxW,
      resetOppositeAxis: true,
      maxHeight: { min: 96, max: 380, preferBelow: Math.min(rawH, 220) + 6 },
    });
  }
  function openPick(sel) {
    closePick();
    closeDirPick(false);
    pickOpen = sel;
    const host = sel.closest("dialog[open]") || document.body;
    const row = (o) => `<button type="button" class="po${o.selected ? " on" : ""}" role="option" aria-selected="${o.selected}" data-v="${esc(o.value)}" title="${esc([o.textContent.trim(), o.dataset.sub].filter(Boolean).join(" · "))}" ${o.disabled ? "disabled" : ""}>
      ${optIcon(o)}<span class="pl"><span>${esc(o.textContent)}</span>${o.dataset.sub ? `<small>${esc(o.dataset.sub)}</small>` : ""}</span>
      <svg class="ck" viewBox="0 0 24 24"><path d="m5 12 4.5 4.5L19 7"/></svg></button>`;
    let html = sel.dataset.title ? `<div class="ph">${esc(sel.dataset.title)}</div>` : "";
    for (const c of sel.children) {
      html += c.tagName === "OPTGROUP" ? `<div class="ph">${esc(c.label)}</div>` + [...c.children].map(row).join("") : row(c);
    }
    pickPop.innerHTML = html;
    clearPickDesktopStyles();
    pickPop.hidden = false;
    sel._pick.setAttribute("aria-expanded", "true");
    positionPick();
    if (host.tagName === "DIALOG") trackOverlayDuringDialogAnim(host, positionPick);
    const selected = $(".po.on", pickPop);
    (selected || $(".po", pickPop))?.focus({ preventScroll: true });
    // Reveal the selected row without scrolling (and dismissing) the dialog.
    pickPop.scrollTop = selected ? Math.max(0, selected.offsetTop + selected.offsetHeight - pickPop.clientHeight) : 0;
  }
  function closePick(refocus) {
    if (!pickOpen) return;
    pickPop._cancelSheetDrag?.();
    cancelOverlayAnimTrack();
    const sel = pickOpen;
    pickOpen = null;
    syncOverlayLayer(pickPop, pickBack, { showPop: false, showBack: false });
    sel._pick.setAttribute("aria-expanded", "false");
    if (refocus) sel._pick.focus({ preventScroll: true });
  }
  pickPop.addEventListener("click", (e) => {
    const o = e.target.closest(".po");
    if (!o || !pickOpen) return;
    const sel = pickOpen;
    // Commit immediately. Only the highlight and check travel during the native exit.
    const prev = $(".po.on", pickPop);
    if (prev && prev !== o) {
      const dy = prev.offsetTop - o.offsetTop;
      prev.classList.remove("on");
      prev.setAttribute("aria-selected", "false");
      o.style.setProperty("--pick-from", Math.abs(dy) < pickPop.clientHeight ? dy + "px" : "0px");
      o.classList.add("on", "picking");
      o.setAttribute("aria-selected", "true");
    }
    closePick(true);
    if (sel.value === o.dataset.v) return;
    sel.value = o.dataset.v;
    syncPick(sel);
    sel.dispatchEvent(new Event("input", { bubbles: true }));
    sel.dispatchEvent(new Event("change", { bubbles: true }));
  });
  pickPop.addEventListener("keydown", (e) => {
    const items = $$(".po:not([disabled])", pickPop);
    if (!items.length) {
      if (e.key === "Escape" || e.key === "Tab") { e.preventDefault(); e.stopPropagation(); closePick(true); }
      return;
    }
    const i = items.indexOf(document.activeElement);
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      items[(i + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length]?.focus();
    } else if (e.key === "Home") {
      e.preventDefault();
      items[0]?.focus();
    } else if (e.key === "End") {
      e.preventDefault();
      items[items.length - 1]?.focus();
    } else if (e.key === "Escape" || e.key === "Tab") { e.preventDefault(); e.stopPropagation(); closePick(true); }
  });
  pickBack.addEventListener("click", (e) => { e.stopPropagation(); closePick(); });
  bindDrawerSheetDrag(
    pickPop,
    pickBack,
    [],
    () => !!pickOpen && !pickPop.hidden,
    () => closePick(false),
    {
      scrollAreas: [pickPop],
      isSheetMode: () => pickPop.classList.contains("sheet"),
      handleClickCloses: false,
      slideOutOnDismiss: true,
      fadeRatio: 0.7,
      fadeMin: 180,
      thresholdRatio: 0.22,
      thresholdMin: 68,
      thresholdMax: 92,
    },
  );
  document.addEventListener("pointerdown", (e) => {
    if (pickOpen && !pickPop.contains(e.target) && !pickOpen._pick.contains(e.target)) closePick();
  }, true);
  addEventListener("resize", () => positionPick());
  window.visualViewport?.addEventListener("resize", () => positionPick());
  window.visualViewport?.addEventListener("scroll", () => positionPick());
  document.addEventListener("scroll", (e) => {
    if (!pickOpen || pickPop.hidden || pickPop.classList.contains("sheet")) return;
    if (pickPop.contains(e.target)) return;
    positionPick();
  }, { capture: true, passive: true });
  document.addEventListener("change", (e) => { if (e.target.tagName === "SELECT") syncPick(e.target); });
  const NO_SELECT_IDS = new Set(["super-thread", "wd-thread", "wd-screen", "wd-log", "worker-list", "live-list", "recent-list", "shells", "rail-live", "calico-threads-list", "np-tasks-list", "np-files-list", "np-timers-list", "np-plans-list", "np-plans-groups", "np-pins-list", "np-links-list", "screen", "log"]);
  const NO_SELECT_ANCESTOR_SEL = [...NO_SELECT_IDS].map((id) => "#" + id).join(",");
  let _screenSkipHost = null;
  let _wdScreenSkipHost = null;
  const isNoSelectSubtree = (t) => {
    if (!t) return false;
    if (NO_SELECT_IDS.has(t.id)) return true;
    const host = _screenSkipHost || (_screenSkipHost = $("#screen"));
    if (host && typeof host.contains === "function" && host.contains(t)) return true;
    const wdHost = _wdScreenSkipHost || (_wdScreenSkipHost = $("#wd-screen"));
    if (wdHost && typeof wdHost.contains === "function" && wdHost.contains(t)) return true;
    return !!(typeof t.closest === "function" && t.closest(NO_SELECT_ANCESTOR_SEL));
  };
  new MutationObserver((ms) => {
    for (const m of ms) {
      const t = m.target;
      if (isNoSelectSubtree(t)) continue;
      for (const n of m.addedNodes) {
        if (n.nodeType !== 1) continue;
        if (n.tagName === "SELECT") enhance(n);
        else if (n.childElementCount > 0) n.querySelectorAll?.("select").forEach(enhance);
      }
      const s = t.tagName === "SELECT" ? t : t.closest?.("select");
      if (s) syncPick(s);
    }
  }).observe(document.body, { childList: true, subtree: true });
  $$("select").forEach(enhance);

  // ───────────────────────────── directory picker
  // One picker for every directory field. It opens on the computer's Git repositories, found by name; a typed path
  // lists what is there instead, and "browse" walks the folders. It drops below its field, is a sheet on a phone, or
  // stands in a form (inlineDirPick). One searches in the picker's own box: a field holds nothing but folders.
  const DIR_FOLDER_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 6.5a2 2 0 0 1 2-2h4.2l2 2h6.8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/></svg>';
  const DIR_REPO_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6.5" cy="5.5" r="2"/><circle cx="6.5" cy="18.5" r="2"/><circle cx="17.5" cy="7.5" r="2"/><path d="M6.5 7.5v9M17.5 9.5c0 4.5-11 2.5-11 7"/></svg>';
  const DIR_CHEV_SVG = '<svg class="dp-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M9.5 6.5L15 12l-5.5 5.5"/></svg>';
  const dirBack = document.createElement("div");
  dirBack.className = "dir-back"; dirBack.hidden = true;
  initManualPopover(dirBack);
  const dirPop = document.createElement("div");
  dirPop.className = "dir-pop"; dirPop.id = "dir-pop"; dirPop.hidden = true;
  initManualPopover(dirPop);
  dirPop.setAttribute("role", "dialog");
  dirPop.setAttribute("aria-label", tx("dir.title", "选择目录"));
  dirPop.innerHTML = `
    <header class="dp-head">
      <span class="dp-title" data-i18n="dir.title">${esc(tx("dir.title", "选择目录"))}</span>
      <span class="dp-mach" id="dp-mach"></span>
      <span class="spacer"></span>
      <button type="button" class="dp-close" id="dp-close" data-i18n-aria="dir.closeAria" data-i18n-title="common.closeEsc" aria-label="${esc(tx("dir.closeAria", "关闭目录选择器"))}" title="${esc(tx("common.closeEsc", "关闭 (Esc)"))}">
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>
      </button>
    </header>
    <div class="dp-pcs" id="dp-pcs" role="group" data-i18n-aria="projects.dirMachine" aria-label="${esc(tx("projects.dirMachine", "电脑"))}" hidden></div>
    <label class="dp-find">
      <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5"/></svg>
      <input type="text" id="dp-find" role="combobox" aria-expanded="true" aria-controls="dp-list" data-i18n-aria="dir.findPh" aria-label="${esc(tx("dir.findPh", "搜索仓库，或粘贴路径"))}" data-i18n-placeholder="dir.findPh" placeholder="${esc(tx("dir.findPh", "搜索仓库，或粘贴路径"))}" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false">
    </label>
    <div class="dp-sub" id="dp-sub" aria-live="polite"></div>
    <div class="dp-nav" id="dp-nav" hidden>
      <button type="button" class="dp-nav-btn" id="dp-repos"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14.5 6.5L9 12l5.5 5.5"/></svg><span data-i18n="dir.repos">${esc(tx("dir.repos", "仓库"))}</span></button>
      <div class="dp-crumbs" id="dp-crumbs" data-i18n-aria="dir.crumbsAria" aria-label="${esc(tx("dir.crumbsAria", "当前路径"))}"></div>
      <button type="button" class="dp-nav-btn" id="dp-hidden-btn" data-i18n-title="dir.hiddenTitle" title="${esc(tx("dir.hiddenTitle", "显示以 . 开头的隐藏目录"))}" aria-pressed="false">.*</button>
    </div>
    <div class="dp-body" id="dp-body"></div>
    <div class="dp-note" id="dp-note" hidden></div>
    <footer class="dp-foot">
      <span class="dp-cur" id="dp-cur"></span>
      <button type="button" class="btn small" id="dp-browse" data-i18n="dir.browse">${esc(tx("dir.browse", "浏览其他目录"))}</button>
      <button type="button" class="btn primary small dp-use" id="dp-use" hidden></button>
    </footer>`;
  document.body.append(dirBack, dirPop);

  const dirRecentKey = (machine) => "recentDirs" + (machine ? ":" + machine : "");
  function recordRecentDir(machine, dir) {
    const v = String(dir || "").trim();
    if (!v) return;
    const key = dirRecentKey(machine);
    store.set(key, [v, ...store.get(key, []).filter((d) => d !== v)].slice(0, 10));
  }
  function tildeForMachine(p, machine, homeHint) {
    const s = String(p || "").trim();
    if (!s) return "~";
    const h = homeHint || (state.machines || []).find((m) => m.id === (machine || ""))?.home || "";
    if (h) {
      const ch = h.replace(/\/+$/, "");
      if (s === ch) return "~";
      if (s.startsWith(ch + "/")) return "~" + s.slice(ch.length);
      return s; // another user's /Users/x is not this home: a shown path names one place
    }
    return tilde(s);
  }
  function joinDirPath(base, name) {
    const b = String(base || "").trim();
    if (!b || b === "/") return "/" + name;
    return b.replace(/\/+$/, "") + "/" + name;
  }
  const dirName = (p) => String(p || "").replace(/\/+$/, "").split("/").pop() || p;
  function buildDirBreadcrumbs(displayPath, fullPath, home) {
    const disp = String(displayPath || fullPath || "~").trim() || "~";
    const out = [];
    if (disp === "~" || disp.startsWith("~/")) {
      out.push({ label: "~", path: "~" });
      const rest = disp === "~" ? [] : disp.slice(2).split("/").filter(Boolean);
      let acc = "~";
      for (const seg of rest) {
        acc += "/" + seg;
        out.push({ label: seg, path: acc });
      }
      return out;
    }
    if (disp.startsWith("/")) {
      out.push({ label: "/", path: "/" });
      const parts = disp.slice(1).split("/").filter(Boolean);
      let acc = "";
      for (const seg of parts) {
        acc += "/" + seg;
        out.push({ label: seg, path: acc });
      }
      return out;
    }
    out.push({ label: disp, path: disp });
    return out;
  }

  // { input, btn, wrap, opts, machine; mode: "repos", "path" (one typed) or "browse"; repos: the repositories' answer,
  //   trees: each tree's path to its repository; data: the last folder listed, stale while a newer one is asked for,
  //   enter: Enter pressed meanwhile; hi: the highlighted row; more: linked repositories unfolded; slow: say it is
  //   reading; keepTop: one render keeps the list's scroll; showHidden, reqSeq, debounce, loadTimer }
  let dirCtx = null;
  const dpFind = $("#dp-find", dirPop);
  const dirIsPath = (s) => /^(\/|~(\/|$))/.test(s);
  const dirQuery = () => dpFind.value.trim();

  function clearDirDesktopStyles() {
    clearPopoverAnchorStyles(dirPop, ["width", "left", "right", "top", "bottom", "max-height"]);
  }

  function positionDirPop() {
    if (!dirCtx || dirPop.hidden) return;
    const sheetMode = narrow(), inline = !!dirCtx.opts.inline && !sheetMode;
    dirPop.classList.toggle("sheet", sheetMode);
    dirPop.classList.toggle("inline", inline);
    dirPop.setAttribute("role", inline ? "group" : "dialog");
    if (inline) {
      if (dirPop.parentNode === dirCtx.wrap) return;
      syncOverlayLayer(dirPop, dirBack, { showPop: false, showBack: false });
      clearDirDesktopStyles();
      dirPop.removeAttribute("popover"); // part of the form, not over it
      dirCtx.wrap.append(dirPop);
      dirPop.hidden = false;
      return;
    }
    initManualPopover(dirPop);
    const host = dirCtx.input.closest("dialog[open]") || document.body;
    syncOverlayLayer(dirPop, dirBack, { showPop: true, showBack: sheetMode, host });
    if (sheetMode) {
      clearDirDesktopStyles();
      return;
    }
    const anchor = dirCtx.wrap.getBoundingClientRect();
    if (!anchorVisibleInViewport(dirCtx.wrap, anchor)) {
      closeDirPick(false);
      return;
    }
    const vw = document.documentElement?.clientWidth || innerWidth;
    const w = Math.min(Math.max(Math.round(anchor.width), 360), Math.min(480, vw - 16));
    anchorPopover(dirPop, dirCtx.wrap, {
      anchorRect: anchor,
      useVisualViewport: true,
      align: "start",
      gap: 6,
      margin: 8,
      vMargin: 10,
      width: w,
      resetOppositeAxis: true,
      aboveMode: "bottom",
      maxHeight: { min: 120, max: 440, preferBelow: 260 },
    });
  }

  // extra: the field's own suggestions (opts.shortcuts, e.g. a project's directories), listed first.
  function mergeDirShortcuts(machine, data, extra = []) {
    const out = [];
    const seen = new Set();
    const home = data?.home || (state.machines || []).find((m) => m.id === (machine || ""))?.home || "";
    const push = (rawPath, display, label) => {
      const d = (display || tildeForMachine(rawPath, machine, home)).replace(/\/+$/, "") || "/";
      if (!d || seen.has(d) || /^~\/\.calico(\/|$)/.test(d)) return; // Calico's own folders are nobody's work
      seen.add(d);
      out.push({ display: d, path: rawPath || d, label: label || "" });
    };
    for (const sc of [...extra, ...(data?.recent || [])]) push(sc.path, sc.display, sc.label);
    // Merge live agents/shells cwds on the same machine so active project dirs appear right away.
    for (const a of [...(state.agents || []), ...(state.shells || [])]) {
      if ((a.machine || "") === (machine || "") && a.cwd) push(a.cwd, tildeForMachine(a.cwd, machine, home), "");
    }
    for (const d of store.get(dirRecentKey(machine), [])) push(d, tildeForMachine(d, machine, home), "");
    if (!out.length) push("~", "~", tx("dir.home", "主目录"));
    return out.slice(0, 10);
  }

  // A folder in the list: its path as shown, whether it is a repository, why it can't be picked ("" when it can), and
  // what tells it from others of its name.
  function dirRow(ctx, path, from = "") {
    const tree = ctx.trees.get(path), home = String((ctx.repos || ctx.data)?.home || "").replace(/\/+$/, "");
    const full = (p) => (home && /^~(\/|$)/.test(p) ? home + p.slice(1) : p);
    return { path, from, repo: !!tree, taken: ctx.opts.taken?.(ctx.machine, (tree ? [tree.path, ...tree.worktrees] : [path]).map(full)) || "" };
  }
  // The rows shown. ctx.folded counts the linked repositories left out of them.
  function dirRows(ctx) {
    const q = dirQuery().toLowerCase(), row = (path, from) => dirRow(ctx, path, from);
    ctx.folded = 0;
    if (ctx.mode !== "repos") {
      const d = ctx.data, at = d?.browse_display || "~";
      if (!d) return [];
      const kids = d.dirs.map((n) => row(joinDirPath(at, n)));
      return ctx.mode === "path" && d.exists ? [row(at), ...kids] : kids;
    }
    const out = new Map(), add = (path, from) => { if (!out.has(path)) out.set(path, row(path, from)); };
    const up = (p) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) || "/" : "");
    const has = (p) => p.toLowerCase().includes(q), from = (...parts) => parts.filter(Boolean).join(" · ");
    if (!ctx.opts.inline && ctx.repos) {
      for (const s of mergeDirShortcuts(ctx.machine, ctx.repos, ctx.opts.shortcuts?.() || [])) if (has(s.display)) add(s.display, s.display === "~" ? "~" : from(up(s.display), s.label));
    }
    for (const r of ctx.repos?.repos || []) {
      if (has(r.path)) add(r.path, from(up(r.path), r.worktrees.length && tx("projects.dirWts", "{n} 个 worktree", { n: r.worktrees.length })));
      else for (const w of r.worktrees) if (has(w)) add(w, from(up(w), tx("dir.wtOf", "{name} 的 worktree", { name: dirName(r.path) })));
    }
    const all = [...out.values()], free = all.filter((r) => !r.taken), named = (r) => dirName(r.path).toLowerCase().includes(q);
    if (q) return all.sort((a, b) => !!a.taken - !!b.taken || named(b) - named(a));
    ctx.folded = all.length - free.length;
    return ctx.more ? [...free, ...all.filter((r) => r.taken)] : free;
  }

  // A form links a folder for good: never a whole home or disk.
  const dirTooWide = (ctx, path) => !!ctx.opts.inline && /^[~/]?\/*$/.test(path);
  // In "browse" any row can be marked, to enter it; the footer says whether it can be picked.
  const dirPickable = (ctx, r) => !!r && (ctx.mode === "browse" || !(r.taken || dirTooWide(ctx, r.path)));

  function renderDirPop(direction = 0) {
    if (!dirCtx) return;
    const ctx = dirCtx, machine = ctx.machine || "", { mode, opts } = ctx;
    const ms = state.machines || [], mInfo = ms.find((m) => m.id === machine) || (machine ? null : ms.find((m) => m.local && !m.hub));
    const ans = mode === "repos" ? ctx.repos : ctx.data;
    const mOnline = ans ? !ans.offline : (mInfo ? (mInfo.local ? state.ok !== false : !!mInfo.online) : true);
    const mName = mInfo?.alias || mInfo?.name || machine || tx("common.localMachine", "本机");
    $("#dp-mach", dirPop).innerHTML = `<span class="dot ${mOnline ? "online" : "offline"}"></span><span>${esc(mName + (mInfo?.local ? tx("common.hubSuffix", "（Hub）") : ""))}</span>`;
    const pcs = opts.machines?.() || [], pcsEl = $("#dp-pcs", dirPop);
    pcsEl.hidden = pcs.length < 2;
    pcsEl.innerHTML = pcs.length < 2 ? "" : pcs.map((m) => `<button type="button" data-dp-pc="${esc(m.id)}" aria-pressed="${m.id === machine}"><span class="dot ${m.online ? "online" : "offline"}"></span>${esc((m.name || tx("common.localMachine", "本机")) + (m.id ? "" : tx("common.hubSuffix", "（Hub）")))}</button>`).join("");

    const q = dirQuery(), rows = dirRows(ctx), pathy = mode === "path", browse = mode === "browse";
    if (ctx.hi >= rows.length) ctx.hi = -1;
    const nav = $("#dp-nav", dirPop), sub = $("#dp-sub", dirPop);
    nav.hidden = !browse;
    sub.hidden = browse;
    if (browse) {
      const d = ctx.data, crumbs = buildDirBreadcrumbs(d?.browse_display || "~", d?.browse_path || "", d?.home || ""), crumbsEl = $("#dp-crumbs", dirPop);
      crumbsEl.innerHTML = crumbs.map((c, i) =>
        `${i > 0 ? '<span class="dp-sep" aria-hidden="true">/</span>' : ""}<button type="button" class="dp-crumb${i === crumbs.length - 1 ? " cur" : ""}" data-dp-go="${esc(c.path)}">${esc(c.label)}</button>`
      ).join("");
      crumbsEl.scrollLeft = crumbsEl.scrollWidth;
      $("#dp-repos", dirPop).hidden = !!opts.inline && !ctx.repos?.repos?.length;
      const hidBtn = $("#dp-hidden-btn", dirPop), effHidden = !!(ctx.showHidden || d?.hidden);
      hidBtn.classList.toggle("on", effHidden);
      hidBtn.setAttribute("aria-pressed", String(effHidden));
    } else {
      sub.textContent = pathy ? tx("dir.onMachine", "{name} 上的目录", { name: mName }) : q ? tx("dir.hits", "{n} 个匹配", { n: rows.length })
        : opts.inline ? tx("dir.reposOn", "{name} 上的 Git 仓库，最近用过的在前", { name: mName }) : tx("dir.recentRepos", "常用目录和 Git 仓库");
    }

    const mark = (s) => {
      const key = (pathy ? q.slice(q.lastIndexOf("/") + 1) : q).toLowerCase(), i = key && !browse ? s.toLowerCase().indexOf(key) : -1;
      return i < 0 ? esc(s) : esc(s.slice(0, i)) + "<mark>" + esc(s.slice(i, i + key.length)) + "</mark>" + esc(s.slice(i + key.length));
    };
    const li = (r, i) => {
      const off = !dirPickable(ctx, r), name = r.path === "~" ? tx("dir.home", "主目录") : dirName(r.path);
      return `<li class="dp-row${i === ctx.hi ? " hi" : ""}${off ? " off" : ""}" role="presentation"><button type="button" class="dp-item" role="option" id="dp-o${i}" data-dp-row="${i}" tabindex="-1" aria-selected="${i === ctx.hi}"${off ? ' aria-disabled="true"' : ""} title="${esc(r.path)}">`
        + `<span class="dp-ico">${r.repo ? DIR_REPO_SVG : DIR_FOLDER_SVG}</span><span class="dp-name">${mark(name)}</span>${r.from ? `<span class="dp-from">${esc(r.from)}</span>` : ""}${r.taken ? `<span class="dp-taken">${esc(r.taken)}</span>` : ""}</button>`
        + (mode === "repos" ? "" : `<button type="button" class="dp-in" data-dp-go="${esc(r.path)}" tabindex="-1" aria-label="${esc(tx("dir.enter", "进入 {name}", { name }))}">${DIR_CHEV_SVG}</button>`) + "</li>";
    };
    const free = rows.filter((r) => !r.taken).length;
    const fold = ctx.folded ? `<li role="presentation"><button type="button" class="dp-more" id="dp-more" aria-expanded="${!!ctx.more}">${DIR_CHEV_SVG}${esc(tx("dir.linked", "已关联到项目 · {n}", { n: ctx.folded }))}</button></li>` : "";
    // A field that can do without: said first, while it has one.
    const none = opts.none && ctx.input.value && mode === "repos" && !q ? `<li role="presentation"><button type="button" class="dp-more" id="dp-none">${esc(opts.none())}</button></li>` : "";
    const body = $("#dp-body", dirPop), top = body.scrollTop;
    let empty = "";
    if (!rows.length && !fold) {
      empty = !ans ? (ctx.slow ? tx("dir.reading", "正在读取目录…") : " ")
        : ans.offline ? tx("dir.offline", "这台电脑当前离线，可以直接输入完整路径")
        : pathy ? tx("dir.noPath", "{name} 上没有这个目录", { name: mName })
        : browse ? tx("dir.noSubdirs", "当前目录下没有子目录")
        : q ? tx("dir.noRepo", "没有找到「{q}」。不是 Git 仓库的话，点下面的「浏览其他目录」", { q }) : tx("dir.noRepos", "这台电脑上还没有 Git 仓库");
    }
    body.innerHTML = empty ? `<div class="dp-empty">${esc(empty)}</div>`
      : `<ul class="dp-list" id="dp-list" role="listbox" aria-label="${esc(tx("dir.title", "选择目录"))}">${none}${rows.slice(0, free).map(li).join("")}${fold && mode === "repos" ? fold : ""}${rows.slice(free).map((r, i) => li(r, free + i)).join("")}</ul>`;
    body.scrollTop = ctx.keepTop ? top : 0;
    if (direction && body.animate && !prefersReducedMotion()) {
      body.animate([{ opacity: .55, transform: "translateX(" + direction * 12 + "px)" }, {}],
        { duration: 160, easing: "cubic-bezier(.22, 1, .36, 1)" });
    }
    ctx.keepTop = false;
    if (ctx.hi >= 0) $("#dp-o" + ctx.hi, dirPop)?.scrollIntoView?.({ block: "nearest" });
    if (ctx.hi >= 0) dpFind.setAttribute("aria-activedescendant", "dp-o" + ctx.hi);
    else dpFind.removeAttribute("aria-activedescendant");

    // In a form only a folder that is there can be picked; elsewhere a path may name one to be made.
    const noteEl = $("#dp-note", dirPop), note = !empty && (mode !== "repos" || ans?.offline) && (!opts.inline || ans?.offline || ans?.truncated) ? ans?.note || "" : "";
    noteEl.hidden = !note;
    noteEl.className = "dp-note" + (ans?.offline ? " warn" : "");
    noteEl.textContent = note;

    const useBtn = $("#dp-use", dirPop), curEl = $("#dp-cur", dirPop), at = dirCommitPath(ctx), hiRow = browse ? rows[ctx.hi] : null;
    const taken = browse && (hiRow || dirRow(ctx, at)).taken;
    useBtn.hidden = !at;
    $("#dp-browse", dirPop).hidden = browse || !!at;
    useBtn.dataset.dpCommit = at;
    useBtn.disabled = !!taken || dirTooWide(ctx, at);
    useBtn.textContent = browse ? tx("dir.use", "选择 {name}", { name: at === "~" ? tx("dir.home", "主目录") : dirName(at) }) : tx("dir.usePath", "使用此路径");
    curEl.textContent = taken || at || (dirPop.classList.contains("sheet") ? "" : pathy ? tx("dir.keysPath", "Tab 补全，回车选中") : tx("dir.keys", "↑ ↓ 移动，回车选中"));
    curEl.title = at;
    curEl.classList.toggle("is-hint", !at || !!taken);
    positionDirPop();
  }

  // What the footer picks: the folder highlighted or browsed to, or a typed path nothing is at (yet); "" for none.
  function dirCommitPath(ctx) {
    if (ctx.mode === "browse") return dirRows(ctx)[ctx.hi]?.path || ctx.data?.browse_display || "";
    const d = ctx.data;
    return ctx.mode === "path" && d && !ctx.stale && !d.exists && (!ctx.opts.inline || d.offline) ? dirQuery() : "";
  }

  // An answer still out after a moment is said to be on its way.
  function dirSlowly(ctx) {
    clearTimeout(ctx.loadTimer);
    ctx.slow = false;
    ctx.loadTimer = setTimeout(() => { if (dirCtx === ctx) { ctx.slow = true; renderDirPop(); } }, 150);
  }
  async function loadDirRepos(ctx) {
    const machine = ctx.machine, q = new URLSearchParams({ path: "~", repos: "1" });
    dirSlowly(ctx);
    if (machine) q.set("machine", machine);
    let r;
    try { r = await api("/api/dirs?" + q.toString(), { local: !!ctx.opts.local }); }
    catch { r = { offline: true, note: tx("dir.cantList", "无法读取目录列表，可以直接输入完整路径") }; }
    if (dirCtx !== ctx || ctx.machine !== machine) return;
    if (ctx.mode === "repos") clearTimeout(ctx.loadTimer);
    const show = (p) => tildeForMachine(p, machine, r.home);
    ctx.repos = { ...r, repos: (r.repos || []).map((x) => ({ path: show(x.path), worktrees: (x.worktrees || []).map(show) })) };
    ctx.trees = new Map(ctx.repos.repos.flatMap((x) => [x.path, ...x.worktrees].map((p) => [p, x])));
    // No repository there, or an older Calico that can't tell: straight to its folders.
    if (ctx.opts.inline && ctx.mode === "repos" && !dirQuery() && !ctx.repos.repos.length && !r.offline) return browseDirs("~");
    if (ctx.mode === "repos" && dirQuery()) ctx.hi = dirFirst(ctx);
    renderDirPop();
    if (ctx.mode === "repos" && ctx.enter) { ctx.enter = false; dirEnter(ctx); }
  }
  // The row Enter picks right after typing: the folder typed when it is there, else the first one free.
  function dirFirst(ctx) {
    const rows = dirRows(ctx);
    if (ctx.mode === "path" && ctx.data?.exists) return dirPickable(ctx, rows[0]) ? 0 : -1;
    return dirQuery() ? rows.findIndex((r) => dirPickable(ctx, r)) : -1;
  }

  async function loadDirPop(path) {
    const ctx = dirCtx;
    if (!ctx) return;
    const seq = ++ctx.reqSeq;
    ctx.hi = -1;
    ctx.stale = true;
    clearTimeout(ctx.debounce);
    if (!ctx.data) dirSlowly(ctx);
    const q = new URLSearchParams({ path: path || "~" });
    if (ctx.machine) q.set("machine", ctx.machine);
    if (ctx.showHidden) q.set("hidden", "1");
    let r;
    // opts.local: the caller's machines belong to this hub, so a "!peer" in the path never reroutes.
    try { r = await api("/api/dirs?" + q.toString(), { local: !!ctx.opts.local }); }
    catch { r = { browse_display: path || "~", exists: false, offline: true, note: tx("dir.cantList", "无法读取目录列表，可以直接输入完整路径") }; }
    if (dirCtx !== ctx || ctx.reqSeq !== seq) return;
    clearTimeout(ctx.loadTimer);
    ctx.stale = false;
    ctx.hi = -1; // one marked meanwhile was of the list before
    const from = ctx.data?.browse_path, to = r.browse_path;
    const back = from && to && from.startsWith(to.replace(/\/$/, "") + "/");
    ctx.data = { ...r, dirs: Array.isArray(r.dirs) ? r.dirs : [] };
    // A form picks what is there. A field may name a folder to be made, which is no other one of like name.
    if (ctx.mode === "path" && (ctx.opts.inline || ctx.data.exists)) ctx.hi = dirFirst(ctx);
    renderDirPop(ctx.mode === "browse" && to && to !== from ? (back ? -1 : 1) : 0);
    if (ctx.enter) { ctx.enter = false; dirEnter(ctx); }
  }

  // Browsing only looks: the field changes when a folder is picked (commitDirChoice) or typed.
  function browseDirs(path) {
    const ctx = dirCtx;
    if (!ctx) return;
    dirReset(ctx);
    ctx.mode = "browse";
    return loadDirPop(path);
  }
  // Back to the list as it opened, with nothing typed.
  function dirReset(ctx) {
    dpFind.value = "";
    clearTimeout(ctx.debounce);
    ctx.reqSeq++;
    Object.assign(ctx, { mode: "repos", hi: -1, stale: false, enter: false });
  }
  function dirTyped() {
    const ctx = dirCtx;
    if (!ctx) return;
    const q = dirQuery(), mode = dirIsPath(q) ? "path" : "repos";
    clearTimeout(ctx.debounce);
    ctx.reqSeq++;
    ctx.enter = false;
    if (mode !== ctx.mode) ctx.data = null;
    ctx.mode = mode;
    ctx.stale = mode === "path";
    ctx.hi = ctx.stale ? -1 : dirFirst(ctx);
    if (ctx.stale) ctx.debounce = setTimeout(() => loadDirPop(q), 180);
    renderDirPop();
  }
  // Something typed, marked or browsed to, and not picked.
  function dirPending(ctx) {
    const at = ctx.data?.browse_display;
    return !!dirQuery() || (ctx.mode === "browse" && (ctx.hi >= 0 || (!!at && at !== "~")));
  }

  function commitDirChoice(pathVal) {
    if (!dirCtx) return;
    const ctx = dirCtx;
    const v = String(pathVal).trim();
    recordRecentDir(ctx.machine, v);
    if (!ctx.opts.inline) ctx.input.value = v; // a form keeps its own list, and starts over next time
    closeDirPick(!ctx.opts.inline && !narrow());
    if (!ctx.opts.inline) for (const type of ["input", "change"]) ctx.input.dispatchEvent(new Event(type, { bubbles: true }));
    ctx.opts.onPick?.(v, ctx.machine);
  }

  function openDirPick(input) {
    const ctrl = input?._dir;
    if (!ctrl) return;
    closePick();
    if (dirCtx) closeDirPick(false);
    const host = input.closest("dialog[open]") || document.body;
    const ctx = dirCtx = {
      input, btn: ctrl.btn, wrap: ctrl.wrap, opts: ctrl.opts, machine: ctrl.opts.getMachine?.() || "",
      mode: "repos", repos: null, trees: new Map(), data: null, stale: false, enter: false, hi: -1, more: false, folded: 0, keepTop: false, slow: false,
      showHidden: false, reqSeq: 0, debounce: null, loadTimer: null,
    };
    dirPop.hidden = false;
    ctrl.btn?.setAttribute("aria-expanded", "true");
    dpFind.value = "";
    renderDirPop();
    if (host.tagName === "DIALOG") trackOverlayDuringDialogAnim(host, positionDirPop);
    loadDirRepos(ctx);
    if (narrow()) input.blur?.(); // no keyboard over the sheet until one searches
    else dpFind.focus({ preventScroll: true });
  }

  function closeDirPick(refocus = false) {
    if (!dirCtx) return;
    dirPop._cancelSheetDrag?.();
    cancelOverlayAnimTrack();
    const ctx = dirCtx;
    const focusTarget = ctx.opts.inline ? ctx.opts.back?.() || ctx.btn : ctx.input;
    clearTimeout(ctx.debounce);
    clearTimeout(ctx.loadTimer);
    dpFind.value = "";
    ctx.btn?.setAttribute("aria-expanded", "false");
    dirCtx = null;
    syncOverlayLayer(dirPop, dirBack, { showPop: false, showBack: false });
    dirPop.classList.remove("inline");
    initManualPopover(dirPop);
    if (refocus) focusTarget?.focus({ preventScroll: true });
  }

  // Enter: the row highlighted, else the folder browsed to or a path to be made.
  function dirEnter(ctx) {
    const r = dirRows(ctx)[ctx.hi], use = $("#dp-use", dirPop);
    if (ctx.mode !== "browse" && r) { if (dirPickable(ctx, r)) commitDirChoice(r.path); }
    else if (!r && (ctx.stale || (dirQuery() && !ctx.repos))) ctx.enter = true;
    else if (!use.hidden && !use.disabled) commitDirChoice(use.dataset.dpCommit);
  }
  function dirKeydown(e) {
    const ctx = dirCtx;
    if (!ctx || e.isComposing || e.keyCode === 229 || e.metaKey || e.ctrlKey || e.altKey) return;
    const browse = ctx.mode === "browse", rows = dirRows(ctx), done = () => { e.preventDefault(); e.stopPropagation(); };
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      done();
      const step = e.key === "ArrowDown" ? 1 : -1;
      let i = ctx.hi < 0 && step < 0 ? rows.length : ctx.hi;
      for (let n = 0; n < rows.length; n++) {
        i = (i + step + rows.length) % rows.length;
        if (dirPickable(ctx, rows[i])) { ctx.hi = i; break; }
      }
      ctx.keepTop = true;
      renderDirPop();
    } else if (e.key === "Enter") {
      done(); // never the form's
      dirEnter(ctx);
    } else if (e.key === "Tab" && !e.shiftKey && ctx.mode === "path" && rows[ctx.hi]) {
      done();
      dpFind.value = rows[ctx.hi].path.replace(/\/*$/, "/");
      dirTyped();
    } else if (e.key === "ArrowRight" && browse && rows[ctx.hi]) {
      done();
      browseDirs(rows[ctx.hi].path);
    } else if (e.key === "ArrowLeft" && browse) {
      const up = ctx.data?.parent_display || ctx.data?.parent;
      done();
      if (up) browseDirs(up);
    }
  }
  // Escape: in a form it first undoes what was typed or browsed, and the form is next; elsewhere it closes the picker.
  function dirEscape(e) {
    const ctx = dirCtx, form = dirPop.classList.contains("inline");
    if (form && (dirPending(ctx) || (ctx.mode === "browse" && ctx.repos?.repos?.length))) {
      const home = ctx.mode === "browse" && !ctx.repos?.repos?.length;
      dirReset(ctx);
      dpFind.dispatchEvent(new Event("input", { bubbles: true })); // the form hears it too: what it said of it is over
      if (home) browseDirs("~");
    }
    else if (form && ctx.opts.stay?.()) return;
    else closeDirPick(form || !narrow());
    e.preventDefault();
    e.stopPropagation();
  }

  dirPop.addEventListener("mousedown", (e) => {
    // Keep desktop input focus stable while clicking navigation buttons inside the dropdown.
    if (!dirPop.classList.contains("sheet") && !e.target.closest("input")) e.preventDefault();
  });
  dirPop.addEventListener("click", (e) => {
    const ctx = dirCtx, hit = (s) => e.target.closest(s);
    if (!ctx) return;
    if (hit("#dp-close")) { closeDirPick(!narrow()); return; }
    if (hit("#dp-use")) { commitDirChoice(hit("#dp-use").dataset.dpCommit); return; }
    if (hit("#dp-none")) { commitDirChoice(""); return; }
    if (hit("#dp-browse")) { browseDirs(!ctx.opts.inline && dirIsPath(ctx.input.value) ? ctx.input.value.replace(/\/*$/, "/") : "~"); return; }
    if (hit("#dp-repos")) { dirReset(ctx); renderDirPop(-1); return; }
    if (hit("#dp-more")) { ctx.more = !ctx.more; ctx.keepTop = true; renderDirPop(); return; }
    if (hit("#dp-hidden-btn")) {
      ctx.showHidden = !ctx.showHidden;
      loadDirPop(ctx.data?.browse_display || "~");
      return;
    }
    const pc = hit("[data-dp-pc]"), go = hit("[data-dp-go]"), at = hit("[data-dp-row]");
    if (pc) {
      if (pc.dataset.dpPc === ctx.machine) return;
      dirReset(ctx);
      Object.assign(ctx, { machine: pc.dataset.dpPc, repos: null, trees: new Map(), data: null, more: false, showHidden: false });
      renderDirPop();
      loadDirRepos(ctx);
      return;
    }
    if (go) { browseDirs(go.dataset.dpGo); return; }
    const i = +at?.dataset.dpRow, r = at && dirRows(ctx)[i];
    if (r?.path !== at?.title || !dirPickable(ctx, r)) return; // a list on its way out
    if (ctx.mode !== "browse") { commitDirChoice(r.path); return; }
    if (e.detail === 2) { browseDirs(r.path); return; }
    ctx.hi = i;
    ctx.keepTop = true;
    renderDirPop();
  });
  dirBack.addEventListener("click", (e) => { e.stopPropagation(); closeDirPick(false); });
  bindDrawerSheetDrag(
    dirPop,
    dirBack,
    [dirPop.querySelector(".dp-head")],
    () => !!dirCtx && !dirPop.hidden,
    () => closeDirPick(false),
    {
      scrollAreas: [$("#dp-body", dirPop)],
      isSheetMode: () => dirPop.classList.contains("sheet"),
      handleClickCloses: false,
      slideOutOnDismiss: true,
      fadeRatio: 0.7,
      fadeMin: 180,
      thresholdRatio: 0.2,
      thresholdMin: 72,
      thresholdMax: 94,
    },
  );
  dpFind.addEventListener("input", dirTyped);
  dpFind.addEventListener("keydown", dirKeydown);
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || e.isComposing || e.keyCode === 229) return;
    if (dirCtx && !pickOpen) { dirEscape(e); return; }
    if (pickOpen) {
      e.preventDefault();
      e.stopPropagation();
      closePick(true);
    }
  }, true);
  document.addEventListener("pointerdown", (e) => {
    if (dirCtx && !dirPop.contains(e.target) && !dirCtx.wrap.contains(e.target) && !dirPop.classList.contains("inline")) closeDirPick(false);
  }, true);
  addEventListener("resize", () => positionDirPop());
  window.visualViewport?.addEventListener("resize", () => positionDirPop());
  window.visualViewport?.addEventListener("scroll", () => positionDirPop());
  document.addEventListener("scroll", (e) => {
    if (!dirCtx || dirPop.hidden || dirPop.classList.contains("sheet")) return;
    if (dirPop.contains(e.target)) return;
    positionDirPop();
  }, { capture: true, passive: true });

  function enhanceDirInput(input, opts = {}) {
    if (!input || !input.parentNode) return null;
    if (input._dir) { input._dir.opts = opts; return input._dir; }
    const wrap = document.createElement("span");
    wrap.className = "dir-field";
    input.parentNode.insertBefore(wrap, input);
    wrap.append(input);
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "dir-field-btn";
    btn.title = tx("dir.browseTitle", "浏览并选择目录");
    btn.setAttribute("aria-label", tx("dir.browseTitle", "浏览并选择目录"));
    btn.setAttribute("aria-expanded", "false");
    btn.innerHTML = DIR_FOLDER_SVG;
    wrap.append(btn);

    const ctrl = {
      input, btn, wrap, opts,
      close: () => { if (dirCtx?.input === input) closeDirPick(false); },
      // The field's computer changed: its folders, from the start.
      refresh: () => { if (dirCtx?.input === input) openDirPick(input); },
    };
    input._dir = ctrl;

    btn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (dirCtx?.input === input) closeDirPick(!narrow());
      else openDirPick(input);
    });
    // The field stays one to write a path in: a click opens the picker, writing in the field puts it away.
    input.addEventListener("click", () => { if (dirCtx?.input !== input) openDirPick(input); });
    input.addEventListener("input", () => { if (dirCtx?.input === input) closeDirPick(false); });
    for (const el of [input, btn]) el.addEventListener("keydown", (e) => {
      if ((e.key !== "ArrowDown" && e.key !== "ArrowUp") || e.isComposing) return;
      e.preventDefault();
      if (dirCtx?.input === input) dpFind.focus({ preventScroll: true });
      else openDirPick(input);
    });
    return ctrl;
  }

  // The picker standing in a form, at host; on a phone, the sheet btn opens. opts.onPick(path, machine) gets what is
  // picked; opts.machines() lists the computers to choose from; opts.taken(machine, paths) says why a folder (or any
  // tree of a repository) can't be picked, "" when it can; opts.stay() keeps it open on Escape; opts.back() is what has
  // the focus once it closes, btn unless it says.
  function inlineDirPick(host, btn, opts) {
    if (!host) return null;
    const input = document.createElement("input");
    input.type = "hidden";
    host.append(input);
    const mine = () => dirCtx?.input === input;
    const ctrl = input._dir = {
      input, btn, wrap: host, opts: { ...opts, inline: true },
      open: () => openDirPick(input),
      close: () => { if (mine()) closeDirPick(false); },
      toggle: () => (mine() ? closeDirPick(true) : ctrl.open()),
      pending: () => mine() && dirPending(dirCtx),
      focus: () => dpFind.focus({ preventScroll: true }),
    };
    btn?.addEventListener("click", ctrl.toggle);
    return ctrl;
  }


  let toastPriorFocus = null;
  let _toastTopOffsetDeferred = false;
  let _isGlideActive = () => false;
  const toastHost = $("#toasts");
  const TOAST_BANNER_GAP = 12;
  function syncToastTopOffset(host = toastHost || $("#toasts")) {
    if (!host || !host.style || typeof host.style.setProperty !== "function") return 0;
    const appEl = $("#app");
    if (_isGlideActive() || appEl?.classList?.contains?.("is-drawer-opening") || appEl?.classList?.contains?.("is-drawer-narrowing")) {
      _toastTopOffsetDeferred = true;
      return 0;
    }
    _toastTopOffsetDeferred = false;
    const openDlg = document.querySelector?.("dialog[open]");
    if (openDlg && openDlg.open === true) {
      host.style.removeProperty?.("--toast-top");
      return 0;
    }
    const base = 72;
    let clearBottom = 0;
    const trackRect = (el) => {
      if (!el || el.hidden || typeof el.getBoundingClientRect !== "function") return;
      const rc = el.getBoundingClientRect();
      if (rc && rc.height > 0 && rc.bottom > clearBottom) clearBottom = Math.ceil(rc.bottom);
    };
    const vCalico = $("#v-calico");
    const calicoActive = !!vCalico && !vCalico.hidden && !vCalico.classList?.contains("is-parked");
    if (calicoActive) {
      // Clear the entire Calico top chrome (header + restart bar).
      trackRect($("#v-calico .calico-top"));
      trackRect($("#calico-pending-bar"));
    }
    const vAuto = $("#v-auto");
    const autoActive = !!vAuto && !vAuto.hidden && !vAuto.classList?.contains("is-parked");
    if (autoActive) {
      const sBar = $("#settings-pending-bar");
      if (sBar && !sBar.hidden && typeof sBar.getBoundingClientRect === "function") {
        const rc = sBar.getBoundingClientRect();
        const vh = window.innerHeight || 900;
        if (rc && rc.height > 0 && rc.bottom > 0 && rc.top < vh * 0.5 && rc.bottom > clearBottom) {
          clearBottom = Math.ceil(rc.bottom);
        }
      }
    }
    const minTop = clearBottom > 0 ? clearBottom + TOAST_BANNER_GAP : 0;
    if (minTop > base) {
      host.style.setProperty("--toast-top", minTop + "px");
      return minTop;
    }
    host.style.removeProperty?.("--toast-top");
    return 0;
  }
  toastHost?.addEventListener("focusin", (e) => {
    if (e.relatedTarget && !toastHost.contains?.(e.relatedTarget)) toastPriorFocus = e.relatedTarget;
  });
  function syncToastPopover(host, opts = {}) {
    if (!host) return;
    const count = host.children?.length ?? 0;
    const openDlg = document.querySelector("dialog[open]");
    const dlgOpen = !!(openDlg && openDlg.open === true);
    const hasPopover = typeof host.showPopover === "function";
    if (count > 0) {
      syncToastTopOffset(host);
      if (hasPopover) {
        if (document.body && host.parentNode && host.parentNode !== document.body) {
          try { document.body.appendChild(host); } catch {}
        }
        try {
          const isOpen = !!host.matches?.(":popover-open");
          // Re-promote #toasts above any open modal <dialog> in the browser Top Layer.
          if (isOpen && (opts.promoteTopLayer || dlgOpen)) {
            if (typeof host.hidePopover === "function") host.hidePopover();
            host.showPopover();
          } else if (!isOpen) {
            host.showPopover();
          }
        } catch {}
      } else if (dlgOpen) {
        if (host.parentNode !== openDlg) {
          try { openDlg.appendChild(host); } catch {}
          if (!openDlg._toastRestoreBound) {
            openDlg._toastRestoreBound = true;
            openDlg.addEventListener("close", () => {
              openDlg._toastRestoreBound = false;
              if (host.parentNode === openDlg && document.body) {
                try { document.body.appendChild(host); } catch {}
              }
            }, { once: true });
          }
        }
      } else if (document.body && host.parentNode && host.parentNode !== document.body) {
        try { document.body.appendChild(host); } catch {}
      }
    } else {
      host.style?.removeProperty?.("--toast-top");
      if (typeof host.hidePopover === "function") {
        try { if (!host.matches || host.matches(":popover-open")) host.hidePopover(); } catch {}
      }
      if (document.body && host.parentNode && host.parentNode !== document.body) {
        try { document.body.appendChild(host); } catch {}
      }
    }
  }
  function dismissToastsWhere(pred, immediate = false) {
    const host = $("#toasts");
    if (!host || !host.children?.length) return 0;
    let count = 0;
    for (const el of [...host.children]) {
      if (!el || el._gone || !pred(el)) continue;
      if (typeof el._dismiss === "function") el._dismiss(false, immediate);
      else { el.remove?.(); syncToastPopover(host); }
      count++;
    }
    return count;
  }
  function dismissBlockedToast(paneId, worker = "") {
    const pid = String(paneId || "").trim();
    const wName = String(worker || "").trim();
    if (!pid && !wName) return 0;
    return dismissToastsWhere((el) => {
      if (el.dataset?.toastTag !== "blocked") return false;
      const elPid = String(el.dataset?.paneId || "").trim();
      if (pid && elPid) return elPid === pid;
      if (wName && el.dataset?.worker === wName) return true;
      return false;
    });
  }
  const toastIcon = (d) => `<svg viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M22 12A10 10 0 1 1 2 12a10 10 0 1 1 20 0Z${d}"/></svg>`;
  const TOAST_OK = toastIcon("m-14 0 3 3 5-6"), TOAST_WARN = toastIcon("M12 7.2v5.6M12 16.4h.01");
  function toast(msg, kind = "", opts = null) {
    const text = String(msg ?? "");
    const host = $("#toasts");
    if (!host) return;
    const conn = opts?.action ? null : connToast(text);
    if (conn && [...host.children].some((el) => !el._gone && el.dataset?.toastKey === conn.key)) return;
    opts = conn ? { ...opts, ...conn } : opts;
    const key = opts?.key ? String(opts.key) : "";
    const kindStr = String(kind || "");
    if (key) {
      dismissToastsWhere((el) => el.dataset?.toastKey === key, true);
    } else if (text) { // but one with an offer stands for its own message or session
      dismissToastsWhere((el) => !el.dataset?.toastKey && !el.querySelector?.(".toast-act") && el.dataset?.msg === text && (el.dataset?.toastKind || "") === kindStr, true);
    }
    const t = document.createElement("div");
    t.className = "toast" + (kind ? " " + kind : "");
    const hasAriaNotify = typeof document.ariaNotify === "function";
    if (!hasAriaNotify) t.setAttribute("role", kind === "attn" ? "alert" : "status");
    const body = document.createElement("span");
    body.className = "toast-msg";
    body.textContent = text;
    // Parts in order: icon, text, action, close.
    // kind "ok": a done copy checks itself off and goes on its own, so it carries no close button.
    const isOk = kind === "ok";
    let ic = null, act = null, closeBtn = null, ran = false;
    // opts.icon: an inline SVG ahead of the text, for an action with its own mark (提前下班's moon); "ok" and "attn" bring theirs.
    const icon = opts?.icon || (isOk ? TOAST_OK : kind === "attn" ? TOAST_WARN : "");
    if (icon) {
      ic = document.createElement("span");
      ic.className = "toast-ic";
      ic.setAttribute("aria-hidden", "true");
      ic.innerHTML = icon;
    }
    // opts.action { label, run, unused? }: one click runs it and closes the toast; gone any other way (its time up,
    // closed, pushed out), unused() once, to let go of what the offer held.
    if (opts?.action) {
      act = document.createElement("button");
      act.type = "button";
      act.className = "toast-act";
      act.textContent = opts.action.label;
      act.addEventListener("click", () => { if (t._gone) return; ran = true; dismiss(true); opts.action.run(); });
    }
    if (!isOk) {
      closeBtn = document.createElement("button");
      closeBtn.type = "button";
      closeBtn.className = "toast-x";
      closeBtn.setAttribute("aria-label", tx("common.dismissNotif", "关闭通知"));
      closeBtn.title = tx("common.close", "关闭");
      closeBtn.innerHTML = '<svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M6 18 18 6"/></svg>';
    }
    t.append(...[ic, body, act, closeBtn].filter(Boolean));
    t.dataset.msg = text;
    t.dataset.toastKind = kindStr;
    if (key) t.dataset.toastKey = key;
    if (opts?.tag) t.dataset.toastTag = String(opts.tag);
    if (opts?.paneId) t.dataset.paneId = String(opts.paneId);
    if (opts?.worker) t.dataset.worker = String(opts.worker);
    // opts.ttl: a fixed lifetime that hover and focus don't stretch, for an offer that expires with it.
    // opts.stay: a longer lifetime that hover and focus still pause, for news worth a look.
    const fixedTtl = opts?.ttl > 0;
    const ttl = fixedTtl ? opts.ttl : opts?.stay > 0 ? opts.stay : kind === "attn" ? Math.min(10000, Math.max(5200, text.length * 140)) : 2600;
    let timer = 0, hovered = false, focused = false;
    const dismiss = (manual = false, immediate = false) => {
      clearTimeout(timer);
      if (t._gone) return;
      t._gone = true;
      const hadFocus = !!(document.activeElement && (document.activeElement === t || t.contains?.(document.activeElement)));
      const nextBtn = hadFocus && [...host.children].filter((el) => !el._gone)
        .map((el) => el.querySelector?.(".toast-x")).find(Boolean);
      const remove = () => { t.remove(); syncToastPopover(host); };
      if (t.animate && !immediate && !document.hidden && !prefersReducedMotion()) {
        // Release focus, actions and the timer now. Collapse the row and its flex gap together.
        t.inert = true;
        const exit = t.animate([{}, { opacity: 0, transform: "translateY(-5px)", marginBottom: -(t.offsetHeight + 8) + "px" }],
          { duration: 160, easing: "cubic-bezier(.32, .72, 0, 1)" });
        exit.onfinish = exit.oncancel = remove;
      } else remove();
      if (hadFocus && (manual || nextBtn || toastPriorFocus?.isConnected)) {
        if (nextBtn) nextBtn.focus?.({ preventScroll: true });
        else if (toastPriorFocus?.isConnected) { toastPriorFocus.focus?.({ preventScroll: true }); toastPriorFocus = null; }
      }
      if (!ran) opts?.action?.unused?.();
    };
    t._dismiss = dismiss;
    const arm = (ms = ttl) => {
      clearTimeout(timer);
      if (t._gone || hovered || focused) return;
      timer = setTimeout(() => dismiss(false), ms);
    };
    closeBtn?.addEventListener("click", () => dismiss(true));
    if (!fixedTtl && !isOk) {
      t.addEventListener("mouseenter", () => { hovered = true; clearTimeout(timer); });
      t.addEventListener("mouseleave", () => { hovered = false; arm(1600); });
      t.addEventListener("focusin", () => { focused = true; clearTimeout(timer); });
      t.addEventListener("focusout", (e) => {
        if (e.relatedTarget && t.contains?.(e.relatedTarget)) return;
        focused = false;
        arm(1600);
      });
    }
    while ((host.children?.length ?? 0) >= 4) {
      const first = [...host.children].find((el) => el._gone) || host.firstElementChild;
      if (first._gone || !first._dismiss) first.remove();
      else first._dismiss(false, true);
    }
    host.append(t);
    syncToastPopover(host, { promoteTopLayer: true });
    if (hasAriaNotify) {
      try { document.ariaNotify(text, { priority: kind === "attn" ? "high" : "normal" }); } catch {}
    }
    arm();
    return dismiss;
  }

