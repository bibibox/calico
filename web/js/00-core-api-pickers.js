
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
  const MODEL_WORD_CASE = { gpt: "GPT", llm: "LLM", ai: "AI", api: "API", glm: "GLM", vlm: "VLM", vl: "VL", xl: "XL", xxl: "XXL", moe: "MoE", xhigh: "XHigh", deepseek: "DeepSeek", minimax: "MiniMax" };
  const EFFORT_WORDS_SET = new Set(["off", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "auto"]);
  const EFFORT_MODIFIER_WORD_RE = /^(?:reasoning|thinking|think|effort|tiered)$/i;
  const SLUG_DATE_TAIL_RE = /-(?:20\d{2}(?:-\d{2}-\d{2}|\.\d{2}\.\d{2})|20\d{6}|\d{6})$/;
  const SLUG_STAGE_TAIL_RE = /-(?:preview|latest|exp|experimental)(?:-\d{2,8}(?:-\d{2})?)?$/i;
  const SLUG_EFFORT_MOD_TAIL_RE = /(?:-(?:reasoning|thinking|think|effort|tiered))+$/i;
  const SLUG_EFFORT_BEFORE_RE = /^(.+?)((?:-(?:reasoning|thinking|think|effort|tiered))*)-(off|none|minimal|low|medium|high|xhigh|max|ultra)$/i;
  const SLUG_EFFORT_MOD_AUTO_RE = /^(.+?)(?:-(?:reasoning|thinking|think|effort|tiered))+-auto$/i;
  const SLUG_EFFORT_AFTER_RE = /^(.+?)-(off|none|minimal|low|medium|high|xhigh|max|ultra)(?:-(?:reasoning|thinking|think|effort|tiered))+$/i;
  const CAT_PAREN_DATE_RE = /^(?:20\d{2}[-./]\d{2}[-./]\d{2}|20\d{6}|\d{6})$/;
  const CAT_DATE_TAIL_RE = /(?:\s*[-_]\s*|\s+)(?:20\d{2}[-./]\d{2}[-./]\d{2}|20\d{6}|\d{6})$/;
  const CAT_STAGE_TAIL_RE = /(?:\s*[-_]\s*|\s+)(?:(?:preview|exp|experimental)[\s_-]+\d{2,8}(?:-\d{2})?|latest(?:[-_\s]version|[\s_-]+\d{2,8}(?:-\d{2})?)?)$/i;
  const CAT_EFFORT_MOD_TAIL_RE = /(?:[\s_-]+(?:reasoning|thinking|think|effort|tiered))+$/i;
  const CAT_EFFORT_BEFORE_RE = /^(.+?)((?:[\s_-]+(?:reasoning|thinking|think|effort|tiered))+)[\s_-]+(off|none|minimal|low|medium|high|xhigh|max|ultra|auto)$/i;
  const CAT_EFFORT_AFTER_RE = /^(.+?)[\s_-]+(off|none|minimal|low|medium|high|xhigh|max|ultra)(?:[\s_-]+(?:reasoning|thinking|think|effort|tiered))+$/i;
  const EFFORT_ZH = { off: "关闭", none: "关闭", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高", ultra: "极致", auto: "自动" };
  const EFFORT_LABEL = new Proxy(EFFORT_ZH, { get(t, p) { return typeof p === "string" && Object.prototype.hasOwnProperty.call(t, p) ? tx("effort." + p, t[p]) : t[p]; } });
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
  function compactEffortLabel(raw) {
    const eff = normalizeEffortValue(raw);
    if (!eff) return "";
    if (typeof EFFORT_LABEL !== "undefined" && EFFORT_LABEL[eff]) return EFFORT_LABEL[eff];
    return eff;
  }
  function prettifyModelTokens(tokens) {
    return tokens.filter(Boolean).map((tok) => {
      const low = tok.toLowerCase();
      if (MODEL_WORD_CASE[low]) return MODEL_WORD_CASE[low];
      if (/^[vr]\d+(?:\.\d+)*$/i.test(tok)) return tok.toUpperCase();
      if (/^\d+(?:\.\d+)?[bm]$/i.test(tok)) return tok.toUpperCase();
      if (/^\d+(\.\d+)*$/.test(tok)) return tok;
      return tok.charAt(0).toUpperCase() + tok.slice(1);
    }).join(" ");
  }
  function formatPublicModelSlug(slug) {
    const low = slug.toLowerCase();
    // Claude: claude-opus-4-6 -> Opus 4.6, claude-3-5-sonnet -> Sonnet 3.5
    let m = low.match(/^claude-(opus|sonnet|haiku)(?:-(\d+)(?:[-.](\d+))?)?(?:-(.+))?$/);
    if (m) {
      const tier = m[1].charAt(0).toUpperCase() + m[1].slice(1);
      const ver = m[2] ? (m[3] ? `${m[2]}.${m[3]}` : m[2]) : "";
      const rest = m[4] ? prettifyModelTokens(m[4].split("-")) : "";
      return [tier, ver, rest].filter(Boolean).join(" ");
    }
    m = low.match(/^claude-(\d+)(?:[-.](\d+))?-(opus|sonnet|haiku)(?:-(.+))?$/);
    if (m) {
      const tier = m[3].charAt(0).toUpperCase() + m[3].slice(1);
      const ver = m[2] ? `${m[1]}.${m[2]}` : m[1];
      const rest = m[4] ? prettifyModelTokens(m[4].split("-")) : "";
      return [tier, ver, rest].filter(Boolean).join(" ");
    }
    // GPT: gpt-5.3-codex -> GPT-5.3 Codex, gpt-4o-mini -> GPT-4o Mini
    m = low.match(/^gpt-(\d+)(?:[-.](\d+))?([a-z])?(?:-(.+))?$/);
    if (m) {
      const ver = m[2] ? `${m[1]}.${m[2]}` : m[1];
      const head = `GPT-${ver}${m[3] || ""}`;
      const rest = m[4] ? prettifyModelTokens(m[4].split("-")) : "";
      return rest ? `${head} ${rest}` : head;
    }
    // Reasoning o-series: o1, o3, o3-mini, o4-mini
    m = low.match(/^(o\d+)(?:-(mini|pro))?(?:-(.+))?$/);
    if (m) {
      const head = m[2] ? `${m[1]}-${m[2]}` : m[1];
      const rest = m[3] ? prettifyModelTokens(m[3].split("-")) : "";
      return rest ? `${head} ${rest}` : head;
    }
    // Gemini: gemini-2.5-pro -> Gemini 2.5 Pro, gemini-2-5-flash -> Gemini 2.5 Flash
    m = low.match(/^gemini-(\d+)(?:[-.](\d+))?(?:-(.+))?$/);
    if (m) {
      const ver = m[2] ? `${m[1]}.${m[2]}` : m[1];
      const rest = m[3] ? prettifyModelTokens(m[3].split("-")) : "";
      return ["Gemini", ver, rest].filter(Boolean).join(" ");
    }
    // DeepSeek: deepseek-v3 -> DeepSeek V3, deepseek-r1 -> DeepSeek R1
    m = low.match(/^deepseek-([vr]\d+)(?:[-.](\d+))?(?:-(.+))?$/);
    if (m) {
      const ver = (m[2] ? `${m[1]}.${m[2]}` : m[1]).toUpperCase();
      const rest = m[3] ? prettifyModelTokens(m[3].split("-")) : "";
      return ["DeepSeek", ver, rest].filter(Boolean).join(" ");
    }
    m = low.match(/^deepseek-(.+)$/);
    if (m) {
      return "DeepSeek " + prettifyModelTokens(m[1].split("-"));
    }
    // GLM: glm-4.7 / glm-4-7 -> GLM-4.7
    m = low.match(/^glm-(\d+)(?:[-.](\d+))?(?:-(.+))?$/);
    if (m) {
      const head = `GLM-${m[2] ? `${m[1]}.${m[2]}` : m[1]}`;
      const rest = m[3] ? prettifyModelTokens(m[3].split("-")) : "";
      return rest ? `${head} ${rest}` : head;
    }
    // Qwen: qwen3-coder -> Qwen3 Coder, qwen2.5-coder -> Qwen2.5 Coder
    m = low.match(/^qwen(\d+(?:\.\d+)?)?(?:-(.+))?$/);
    if (m) {
      const head = m[1] ? `Qwen${m[1]}` : "Qwen";
      const rest = m[2] ? prettifyModelTokens(m[2].split("-")) : "";
      return rest ? `${head} ${rest}` : head;
    }
    return prettifyModelTokens(slug.split("-")) || slug;
  }
  function catalogModelLabelOf(rawId, info, kind) {
    if (!rawId) return "";
    const checkList = (list) => {
      if (!Array.isArray(list)) return "";
      const hit = list.find((m) => m && m.id === rawId);
      if (!hit) return "";
      const lbl = String(hit.label || hit.displayName || hit.display_name || "").trim();
      return lbl && lbl !== rawId ? lbl : "";
    };
    const fromInfo = checkList(info?.models);
    if (fromInfo) return fromInfo;
    if (kind) {
      const p = pluginById.get(kind) || pluginById.get(String(kind).toLowerCase());
      const fromPlug = checkList(p?.models);
      if (fromPlug) return fromPlug;
    }
    return "";
  }
  function formatEffortTitle(eff) {
    if (!eff) return "";
    return MODEL_WORD_CASE[eff] || (eff.charAt(0).toUpperCase() + eff.slice(1));
  }
  function parseParenEffort(inner) {
    const cleaned = String(inner || "").trim().replace(/[:=]+/g, " ").replace(/[_-]+/g, " ").replace(/\s+/g, " ");
    if (!cleaned) return "";
    const direct = normalizeEffortValue(cleaned);
    if (direct && (EFFORT_WORDS_SET.has(direct) || (typeof EFFORT_LABEL !== "undefined" && !!EFFORT_LABEL[direct]))) {
      return direct;
    }
    const toks = cleaned.split(" ").filter(Boolean);
    if (toks.length >= 2 && toks.length <= 4) {
      const nonMod = toks.filter((t) => !EFFORT_MODIFIER_WORD_RE.test(t));
      if (nonMod.length === 1 && nonMod.length < toks.length) {
        const eff = normalizeEffortValue(nonMod[0]);
        if (eff && (EFFORT_WORDS_SET.has(eff) || (typeof EFFORT_LABEL !== "undefined" && !!EFFORT_LABEL[eff]))) {
          return eff;
        }
      }
    }
    return "";
  }
  function isSlugLikeCatalogLabel(s) {
    if (!s) return false;
    if (/(?:^|\S)[:/]\S/.test(s)) return true;
    if (s.includes("_")) return true;
    if (/[a-z]/.test(s) && !/[A-Z]/.test(s)) return true;
    if (!/\s/.test(s) && s.includes("-") && s.split("-").filter(Boolean).length >= 3) return true;
    for (const tok of s.split(/\s+/)) {
      if (tok.includes("-") && /[a-z]/.test(tok) && !/[A-Z]/.test(tok) && !/^o\d+-(?:mini|pro)$/.test(tok)) {
        return true;
      }
    }
    return false;
  }
  function normalizeModelSlug(rawText, effort, initialStrippedEffort = false) {
    let s = String(rawText || "").trim();
    if (/(?:^|\S)\/\S/.test(s)) s = s.split("/").pop().trim();
    let embeddedEffort = "";
    let strippedEffort = !!initialStrippedEffort;
    const brk = s.match(/^(.+?)\[([^\]]*)\]$/);
    if (brk) {
      s = brk[1].trim();
      const em = brk[2].match(/(?:^|[,;\s])effort=([a-z0-9_-]+)/i);
      if (em) {
        embeddedEffort = normalizeEffortValue(em[1]);
        if (embeddedEffort) strippedEffort = true;
      }
    }
    const colEff = s.match(/^(.+):(off|none|minimal|low|medium|high|xhigh|max|ultra|auto)$/i);
    if (colEff) {
      s = colEff[1].trim();
      if (!embeddedEffort) embeddedEffort = normalizeEffortValue(colEff[2]);
      strippedEffort = true;
    }
    if (s.includes(":")) {
      const segs = s.split(":").map((x) => x.trim()).filter(Boolean);
      if (segs.length) s = segs[segs.length - 1];
    }
    s = s.replace(/[\s_]+/g, "-").replace(/-+/g, "-").replace(/^-|-$/g, "").trim();
    const knownEff = effort || embeddedEffort;
    for (let pass = 0; pass < 8; pass++) {
      const prev = s;
      const mBefore = s.match(SLUG_EFFORT_BEFORE_RE);
      if (mBefore) {
        const basePart = mBefore[1].trim();
        const hasMod = !!mBefore[2];
        const tokEff = normalizeEffortValue(mBefore[3]);
        const baseTokCount = basePart.split("-").filter(Boolean).length;
        const allowStrip = hasMod
          || (knownEff && tokEff === knownEff)
          || (tokEff !== "max" && (baseTokCount >= 2 || /^o\d+/i.test(basePart)))
          || (tokEff === "max" && baseTokCount >= 3);
        if (allowStrip && basePart) {
          if (!embeddedEffort) embeddedEffort = tokEff;
          strippedEffort = true;
          s = basePart;
          continue;
        }
      }
      const mAuto = s.match(SLUG_EFFORT_MOD_AUTO_RE);
      if (mAuto && mAuto[1].trim()) {
        if (!embeddedEffort) embeddedEffort = "auto";
        strippedEffort = true;
        s = mAuto[1].trim();
        continue;
      }
      const mAfter = s.match(SLUG_EFFORT_AFTER_RE);
      if (mAfter && mAfter[1].trim()) {
        const basePart = mAfter[1].trim();
        const tokEff = normalizeEffortValue(mAfter[2]);
        if (!embeddedEffort) embeddedEffort = tokEff;
        strippedEffort = true;
        s = basePart;
        continue;
      }
      if (strippedEffort) {
        const strippedMod = s.replace(SLUG_EFFORT_MOD_TAIL_RE, "").trim();
        if (strippedMod && strippedMod !== s) { s = strippedMod; continue; }
      }
      let next = s.replace(SLUG_DATE_TAIL_RE, "");
      if (next && next !== s) { s = next; continue; }
      next = s.replace(SLUG_STAGE_TAIL_RE, "");
      if (next && next !== s) { s = next; continue; }
      if (s === prev) break;
    }
    return { slug: s, embeddedEffort, strippedEffort };
  }
  function cleanCatalogModelLabel(catLbl, effort, keepEffortInName) {
    let name = String(catLbl || "").trim().replace(/^(?:\[[^\]]+\]\s*)+/, "").trim();
    let extractedEff = "";
    let strippedEffort = false;
    for (let pass = 0; pass < 8; pass++) {
      const prev = name;
      const mParen = name.match(/^(.*\S)\s*\(([^)]+)\)$/);
      if (mParen) {
        const inner = mParen[2].trim();
        if (CAT_PAREN_DATE_RE.test(inner)) {
          name = mParen[1].trim();
          continue;
        }
        const tailEff = parseParenEffort(inner);
        if (tailEff) {
          if (!extractedEff) extractedEff = tailEff;
          strippedEffort = true;
          name = mParen[1].trim();
          continue;
        }
      }
      const mBrk = name.match(/^(.+?)\s*\[([^\]]*)\]$/);
      if (mBrk) {
        const em = mBrk[2].match(/(?:^|[,;\s])effort=([a-z0-9_-]+)/i);
        if (em) {
          const brkEff = normalizeEffortValue(em[1]);
          if (brkEff) {
            if (!extractedEff) extractedEff = brkEff;
            strippedEffort = true;
            name = mBrk[1].trim();
            continue;
          }
        }
      }
      const mCol = name.match(/^(.+):(off|none|minimal|low|medium|high|xhigh|max|ultra|auto)$/i);
      if (mCol) {
        if (!extractedEff) extractedEff = normalizeEffortValue(mCol[2]);
        strippedEffort = true;
        name = mCol[1].trim();
        continue;
      }
      const mBefore = name.match(CAT_EFFORT_BEFORE_RE);
      if (mBefore && mBefore[1].trim()) {
        if (!extractedEff) extractedEff = normalizeEffortValue(mBefore[3]);
        strippedEffort = true;
        name = mBefore[1].trim();
        continue;
      }
      const mAfter = name.match(CAT_EFFORT_AFTER_RE);
      if (mAfter && mAfter[1].trim()) {
        if (!extractedEff) extractedEff = normalizeEffortValue(mAfter[2]);
        strippedEffort = true;
        name = mAfter[1].trim();
        continue;
      }
      if (strippedEffort) {
        const noMod = name.replace(CAT_EFFORT_MOD_TAIL_RE, "").trim();
        if (noMod && noMod !== name) { name = noMod; continue; }
      }
      let next = name.replace(CAT_DATE_TAIL_RE, "").trim();
      if (next && next !== name) { name = next; continue; }
      next = name.replace(CAT_STAGE_TAIL_RE, "").trim();
      if (next && next !== name) { name = next; continue; }
      if (name === prev) break;
    }
    if (isSlugLikeCatalogLabel(name)) {
      const norm = normalizeModelSlug(name, effort || extractedEff, strippedEffort);
      if (!extractedEff && norm.embeddedEffort) extractedEff = norm.embeddedEffort;
      if (norm.strippedEffort) strippedEffort = true;
      name = norm.slug ? formatPublicModelSlug(norm.slug) : name;
    }
    const finalEffort = effort || extractedEff;
    if (!keepEffortInName && finalEffort) {
      const effLbl = compactEffortLabel(finalEffort);
      for (const w of [finalEffort, effLbl]) {
        if (!w) continue;
        const escW = w.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
        const next = name.replace(new RegExp(`(?:\\s*\\(${escW}\\)|\\s+${escW})$`, "i"), "").trim();
        if (next && next !== name) {
          name = next.replace(CAT_EFFORT_MOD_TAIL_RE, "").trim() || next;
          break;
        }
      }
    }
    if (keepEffortInName && extractedEff) {
      const effTitle = formatEffortTitle(extractedEff);
      const escT = effTitle.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      if (!new RegExp(`\\(${escT}\\)$`, "i").test(name)) {
        name = `${name} (${effTitle})`;
      }
    }
    return { name, effort: finalEffort };
  }
  // A Claude Code session keeps its Magpie on the model ID (magpie_engines.go). Its agent kind stays "claude".
  const MAGPIE_SOURCE_RE = /@([a-z0-9][a-z0-9-]*-[0-9a-f]{10})$/;
  function modelCatalogKind(kind, model) {
    const source = kind === "claude" && MAGPIE_SOURCE_RE.exec(model)?.[1];
    return source ? "claude-" + source : kind;
  }
  function friendlyModelDisplay(rawModelId, opts = {}) {
    const rawId = String(rawModelId || "").trim();
    const keepEffortInName = !!opts.keepEffortInName;
    let effort = normalizeEffortValue(opts.effort);
    if (!rawId || rawId.toLowerCase() === "default") {
      return { name: "", effort, rawId: "", fromCatalog: false };
    }
    const explicitLbl = String(opts.label || opts.displayName || opts.display_name || "").trim();
    const catLbl = (explicitLbl && explicitLbl !== rawId ? explicitLbl : "")
      || catalogModelLabelOf(rawId, opts.info, opts.kind);
    if (catLbl) {
      const cleaned = cleanCatalogModelLabel(catLbl, effort, keepEffortInName);
      if (cleaned.name && cleaned.name.toLowerCase() !== "default") {
        return { name: cleaned.name, effort: cleaned.effort, rawId, fromCatalog: true };
      }
    }
    if (rawId.includes(" ") && !isSlugLikeCatalogLabel(rawId)) {
      const cleaned = cleanCatalogModelLabel(rawId, effort, keepEffortInName);
      if (cleaned.name && cleaned.name.toLowerCase() !== "default") {
        return { name: cleaned.name, effort: cleaned.effort, rawId, fromCatalog: false };
      }
    }
    const bare = rawId.replace(MAGPIE_SOURCE_RE, "");
    const norm = normalizeModelSlug(bare, effort);
    const embeddedEffort = norm.embeddedEffort;
    if (!effort && embeddedEffort) effort = embeddedEffort;
    let pretty = norm.slug ? formatPublicModelSlug(norm.slug) : bare;
    if (!pretty || pretty.toLowerCase() === "default") {
      return { name: "", effort, rawId, fromCatalog: false };
    }
    if (keepEffortInName && embeddedEffort) {
      pretty = `${pretty} (${formatEffortTitle(embeddedEffort)})`;
    }
    return { name: pretty, effort, rawId, fromCatalog: false };
  }
  function friendlyCatalogModelName(m, opts = {}) {
    const id = typeof m === "string" ? m : String(m?.id || "");
    const label = m && typeof m === "object" ? (m.label || m.displayName || m.display_name) : "";
    return friendlyModelDisplay(id, { ...opts, label, keepEffortInName: opts.keepEffortInName !== false }).name || id.split("/").pop();
  }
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
    const fm = modelId
      ? friendlyModelDisplay(modelId, { info, kind, effort, keepEffortInName: false })
      : { name: "", effort, rawId: "" };
    const modelName = fm.name;
    if (!effort && fm.effort) effort = fm.effort;
    const engineName = engineDisplayName(kind);
    const effortLabel = compactEffortLabel(effort);
    const label = modelId ? (opts.label || catalogModelLabelOf(modelId, info, kind)) : "";
    return { kind, engineName, modelId, rawModelId: fm.rawId || modelId, label, modelName, isDefaultModel, effort, effortLabel };
  }
  function renderEngineModelBadge(opts = {}) {
    const info = resolveCompactModelAndEffort(opts);
    const { kind, engineName, rawModelId, label, modelName, effortLabel } = info;
    if (!kind && !modelName && !effortLabel) return { ...info, html: "", text: "", tip: "" };
    const cls = opts.className ? `eng-meta ${opts.className}` : "eng-meta";
    const parts = [];
    if (kind && !opts.omitIcon) {
      parts.push(`<span class="eng-ico"${engineName ? ` role="img" title="${esc(engineName)}" aria-label="${esc(engineName)}"` : ' aria-hidden="true"'}>${engineGlyph(kind)}</span>`);
    }
    if (modelName) parts.push(`<span class="eng-model">${esc(modelName)}</span>`);
    if (effortLabel) parts.push(`${modelName ? '<span class="eng-sep" aria-hidden="true">·</span>' : ""}<span class="eng-effort">${esc(effortLabel)}</span>`);
    const full = label || modelName;
    const tip = [engineName, full, rawModelId !== full && rawModelId !== modelName ? rawModelId : "", effortLabel].filter(Boolean).join(" · ");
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
  // /api/state + SSE "state"/"state_delta", and this Hub's polled /api/external
  // and /api/history. Every REST fetch mints a monotonic client request
  // sequence paired with the channel's SSE generation and current loginSeq;
  // payload + ETag commit atomically only if no newer SSE frame, newer REST
  // response, or login reset landed in between.
  const snapshotChannels = {
    super: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
    state: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
    external: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
    history: { reqSeq: 0, appliedReqSeq: 0, sseGen: 0, lastAppliedSource: "" },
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
    if (etagKey && apiEtags.has(etagKey)) {
      headers["If-None-Match"] = apiEtags.get(etagKey);
    }
    const t = timeoutSignal(opts.timeout);
    let signal = t.signal;
    let combinedAbort = null;
    if (opts.signal) {
      if (opts.signal.aborted) {
        t.clear();
        const abErr = new Error("aborted");
        abErr.name = "AbortError";
        abErr.aborted = true;
        throw abErr;
      }
      if (typeof AbortController !== "undefined") {
        const ac = new AbortController();
        const onExt = () => ac.abort(opts.signal.reason);
        const onTmo = () => ac.abort(t.signal?.reason);
        opts.signal.addEventListener("abort", onExt, { once: true });
        if (t.signal) t.signal.addEventListener("abort", onTmo, { once: true });
        signal = ac.signal;
        combinedAbort = () => {
          opts.signal.removeEventListener("abort", onExt);
          if (t.signal) t.signal.removeEventListener("abort", onTmo);
        };
      } else {
        signal = opts.signal;
      }
    }
    let res;
    try {
      res = await fetch(r.url, {
        method,
        headers, body: r.body,
        credentials: r.hub ? "omit" : "same-origin",
        ...(opts.keepalive ? { keepalive: true } : {}),
        ...(opts.priority ? { priority: opts.priority } : {}),
        ...(r.hub ? {} : { redirect: "manual" }),
        signal,
      });
    } catch (err) {
      if (opts.signal?.aborted) {
        const abErr = new Error("aborted", { cause: err });
        abErr.name = "AbortError";
        abErr.aborted = true;
        throw abErr;
      }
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
      return API_NOT_MODIFIED;
    }
    let raw = "", data = {}, jsonOk = false;
    if (typeof res.text === "function") {
      raw = await res.text().catch((err) => { throw r.hub ? err : Object.assign(hubLostError(err), { transient: false }); }); // cut off halfway: it ran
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
      attachSnapshotRestResponse(snapTicket, data, res.headers?.get?.("ETag") || "");
    } else if (etagKey) {
      const et = res.headers?.get?.("ETag");
      if (et) apiEtags.set(etagKey, et);
    }
    if (!r.hub && method !== "GET" && (String(path).startsWith("/api/super/") || String(path).startsWith("/api/memory/"))) {
      apiEtags.clear();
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
        try { document.body.append(back, pop); } catch {}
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
      setPopoverStyle(style, "transformOrigin", placedAbove ? "bottom left" : "top left", "transform-origin");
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
    const row = (o) => `<button type="button" class="po${o.selected ? " on" : ""}" role="option" aria-selected="${o.selected}" data-v="${esc(o.value)}" ${o.disabled ? "disabled" : ""}>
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

  // ───────────────────────────── directory picker (unified pick + free typing)
  const DIR_FOLDER_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3.5 6.5a2 2 0 0 1 2-2h4.2l2 2h6.8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/></svg>';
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
    <div class="dp-sheet-input">
      <input type="text" id="dp-sheet-input" class="mono" data-i18n-placeholder="set.cwdPh" placeholder="${esc(tx("set.cwdPh", "~ 或输入任意目录路径"))}" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false">
        </div>
        <div class="dp-sec" id="dp-recent-sec" hidden>
          <div class="dp-sec-h" data-i18n="dir.recent">${esc(tx("dir.recent", "常用 / 最近"))}</div>
      <div class="dp-recent" id="dp-recent"></div>
    </div>
    <div class="dp-nav">
      <button type="button" class="dp-nav-btn" id="dp-up" data-i18n-title="dir.up" data-i18n-aria="dir.up" title="${esc(tx("dir.up", "上一级"))}" aria-label="${esc(tx("dir.up", "上一级"))}">
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 18V6M7 11l5-5 5 5"/></svg>
      </button>
      <div class="dp-crumbs" id="dp-crumbs" data-i18n-aria="dir.crumbsAria" aria-label="${esc(tx("dir.crumbsAria", "当前路径"))}"></div>
      <button type="button" class="dp-nav-btn" id="dp-hidden-btn" data-i18n-title="dir.hiddenTitle" title="${esc(tx("dir.hiddenTitle", "显示以 . 开头的隐藏目录"))}" aria-pressed="false">.*</button>
    </div>
    <div class="dp-body" id="dp-body"></div>
    <div class="dp-note" id="dp-note" hidden></div>
    <footer class="dp-foot">
      <span class="dp-cur" id="dp-cur">~</span>
      <button type="button" class="btn primary small dp-use" id="dp-use" data-i18n="dir.useCur">${esc(tx("dir.useCur", "选定当前目录"))}</button>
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

  let dirCtx = null; // { input, btn, wrap, opts, machine, showHidden, reqSeq, data, hiIndex, debounce, loadTimer }
  const dpSheetInput = $("#dp-sheet-input", dirPop);

  function clearDirDesktopStyles() {
    clearPopoverAnchorStyles(dirPop, ["width", "left", "right", "top", "bottom", "max-height"]);
  }

  function positionDirPop() {
    if (!dirCtx || dirPop.hidden) return;
    const sheetMode = narrow();
    dirPop.classList.toggle("sheet", sheetMode);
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
      if (!d || seen.has(d)) return;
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

  function renderDirPop() {
    if (!dirCtx) return;
    const machine = dirCtx.machine || "";
    const mInfo = (state.machines || []).find((m) => m.id === machine);
    const mOnline = dirCtx.data ? !dirCtx.data.offline : (mInfo ? (mInfo.local ? state.ok !== false : !!mInfo.online) : true);
    const mLabel = mInfo ? (mInfo.local ? mInfo.name + tx("common.hubSuffix", "（hub）") : mInfo.name) : (machine || tx("common.localMachine", "本机"));
    $("#dp-mach", dirPop).innerHTML = `<span class="dot ${mOnline ? "online" : "offline"}"></span><span>${esc(mLabel)}</span>`;

    const data = dirCtx.data;
    const shortcuts = mergeDirShortcuts(machine, data, dirCtx.opts.shortcuts?.() || []);
    const curVal = dirCtx.input.value.trim();
    const curDisp = tildeForMachine(curVal || "~", machine, data?.home);
    const recSec = $("#dp-recent-sec", dirPop);
    recSec.hidden = !shortcuts.length;
    $("#dp-recent", dirPop).innerHTML = shortcuts.map((sc) =>
      `<button type="button" class="dp-chip${sc.display === curDisp ? " on" : ""}" data-dp-pick="${esc(sc.display)}" title="${esc(sc.display)}"><span class="dp-chip-t">${esc(sc.display)}</span>${sc.label ? `<span class="dp-chip-tag">${esc(sc.label)}</span>` : ""}</button>`
    ).join("");

    const browseDisp = data?.browse_display || data?.display || curDisp || "~";
    const crumbs = buildDirBreadcrumbs(browseDisp, data?.browse_path || data?.path || "", data?.home || "");
    const crumbsEl = $("#dp-crumbs", dirPop);
    crumbsEl.innerHTML = crumbs.map((c, i) =>
      `${i > 0 ? '<span class="dp-sep" aria-hidden="true">/</span>' : ""}<button type="button" class="dp-crumb${i === crumbs.length - 1 ? " cur" : ""}" data-dp-go="${esc(c.path)}">${esc(c.label)}</button>`
    ).join("");
    crumbsEl.scrollLeft = crumbsEl.scrollWidth;

    const upBtn = $("#dp-up", dirPop);
    const upTarget = data?.parent_display || data?.parent || "";
    upBtn.disabled = !upTarget || !!data?.offline;
    upBtn.dataset.dpGo = upTarget;

    const hidBtn = $("#dp-hidden-btn", dirPop);
    const effHidden = !!(dirCtx.showHidden || data?.hidden);
    hidBtn.classList.toggle("on", effHidden);
    hidBtn.setAttribute("aria-pressed", String(effHidden));

    const body = $("#dp-body", dirPop);
    if (dirCtx.loading && !data) {
      body.innerHTML = `<div class="dp-empty">${esc(tx("dir.reading", "正在读取目录…"))}</div>`;
    } else if (data?.offline) {
      body.innerHTML = `<div class="dp-empty">${esc(tx("dir.offline", "这台电脑当前离线，可点上方常用目录或直接手动输入路径"))}</div>`;
    } else if (data && data.dirs.length) {
      const hi = dirCtx.hiIndex;
      body.innerHTML = `<ul class="dp-list" role="listbox" aria-label="${esc(tx("dir.subdirsAria", "子目录"))}">${data.dirs.map((d, i) =>
        `<li><button type="button" class="dp-item${i === hi ? " hi" : ""}" role="option" aria-selected="${i === hi}" data-dp-enter="${esc(d)}"><span class="dp-ico">${DIR_FOLDER_SVG}</span><span class="dp-name">${esc(d)}</span>${DIR_CHEV_SVG}</button></li>`
      ).join("")}</ul>`;
    } else if (data) {
      body.innerHTML = `<div class="dp-empty">${data.prefix ? esc(tx("dir.noMatch", "「{prefix}」下没有匹配的子目录，可直接手输使用", { prefix: data.prefix })) : esc(tx("dir.noSubdirs", "当前目录下没有子目录"))}</div>`;
    } else {
      body.innerHTML = `<div class="dp-empty">${esc(tx("dir.typeAny", "可直接输入任意目录路径"))}</div>`;
    }

    const noteEl = $("#dp-note", dirPop);
    const noteText = data?.note || "";
    noteEl.hidden = !noteText;
    noteEl.className = "dp-note" + (data?.offline ? " warn" : "");
    noteEl.textContent = noteText;

    const commitPath = dirCommitPath(dirCtx);
    const useBtn = $("#dp-use", dirPop);
    $("#dp-cur", dirPop).textContent = commitPath;
    $("#dp-cur", dirPop).title = commitPath;
    useBtn.dataset.dpCommit = commitPath;
    useBtn.textContent = data && !data.exists && curVal ? tx("dir.usePath", "使用此路径") : tx("dir.useCur", "选定当前目录");
    positionDirPop();
  }

  // What the footer picks: the browsed folder, or a typed path that does not exist (yet).
  function dirCommitPath(ctx) {
    const cur = ctx.input.value.trim(), data = ctx.data;
    return data && !data.exists && cur ? cur : (data?.browse_display || cur || "~");
  }

  async function loadDirPop(targetPath, opts = {}) {
    if (!dirCtx) return;
    const ctx = dirCtx;
    const seq = ++ctx.reqSeq;
    if (opts.syncInput) ctx.browsed = true; // a folder gone to in the picker, which Enter then picks
    const p = targetPath !== undefined ? targetPath : ctx.input.value;
    ctx.hiIndex = -1;
    clearTimeout(ctx.loadTimer);
    ctx.loadTimer = setTimeout(() => {
      if (dirCtx === ctx && ctx.reqSeq === seq && !ctx.data) {
        ctx.loading = true;
        renderDirPop();
      }
    }, 120);
    const q = new URLSearchParams();
    q.set("path", p || "~");
    if (ctx.machine) q.set("machine", ctx.machine);
    if (ctx.showHidden) q.set("hidden", "1");
    try {
      // opts.local: the caller's machines belong to this hub, so a "!peer" in the path never reroutes.
      const r = await api("/api/dirs?" + q.toString(), { local: !!ctx.opts.local });
      if (dirCtx !== ctx || ctx.reqSeq !== seq) return;
      clearTimeout(ctx.loadTimer);
      ctx.loading = false;
      ctx.data = {
        ...r,
        dirs: Array.isArray(r.dirs) ? r.dirs : [],
        recent: Array.isArray(r.recent) ? r.recent : [],
      };
      // Browsing only looks: the field changes when a folder is picked (commitDirChoice) or typed.
      if (opts.syncInput && ctx.data.browse_display && !dirPop.hidden && dirPop.classList.contains("sheet")) dpSheetInput.value = ctx.data.browse_display;
      renderDirPop();
    } catch {
      if (dirCtx !== ctx || ctx.reqSeq !== seq) return;
      clearTimeout(ctx.loadTimer);
      ctx.loading = false;
      ctx.data = {
        path: p || "~", display: p || "~", browse_path: p || "~", browse_display: p || "~",
        exists: false, offline: true, dirs: [], recent: [],
        note: tx("dir.cantList", "无法读取目录列表，仍可直接手动输入路径"),
      };
      renderDirPop();
    }
  }

  function commitDirChoice(pathVal) {
    if (!dirCtx) return;
    const ctx = dirCtx;
    const v = String(pathVal || "").trim() || "~";
    ctx.input.value = v;
    recordRecentDir(ctx.machine, v);
    closeDirPick(false);
    ctx.input.dispatchEvent(new Event("input", { bubbles: true }));
    ctx.input.dispatchEvent(new Event("change", { bubbles: true }));
    ctx.opts.onPick?.(v);
  }

  function openDirPick(input, { focusSheet = false } = {}) {
    const ctrl = input?._dir;
    if (!ctrl) return;
    closePick();
    if (dirCtx && dirCtx.input !== input) closeDirPick(false);
    const host = input.closest("dialog[open]") || document.body;
    const machine = ctrl.opts.getMachine?.() || "";
    const changedMachine = !dirCtx || dirCtx.machine !== machine;
    if (!dirCtx) {
      dirCtx = {
        input, btn: ctrl.btn, wrap: ctrl.wrap, opts: ctrl.opts,
        machine, showHidden: false, reqSeq: 0, data: null, loading: false, hiIndex: -1, debounce: null, loadTimer: null,
      };
    } else {
      dirCtx.machine = machine;
      if (changedMachine) { dirCtx.data = null; dirCtx.showHidden = false; }
    }
    dirPop.hidden = false;
    ctrl.btn.setAttribute("aria-expanded", "true");
    dpSheetInput.value = input.value;
    renderDirPop();
    if (host.tagName === "DIALOG") trackOverlayDuringDialogAnim(host, positionDirPop);
    loadDirPop(input.value);
    if (narrow()) {
      if (focusSheet) setTimeout(() => { dpSheetInput.focus({ preventScroll: true }); dpSheetInput.setSelectionRange?.(dpSheetInput.value.length, dpSheetInput.value.length); }, 20);
      else input.blur?.();
    }
  }

  function closeDirPick(refocus = false) {
    if (!dirCtx) return;
    dirPop._cancelSheetDrag?.();
    cancelOverlayAnimTrack();
    const ctx = dirCtx;
    const focusTarget = document.activeElement === ctx.btn ? ctx.btn : ctx.input;
    clearTimeout(ctx.debounce);
    clearTimeout(ctx.loadTimer);
    ctx.btn.setAttribute("aria-expanded", "false");
    dirCtx = null;
    syncOverlayLayer(dirPop, dirBack, { showPop: false, showBack: false });
    if (refocus) focusTarget.focus({ preventScroll: true });
  }

  dirPop.addEventListener("mousedown", (e) => {
    // Keep desktop input focus stable while clicking navigation buttons inside the dropdown.
    if (!dirPop.classList.contains("sheet") && !e.target.closest("input")) e.preventDefault();
  });
  dirPop.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && !e.isComposing && e.keyCode !== 229) {
      e.preventDefault();
      e.stopPropagation();
      closeDirPick(!narrow());
    }
  });
  dirPop.addEventListener("click", (e) => {
    if (!dirCtx) return;
    if (e.target.closest("#dp-close")) { closeDirPick(!narrow()); return; }
    const pick = e.target.closest("[data-dp-pick]");
    if (pick) { commitDirChoice(pick.dataset.dpPick); return; }
    const use = e.target.closest("#dp-use");
    if (use) { commitDirChoice(use.dataset.dpCommit); return; }
    if (e.target.closest("#dp-hidden-btn")) {
      dirCtx.showHidden = !dirCtx.showHidden;
      const cur = dirCtx.data?.browse_display || dirCtx.input.value || "~";
      loadDirPop(cur);
      return;
    }
    const go = e.target.closest("[data-dp-go]");
    if (go && !go.disabled && go.dataset.dpGo) {
      loadDirPop(go.dataset.dpGo, { syncInput: true });
      return;
    }
    const enter = e.target.closest("[data-dp-enter]");
    if (enter) {
      const base = dirCtx.data?.browse_display || dirCtx.input.value || "~";
      const next = joinDirPath(base, enter.dataset.dpEnter);
      loadDirPop(next, { syncInput: true });
    }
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
  dpSheetInput.addEventListener("input", () => {
    if (!dirCtx) return;
    dirCtx.input.value = dpSheetInput.value;
    dirCtx.input.dispatchEvent(new Event("input", { bubbles: true }));
    clearTimeout(dirCtx.debounce);
    dirCtx.debounce = setTimeout(() => loadDirPop(dpSheetInput.value), 180);
  });
  dpSheetInput.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); closeDirPick(false); return; }
    if (e.key === "Enter") {
      e.preventDefault();
      if (e.isComposing || e.keyCode === 229) return;
      commitDirChoice(dpSheetInput.value);
    }
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || e.isComposing || e.keyCode === 229) return;
    if (dirCtx) {
      e.preventDefault();
      e.stopPropagation();
      closeDirPick(!narrow());
      return;
    }
    if (pickOpen) {
      e.preventDefault();
      e.stopPropagation();
      closePick(true);
    }
  }, true);
  document.addEventListener("pointerdown", (e) => {
    if (dirCtx && !dirPop.contains(e.target) && !dirCtx.wrap.contains(e.target)) closeDirPick(false);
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
      open: (focusSheet = false) => openDirPick(input, { focusSheet }),
      close: () => { if (dirCtx?.input === input) closeDirPick(false); },
      refresh: () => {
        if (dirCtx?.input !== input) return;
        const m = ctrl.opts.getMachine?.() || "";
        if (dirCtx.machine !== m) {
          dirCtx.machine = m;
          dirCtx.data = null;
          dirCtx.showHidden = false;
        }
        dpSheetInput.value = input.value;
        loadDirPop(input.value);
      },
    };
    input._dir = ctrl;

    btn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (dirCtx?.input === input) closeDirPick(!narrow());
      else openDirPick(input, { focusSheet: false });
    });
    btn.addEventListener("keydown", (e) => {
      if ((e.key === "ArrowDown" || e.key === "ArrowUp") && dirCtx?.input !== input) {
        e.preventDefault();
        openDirPick(input, { focusSheet: false });
      }
    });
    // opts.autoOpen === false: only the folder button and ArrowUp/Down open the picker, never focus/click.
    input.addEventListener("focus", () => {
      if (ctrl.opts.autoOpen !== false && !narrow()) openDirPick(input, { focusSheet: false });
    });
    input.addEventListener("click", () => {
      if (ctrl.opts.autoOpen === false) return;
      if (narrow()) openDirPick(input, { focusSheet: true });
      else if (dirCtx?.input !== input) openDirPick(input, { focusSheet: false });
    });
    input.addEventListener("input", () => {
      if (dirCtx?.input !== input) return;
      if (dirPop.classList.contains("sheet")) dpSheetInput.value = input.value;
      clearTimeout(dirCtx.debounce);
      dirCtx.debounce = setTimeout(() => loadDirPop(input.value), 180);
    });
    input.addEventListener("keydown", (e) => {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (dirCtx?.input !== input) { openDirPick(input, { focusSheet: false }); return; }
        const n = dirCtx.data?.dirs?.length || 0;
        if (!n) return;
        dirCtx.hiIndex = (dirCtx.hiIndex + (e.key === "ArrowDown" ? 1 : -1) + n) % n;
        renderDirPop();
        $(".dp-item.hi", dirPop)?.scrollIntoView({ block: "nearest" });
        return;
      }
      if (e.key === "Escape" && dirCtx?.input === input) {
        e.preventDefault();
        e.stopPropagation();
        closeDirPick(true);
        return;
      }
      if (e.key === "Enter" && dirCtx?.input === input) {
        if (e.isComposing || e.keyCode === 229) return;
        if (dirCtx.hiIndex >= 0 && dirCtx.data?.dirs?.[dirCtx.hiIndex]) {
          e.preventDefault();
          const base = dirCtx.data.browse_display || input.value || "~";
          loadDirPop(joinDirPath(base, dirCtx.data.dirs[dirCtx.hiIndex]), { syncInput: true });
          return;
        }
        // The folder browsed to, as the footer would pick it; with none, the field stays. A form still submits.
        if (dirCtx.browsed) commitDirChoice(dirCommitPath(dirCtx));
        else closeDirPick(false);
      }
    });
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
  function dismissToastsWhere(pred) {
    const host = $("#toasts");
    if (!host || !host.children?.length) return 0;
    let count = 0;
    for (const el of [...host.children]) {
      if (!el || !pred(el)) continue;
      if (typeof el._dismiss === "function") el._dismiss(false);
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
    if (conn && [...host.children].some((el) => el.dataset?.toastKey === conn.key)) return;
    opts = conn ? { ...opts, ...conn } : opts;
    const key = opts?.key ? String(opts.key) : "";
    const kindStr = String(kind || "");
    if (key) {
      dismissToastsWhere((el) => el.dataset?.toastKey === key);
    } else if (text) { // but one with an offer stands for its own message or session
      dismissToastsWhere((el) => !el.dataset?.toastKey && !el.querySelector?.(".toast-act") && el.dataset?.msg === text && (el.dataset?.toastKind || "") === kindStr);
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
      act.addEventListener("click", () => { ran = true; dismiss(true); opts.action.run(); });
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
    const dismiss = (manual = false) => {
      clearTimeout(timer);
      if (t._gone) return;
      t._gone = true;
      const hadFocus = !!(document.activeElement && (document.activeElement === t || t.contains?.(document.activeElement)));
      const nextBtn = hadFocus ? (t.nextElementSibling?.querySelector?.(".toast-x") || t.previousElementSibling?.querySelector?.(".toast-x")) : null;
      t.remove();
      syncToastPopover(host);
      if (hadFocus && (manual || nextBtn || toastPriorFocus?.isConnected)) {
        if (nextBtn) nextBtn.focus?.({ preventScroll: true });
        else if (toastPriorFocus?.isConnected) { toastPriorFocus.focus?.({ preventScroll: true }); toastPriorFocus = null; }
      }
      if (!ran) opts?.action?.unused?.();
    };
    t._dismiss = dismiss;
    const arm = (ms = ttl) => {
      clearTimeout(timer);
      if (hovered || focused) return;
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
      const first = host.firstElementChild;
      if (typeof first?._dismiss === "function") first._dismiss(false);
      else first?.remove();
    }
    host.append(t);
    syncToastPopover(host, { promoteTopLayer: true });
    if (hasAriaNotify) {
      try { document.ariaNotify(text, { priority: kind === "attn" ? "high" : "normal" }); } catch {}
    }
    arm();
    return dismiss;
  }

