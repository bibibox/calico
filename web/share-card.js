/* Calico — Chat Message Share Card Studio (Standalone zero-dependency module)
   Pure frontend Canvas 2D 2x Retina renderer with true pixel redaction,
   context switching (with-q / reply-only / multi), auto-sanitization,
   scannable ISO 18004 QR footer, 6 official coats x light/dark sync,
   and Safari-safe synchronous ClipboardItem + fallback PNG preview.
   Bridged with app.js via window.__calicoShareCard. */
(() => {
  "use strict";

  const REPO_URL = "https://github.com/bibibox/calico";
  const REPO_DISPLAY = "github.com/bibibox/calico";
  const MAX_MULTI_SELECT = 8;
  const MAX_MULTI_CANDIDATES = 12;
  const MAX_CODE_LINES = 44;
  const SAFARI_MAX_CANVAS_AREA = 16000000;

  const $ = (s, el = document) => (el && typeof el.querySelector === "function" ? el.querySelector(s) : null);
  const $$ = (s, el = document) => (el && typeof el.querySelectorAll === "function" ? Array.from(el.querySelectorAll(s)) : []);
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[c]));
  const interp = (tpl, vars) => (!vars ? String(tpl ?? "") : String(tpl ?? "").replace(/\{([a-zA-Z0-9_]+)\}/g, (m, k) => (vars[k] !== undefined && vars[k] !== null ? String(vars[k]) : m)));
  const SHARE_I18N = {
    zh: {
      "share.modalTitle": "生成对话分享图",
      "share.modalCloseAria": "关闭分享图弹窗",
      "share.ctxLabel": "上下文范围",
      "share.ctxWithQ": "含提问",
      "share.ctxWithQEmpty": "当前消息无关联提问",
      "share.ctxWithQUserSelf": "自己的消息无关联提问",
      "share.ctxReplyOnly": "仅回复",
      "share.ctxMsgOnly": "仅此条",
      "share.ctxExcerptOnly": "仅摘录",
      "share.ctxMulti": "连选多条",
      "share.selStripActive": "当前仅分享所选摘录",
      "share.selStripFull": "当前为完整消息",
      "share.selStripMulti": "多条模式展示完整消息",
      "share.selUseFull": "切回完整消息",
      "share.selRestoreExcerpt": "恢复所选摘录",
      "share.selBadge": "精选摘录",
      "share.modeSelection": "精选摘录",
      "share.modeQASelection": "问答 · 精选摘录",
      "share.multiHint": "勾选要收入分享图的相邻消息（最多 {max} 条）",
      "share.multiCount": "已连选 {n} 条",
      "share.optEyebrow": "显示话题眉标",
      "share.optEyebrowSub": "便于阅读者快速了解上下文",
      "share.privacyLabel": "隐私保护与打码",
      "share.optHideUser": "隐藏提问者与时间",
      "share.optHideUserSub": "匿名展示，隐去时间标识",
      "share.optSanitize": "自动脱敏路径与敏感词",
      "share.optSanitizeSub": "遮蔽本地路径、密钥、IP 与环境变量",
      "share.redactIdle": "点击卡片任意段落可局部打码",
      "share.redactIdlePng": "点左下角「局部打码」可点选遮挡段落",
      "share.redactCount": "已手动局部打码 {n} 处（点击可恢复）",
      "share.redactReset": "重置",
      "share.redactResetToast": "已恢复全部手动打码段落",
      "share.redactOverlay": "已打码 · 点击恢复",
      "share.redactCanvas": "REDACTED · 已隐私打码",
      "share.redactClickTitle": "点击切换此段打码",
      "share.stampLabel": "品牌底栏",
      "share.optStamp": "展示来源印章与二维码",
      "share.optStampSub": "极细分割线 · 开源仓入口",
      "share.brandTitle": "Calico · 你的个人 Super Agent",
      "share.brandSub": "开源 · 本地优先",
      "share.brandUrlHint": "扫码查看开源项目",
      "share.stageHint": "点击卡片正文任意段可局部打码",
      "share.pngPreviewHint": "右键可拷贝图片、长按可保存 · 纯前端本地绘制 2× PNG",
      "share.pngAlt": "Calico 对话分享图预览",
      "share.redactModeBtn": "局部打码",
      "share.previewPng": "返回成图",
      "share.backToEdit": "局部打码",
      "share.copyBtn": "复制图片",
      "share.downloadBtn": "下载 PNG",
      "share.copiedToast": "已复制 2× 高清 PNG 到剪贴板",
      "share.copyHttpFallback": "当前为 HTTP 链接，浏览器限制写入剪贴板，可右键预览图复制或点下载 PNG",
      "share.copyFallbackToast": "当前环境限制写入剪贴板，可右键预览图复制或点下载 PNG",
      "share.downloadedToast": "已开始下载 2× 高清 PNG",
      "share.iosSaveHint": "已生成 2× 高清 PNG，可长按图片存储到相册或点击下载",
      "share.renderFailed": "生成分享图失败，请重试",
      "share.anonUser": "提问者 · 已匿名",
      "share.badgeSingle": "单条摘录",
      "share.badgeMulti": "对话摘录",
      "share.qSeal": "问",
      "share.aTag": "答",
      "share.modeQA": "问答",
      "share.modeExcerpt": "摘录",
      "share.defaultTopic": "对话摘录",
      "share.imageChip": "图片 · {name}",
      "share.imageLabel": "图片",
      "share.imageTagSingle": "[图片]",
      "share.imageTagMulti": "[图片 ×{n}]",
      "share.attachTagSingle": "[附件]",
      "share.attachTagMulti": "[附件 ×{n}]",
      "share.attachChip": "附件 · {n} 个文件",
      "share.moreLines": "… 其余 {n} 行已省略",
      "share.themeLight": "浅色",
      "share.themeDark": "深色",
      "share.coat.border-calico": "三花猫",
      "share.coat.shiba": "橘猫",
      "share.coat.husky": "银渐层",
      "share.coat.russian-blue": "俄蓝",
      "share.coat.ragdoll": "布偶",
      "share.coat.black-cat": "黑猫",
    },
    en: {
      "share.modalTitle": "Share conversation",
      "share.modalCloseAria": "Close share card dialog",
      "share.ctxLabel": "Context",
      "share.ctxWithQ": "With prompt",
      "share.ctxWithQEmpty": "No linked prompt for this message",
      "share.ctxWithQUserSelf": "No linked prompt for your own message",
      "share.ctxReplyOnly": "Reply only",
      "share.ctxMsgOnly": "This message",
      "share.ctxExcerptOnly": "Excerpt only",
      "share.ctxMulti": "Multi-select",
      "share.selStripActive": "Sharing selected excerpt",
      "share.selStripFull": "Showing full message",
      "share.selStripMulti": "Multi-select uses full messages",
      "share.selUseFull": "Use full message",
      "share.selRestoreExcerpt": "Restore excerpt",
      "share.selBadge": "Selection",
      "share.modeSelection": "Selection",
      "share.modeQASelection": "Q&A · Selection",
      "share.multiHint": "Pick nearby messages to include (up to {max})",
      "share.multiCount": "{n} messages",
      "share.optEyebrow": "Show topic header",
      "share.optEyebrowSub": "Give readers quick context",
      "share.privacyLabel": "Privacy & redaction",
      "share.optHideUser": "Hide author & time",
      "share.optHideUserSub": "Anonymize prompt label and timestamps",
      "share.optSanitize": "Auto-mask paths & secrets",
      "share.optSanitizeSub": "Mask file paths, tokens, IPs & env vars",
      "share.redactIdle": "Click any block on the card to redact",
      "share.redactIdlePng": "Click Redact blocks below to mask specific paragraphs",
      "share.redactCount": "{n} redacted (click to restore)",
      "share.redactReset": "Reset",
      "share.redactResetToast": "Cleared manual redactions",
      "share.redactOverlay": "Redacted · Click to restore",
      "share.redactCanvas": "REDACTED",
      "share.redactClickTitle": "Click to toggle redaction",
      "share.stampLabel": "Footer stamp",
      "share.optStamp": "Show Calico stamp & QR",
      "share.optStampSub": "Hairline divider · Open-source repo link",
      "share.brandTitle": "Calico · Your Personal Super Agent",
      "share.brandSub": "Open-source · Local-first",
      "share.brandUrlHint": "Scan to explore on GitHub",
      "share.stageHint": "Click any block to redact",
      "share.pngPreviewHint": "Right-click to copy or long-press to save · 2× PNG rendered locally",
      "share.pngAlt": "Calico conversation share image preview",
      "share.redactModeBtn": "Redact blocks",
      "share.previewPng": "Back to PNG",
      "share.backToEdit": "Redact blocks",
      "share.copyBtn": "Copy image",
      "share.downloadBtn": "Download PNG",
      "share.copiedToast": "Copied 2× PNG to clipboard",
      "share.copyHttpFallback": "HTTP connection blocks clipboard image write — right-click the preview image to copy or click Download PNG",
      "share.copyFallbackToast": "Clipboard image write is restricted here — right-click the preview image to copy or click Download PNG",
      "share.downloadedToast": "Downloading 2× PNG",
      "share.iosSaveHint": "2× PNG ready — long-press image to save or tap Download",
      "share.renderFailed": "Failed to render share image",
      "share.anonUser": "Anonymous",
      "share.badgeSingle": "Excerpt",
      "share.badgeMulti": "Thread excerpt",
      "share.qSeal": "Q",
      "share.aTag": "A",
      "share.modeQA": "Q&A",
      "share.modeExcerpt": "Excerpt",
      "share.defaultTopic": "Conversation",
      "share.imageChip": "Image · {name}",
      "share.imageLabel": "Image",
      "share.imageTagSingle": "[Image]",
      "share.imageTagMulti": "[Images ×{n}]",
      "share.attachTagSingle": "[Attachment]",
      "share.attachTagMulti": "[Attachments ×{n}]",
      "share.attachChip": "{n} attachment(s)",
      "share.moreLines": "… {n} more lines omitted",
      "share.themeLight": "Light",
      "share.themeDark": "Dark",
      "share.coat.border-calico": "Calico",
      "share.coat.shiba": "Ginger",
      "share.coat.husky": "Silver Shaded",
      "share.coat.russian-blue": "Russian Blue",
      "share.coat.ragdoll": "Ragdoll",
      "share.coat.black-cat": "Black Cat",
    },
  };
  function registerShareI18n() {
    const I = typeof window !== "undefined" ? window.CalicoI18n : null;
    if (!I?.D) return;
    for (const lang of ["zh", "en"]) {
      const dst = I.D[lang];
      const src = SHARE_I18N[lang];
      if (!dst || !src) continue;
      for (const k of Object.keys(src)) {
        if (!Object.prototype.hasOwnProperty.call(dst, k)) dst[k] = src[k];
      }
    }
  }
  registerShareI18n();
  const curLang = () => (typeof window !== "undefined" && window.CalicoI18n ? window.CalicoI18n.getLang() : "zh");
  const tr = (key, fallback, vars) => {
    const I = typeof window !== "undefined" ? window.CalicoI18n : null;
    const lang = curLang() === "en" ? "en" : "zh";
    const localTpl = SHARE_I18N[lang]?.[key];
    if (I?.t) {
      const hasShared = !!(I.D?.[lang] && Object.prototype.hasOwnProperty.call(I.D[lang], key));
      if (hasShared || localTpl === undefined) return I.t(key, vars, localTpl ?? fallback);
    }
    return interp(localTpl ?? fallback, vars);
  };

  // Same-origin, document-relative so it resolves at the hub root.
  const CALICO_MARK_SRC = "icon.svg";
  const CALICO_MARK_IMG = `<img src="${CALICO_MARK_SRC}" alt="" aria-hidden="true">`;
  const STEP_DONE_SVG = `<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.4 6.2 5 8.8 9.7 3.6"/></svg>`;
  const STEP_ERR_SVG = `<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 3.1v3.4"/><circle cx="6" cy="9" r=".8" fill="currentColor" stroke="none"/></svg>`;
  const DETAILS_CHEV_SVG = `<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.8 4.4 6 7.6 9.2 4.4"/></svg>`;
  const SVG_NS = "http://www.w3.org/2000/svg";
  const XLINK_NS = "http://www.w3.org/1999/xlink";

  /* ──────────────────────────────────────────────────────────────────────────
     1. Real ISO/IEC 18004 QR Code Generator (Version 1–4, EC Level L, Byte)
        100% pure JS, zero dependencies, genuinely scannable by phone cameras.
     ────────────────────────────────────────────────────────────────────────── */
  const GF_EXP = new Uint8Array(512);
  const GF_LOG = new Uint8Array(256);
  (() => {
    let x = 1;
    for (let i = 0; i < 255; i++) {
      GF_EXP[i] = x;
      GF_LOG[x] = i;
      x <<= 1;
      if (x & 0x100) x ^= 0x11d;
    }
    for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
  })();

  function gfMul(a, b) {
    if (a === 0 || b === 0) return 0;
    return GF_EXP[GF_LOG[a] + GF_LOG[b]];
  }

  function rsGeneratorPoly(degree) {
    let poly = [1];
    for (let i = 0; i < degree; i++) {
      const next = new Array(poly.length + 1).fill(0);
      const factor = GF_EXP[i];
      for (let j = 0; j < poly.length; j++) {
        next[j] ^= poly[j];
        next[j + 1] ^= gfMul(poly[j], factor);
      }
      poly = next;
    }
    return poly;
  }

  function rsRemainder(data, ecLen) {
    const gen = rsGeneratorPoly(ecLen);
    const rem = new Uint8Array(ecLen);
    for (let i = 0; i < data.length; i++) {
      const factor = data[i] ^ rem[0];
      for (let j = 0; j < ecLen - 1; j++) rem[j] = rem[j + 1];
      rem[ecLen - 1] = 0;
      if (factor !== 0) {
        for (let j = 0; j < ecLen; j++) {
          rem[j] ^= gfMul(gen[j + 1], factor);
        }
      }
    }
    return rem;
  }

  const QR_VERSIONS_L = [
    { ver: 1, size: 21, dataCW: 19, ecCW: 7, maxBytes: 17, align: [] },
    { ver: 2, size: 25, dataCW: 34, ecCW: 10, maxBytes: 32, align: [18] },
    { ver: 3, size: 29, dataCW: 55, ecCW: 15, maxBytes: 53, align: [22] },
    { ver: 4, size: 33, dataCW: 80, ecCW: 20, maxBytes: 78, align: [26] },
  ];

  function encodeUtf8Bytes(str) {
    const s = String(str ?? "");
    if (typeof TextEncoder === "function") return Array.from(new TextEncoder().encode(s));
    const out = [];
    for (let i = 0; i < s.length; i++) {
      let c = s.charCodeAt(i);
      if (c < 0x80) out.push(c);
      else if (c < 0x800) out.push(0xc0 | (c >> 6), 0x80 | (c & 0x3f));
      else out.push(0xe0 | (c >> 12), 0x80 | ((c >> 6) & 0x3f), 0x80 | (c & 0x3f));
    }
    return out;
  }

  function qrMaskBit(mask, r, c) {
    switch (mask) {
      case 0: return (r + c) % 2 === 0;
      case 1: return r % 2 === 0;
      case 2: return c % 3 === 0;
      case 3: return (r + c) % 3 === 0;
      case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
      case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
      case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
      case 7: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
      default: return false;
    }
  }

  function qrFormatBitsL(mask) {
    const data5 = (0b01 << 3) | (mask & 7);
    let rem = data5 << 10;
    for (let b = 14; b >= 10; b--) {
      if ((rem >> b) & 1) rem ^= (0x537 << (b - 10));
    }
    return ((data5 << 10) | rem) ^ 0x5412;
  }

  function qrWriteFormat(grid, N, fmt) {
    const bit = (i) => (fmt >> i) & 1;
    // Copy 1 (top-left finder perimeter)
    for (let i = 0; i <= 5; i++) grid[8][i] = bit(14 - i);
    grid[8][7] = bit(8);
    grid[8][8] = bit(7);
    grid[7][8] = bit(6);
    for (let i = 0; i <= 5; i++) grid[5 - i][8] = bit(5 - i);
    // Copy 2 (bottom-left & top-right)
    for (let i = 0; i < 7; i++) grid[N - 1 - i][8] = bit(14 - i);
    for (let i = 0; i < 8; i++) grid[8][N - 8 + i] = bit(7 - i);
  }

  function qrPenalty(grid, N) {
    let score = 0;
    // Rule 1: runs of 5+ same-color modules
    for (let r = 0; r < N; r++) {
      let run = 1;
      for (let c = 1; c < N; c++) {
        if (grid[r][c] === grid[r][c - 1]) {
          run++;
          if (run === 5) score += 3;
          else if (run > 5) score += 1;
        } else {
          run = 1;
        }
      }
    }
    for (let c = 0; c < N; c++) {
      let run = 1;
      for (let r = 1; r < N; r++) {
        if (grid[r][c] === grid[r - 1][c]) {
          run++;
          if (run === 5) score += 3;
          else if (run > 5) score += 1;
        } else {
          run = 1;
        }
      }
    }
    // Rule 2: 2x2 blocks
    for (let r = 0; r < N - 1; r++) {
      for (let c = 0; c < N - 1; c++) {
        const v = grid[r][c];
        if (v === grid[r][c + 1] && v === grid[r + 1][c] && v === grid[r + 1][c + 1]) score += 3;
      }
    }
    // Rule 3: finder-like 1:1:3:1:1 patterns
    const matchFinderRun = (arr, idx) => {
      const p1 = arr[idx] === 1 && arr[idx + 1] === 0 && arr[idx + 2] === 1 && arr[idx + 3] === 1 && arr[idx + 4] === 1 && arr[idx + 5] === 0 && arr[idx + 6] === 1;
      if (!p1) return false;
      const leftW = idx >= 4 && !arr[idx - 1] && !arr[idx - 2] && !arr[idx - 3] && !arr[idx - 4];
      const rightW = idx + 10 < N && !arr[idx + 7] && !arr[idx + 8] && !arr[idx + 9] && !arr[idx + 10];
      return leftW || rightW;
    };
    for (let r = 0; r < N; r++) {
      for (let c = 0; c <= N - 7; c++) if (matchFinderRun(grid[r], c)) score += 40;
    }
    const colArr = new Uint8Array(N);
    for (let c = 0; c < N; c++) {
      for (let r = 0; r < N; r++) colArr[r] = grid[r][c];
      for (let r = 0; r <= N - 7; r++) if (matchFinderRun(colArr, r)) score += 40;
    }
    // Rule 4: dark/light balance
    let dark = 0;
    for (let r = 0; r < N; r++) for (let c = 0; c < N; c++) dark += grid[r][c];
    const pct = (dark * 100) / (N * N);
    score += Math.floor(Math.abs(pct - 50) / 5) * 10;
    return score;
  }

  const qrMatrixCache = new Map();

  function buildQrMatrix(text) {
    const key = String(text ?? "");
    if (qrMatrixCache.has(key)) return qrMatrixCache.get(key);

    let bytes = encodeUtf8Bytes(key);
    let spec = QR_VERSIONS_L.find((v) => bytes.length <= v.maxBytes);
    if (!spec) {
      spec = QR_VERSIONS_L[QR_VERSIONS_L.length - 1];
      bytes = bytes.slice(0, spec.maxBytes);
    }

    const N = spec.size;
    const bits = [];
    const pushBits = (val, len) => {
      for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
    };
    pushBits(0b0100, 4); // Byte mode
    pushBits(bytes.length, 8);
    for (let i = 0; i < bytes.length; i++) pushBits(bytes[i], 8);
    const maxDataBits = spec.dataCW * 8;
    const termLen = Math.min(4, maxDataBits - bits.length);
    for (let i = 0; i < termLen; i++) bits.push(0);
    while (bits.length % 8 !== 0) bits.push(0);

    const dataCW = new Uint8Array(spec.dataCW);
    let cwIdx = 0;
    for (let i = 0; i < bits.length; i += 8) {
      let b = 0;
      for (let k = 0; k < 8; k++) b = (b << 1) | bits[i + k];
      dataCW[cwIdx++] = b;
    }
    const padBytes = [0xec, 0x11];
    let padI = 0;
    while (cwIdx < spec.dataCW) {
      dataCW[cwIdx++] = padBytes[padI & 1];
      padI++;
    }

    const ecCW = rsRemainder(dataCW, spec.ecCW);
    const allCW = new Uint8Array(spec.dataCW + spec.ecCW);
    allCW.set(dataCW, 0);
    allCW.set(ecCW, spec.dataCW);

    const base = Array.from({ length: N }, () => new Uint8Array(N));
    const reserved = Array.from({ length: N }, () => new Uint8Array(N));

    const placeFinder = (r0, c0) => {
      for (let r = -1; r <= 7; r++) {
        for (let c = -1; c <= 7; c++) {
          const rr = r0 + r, cc = c0 + c;
          if (rr < 0 || rr >= N || cc < 0 || cc >= N) continue;
          reserved[rr][cc] = 1;
          const inBox = r >= 0 && r <= 6 && c >= 0 && c <= 6;
          if (!inBox) { base[rr][cc] = 0; continue; }
          const edge = r === 0 || r === 6 || c === 0 || c === 6;
          const core = r >= 2 && r <= 4 && c >= 2 && c <= 4;
          base[rr][cc] = (edge || core) ? 1 : 0;
        }
      }
    };
    placeFinder(0, 0);
    placeFinder(0, N - 7);
    placeFinder(N - 7, 0);

    for (const a of spec.align) {
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          const rr = a + dr, cc = a + dc;
          reserved[rr][cc] = 1;
          base[rr][cc] = Math.max(Math.abs(dr), Math.abs(dc)) === 1 ? 0 : 1;
        }
      }
    }

    for (let i = 8; i < N - 8; i++) {
      reserved[6][i] = 1;
      reserved[i][6] = 1;
      base[6][i] = i % 2 === 0 ? 1 : 0;
      base[i][6] = i % 2 === 0 ? 1 : 0;
    }

    // Dark module & format info reservations
    reserved[4 * spec.ver + 9][8] = 1;
    base[4 * spec.ver + 9][8] = 1;
    for (let i = 0; i <= 8; i++) {
      reserved[8][i] = 1;
      reserved[i][8] = 1;
    }
    for (let i = N - 8; i < N; i++) reserved[8][i] = 1;
    for (let i = N - 7; i < N; i++) reserved[i][8] = 1;

    // Place data + EC bits in standard upward/downward 2-col zig-zag
    const totalBits = allCW.length * 8;
    let bitIdx = 0;
    let dir = -1;
    for (let col = N - 1; col > 0; col -= 2) {
      if (col === 6) col--;
      for (let step = 0; step < N; step++) {
        const r = dir === -1 ? (N - 1 - step) : step;
        for (let d = 0; d < 2; d++) {
          const c = col - d;
          if (reserved[r][c]) continue;
          const bit = bitIdx < totalBits ? ((allCW[bitIdx >> 3] >> (7 - (bitIdx & 7))) & 1) : 0;
          base[r][c] = bit;
          bitIdx++;
        }
      }
      dir = -dir;
    }

    let bestGrid = null;
    let bestScore = Infinity;
    for (let mask = 0; mask < 8; mask++) {
      const cand = base.map((row) => row.slice());
      for (let r = 0; r < N; r++) {
        for (let c = 0; c < N; c++) {
          if (!reserved[r][c] && qrMaskBit(mask, r, c)) cand[r][c] ^= 1;
        }
      }
      qrWriteFormat(cand, N, qrFormatBitsL(mask));
      const sc = qrPenalty(cand, N);
      if (sc < bestScore) {
        bestScore = sc;
        bestGrid = cand;
      }
    }

    const result = bestGrid.map((row) => Array.from(row));
    qrMatrixCache.set(key, result);
    return result;
  }

  function qrToSvg(text) {
    const m = buildQrMatrix(text);
    const N = m.length;
    const quiet = 2;
    const vb = N + quiet * 2;
    const px = vb * 2;
    let d = "";
    for (let r = 0; r < N; r++) {
      let c = 0;
      while (c < N) {
        if (!m[r][c]) { c++; continue; }
        let run = 1;
        while (c + run < N && m[r][c + run]) run++;
        d += `M${c + quiet},${r + quiet}h${run}v1h-${run}z`;
        c += run;
      }
    }
    return `<svg class="sc-qr-svg" viewBox="0 0 ${vb} ${vb}" width="${px}" height="${px}" fill="currentColor" stroke="none" stroke-width="0" shape-rendering="crispEdges" aria-hidden="true"><rect class="sc-qr-bg" x="0" y="0" width="${vb}" height="${vb}" fill="var(--sc-qr-bg, #ffffff)" stroke="none"/><path class="sc-qr-fg" d="${d}" fill="currentColor" stroke="none"/></svg>`;
  }

  /* ──────────────────────────────────────────────────────────────────────────
     2. Calibrated 6 Coats × Light / Dark Swiss Broadsheet Palettes
        All text, muted, accent, status, code-ln & QR contrasts strictly ≥ 4.5:1.
     ────────────────────────────────────────────────────────────────────────── */
  const PALETTE_PRESETS = {
    "border-calico": {
      light: {
        bg: "#f7f5f0", bg2: "#efeae0", bg3: "#e6e0d4", stageBg: "#ebe8e0", cardBg: "#f7f5f0",
        tableHead: "#f1ede4",
        codePillBg: "#eeeae0", codePillBorder: "#d4cec1", codePillFg: "#1d1c1a", codePillRadius: 2,
        ruleStrong: "#191816", ruleMid: "#8e897f", line: "#d8d3c8", line2: "#bfb9ac",
        fg: "#141413", fg2: "#44423d", fg3: "#646159",
        accent: "#b8332a", onAccent: "#fcfbf8",
        ok: "#1d6a42", attn: "#9a4708", danger: "#b8332a",
        codeBg: "#f1ede4", codeHead: "#e8e3d8", codeFg: "#1f1e1b", codeLn: "#635f57",
        redactBg: "#e5e0d4", redactFg: "#524f47",
        qrBg: "#fcfbf8", qrFg: "#141413", qrBorder: "#191816",
      },
      dark: {
        bg: "#111113", bg2: "#1a1a1e", bg3: "#232329", stageBg: "#09090b", cardBg: "#111113",
        tableHead: "#1a1a1e",
        codePillBg: "#212127", codePillBorder: "#363640", codePillFg: "#efece4", codePillRadius: 2,
        ruleStrong: "#d8d4cb", ruleMid: "#5b5853", line: "#2a2a31", line2: "#3d3d46",
        fg: "#efece4", fg2: "#b6b2a8", fg3: "#918d84",
        accent: "#d96255", onAccent: "#111113",
        ok: "#62bf89", attn: "#e3a352", danger: "#e06c60",
        codeBg: "#18181c", codeHead: "#212127", codeFg: "#e7e4dc", codeLn: "#949087",
        redactBg: "#232329", redactFg: "#a6a298",
        qrBg: "#c6c2b8", qrFg: "#111113", qrBorder: "#4e4c48",
      },
    },
    shiba: {
      light: {
        bg: "#f9f3e6", bg2: "#f0e7d4", bg3: "#e7ddc8", stageBg: "#ede4d2", cardBg: "#f9f3e6",
        tableHead: "#f2ead9",
        codePillBg: "#eee4d0", codePillBorder: "#d3c4a9", codePillFg: "#241c15", codePillRadius: 2,
        ruleStrong: "#281f17", ruleMid: "#8e7d69", line: "#ded2bc", line2: "#c7b698",
        fg: "#241c15", fg2: "#524436", fg3: "#6b5a49",
        accent: "#9e441f", onAccent: "#fffbf7",
        ok: "#246642", attn: "#9a4218", danger: "#b42318",
        codeBg: "#f2ead9", codeHead: "#e7ddc8", codeFg: "#2c2118", codeLn: "#665645",
        redactBg: "#e4d8c1", redactFg: "#544535",
        qrBg: "#fcf9f1", qrFg: "#241c15", qrBorder: "#281f17",
      },
      dark: {
        bg: "#181410", bg2: "#221c17", bg3: "#2b241e", stageBg: "#110e0b", cardBg: "#181410",
        tableHead: "#221c17",
        codePillBg: "#2a231d", codePillBorder: "#43382e", codePillFg: "#f1e9dc", codePillRadius: 2,
        ruleStrong: "#ded4c5", ruleMid: "#6b5e50", line: "#312922", line2: "#463b31",
        fg: "#f1e9dc", fg2: "#bfb1a0", fg3: "#9c8d7c",
        accent: "#d88354", onAccent: "#181410",
        ok: "#6eb588", attn: "#e3a054", danger: "#e3827a",
        codeBg: "#1f1a15", codeHead: "#29221c", codeFg: "#e9dfce", codeLn: "#9b8c7b",
        redactBg: "#2d251e", redactFg: "#b0a18f",
        qrBg: "#ccc2b2", qrFg: "#181410", qrBorder: "#56493d",
      },
    },
    husky: {
      light: {
        bg: "#f3f6fa", bg2: "#e8eff6", bg3: "#dfe7f1", stageBg: "#e6edf5", cardBg: "#f3f6fa",
        tableHead: "#ebf1f7",
        codePillBg: "#e6edf5", codePillBorder: "#c5d3e3", codePillFg: "#141d27", codePillRadius: 2,
        ruleStrong: "#172230", ruleMid: "#7d8ea3", line: "#d4dfec", line2: "#b9c8da",
        fg: "#141d27", fg2: "#404f61", fg3: "#56667a",
        accent: "#2c547e", onAccent: "#f9fbfe",
        ok: "#1e6652", attn: "#9a4708", danger: "#b42318",
        codeBg: "#ebf1f7", codeHead: "#dfe7f1", codeFg: "#1b2736", codeLn: "#536377",
        redactBg: "#dae3ee", redactFg: "#455568",
        qrBg: "#fafcff", qrFg: "#141d27", qrBorder: "#172230",
      },
      dark: {
        bg: "#10151c", bg2: "#18202b", bg3: "#202a38", stageBg: "#0a0e13", cardBg: "#10151c",
        tableHead: "#18202b",
        codePillBg: "#202a38", codePillBorder: "#344459", codePillFg: "#eaf0f7", codePillRadius: 2,
        ruleStrong: "#cfd9e6", ruleMid: "#53647a", line: "#242f3e", line2: "#35455b",
        fg: "#eaf0f7", fg2: "#aab9ca", fg3: "#8a9bae",
        accent: "#7ba6d4", onAccent: "#10151c",
        ok: "#63b49c", attn: "#e3a352", danger: "#e3827a",
        codeBg: "#161d27", codeHead: "#202a38", codeFg: "#dce6f2", codeLn: "#8c9db0",
        redactBg: "#222c3a", redactFg: "#9fb0c4",
        qrBg: "#bec8d4", qrFg: "#10151c", qrBorder: "#45556b",
      },
    },
    "russian-blue": {
      light: {
        bg: "#f2f6f5", bg2: "#e6eeee", bg3: "#dde6e6", stageBg: "#e4eceb", cardBg: "#f2f6f5",
        tableHead: "#e9f0ef",
        codePillBg: "#e4eceb", codePillBorder: "#c1d1d0", codePillFg: "#141f1e", codePillRadius: 2,
        ruleStrong: "#162423", ruleMid: "#798f8e", line: "#d1dedd", line2: "#b6c8c7",
        fg: "#141f1e", fg2: "#3e5150", fg3: "#536665",
        accent: "#285b56", onAccent: "#f8fcfb",
        ok: "#20674b", attn: "#9a4708", danger: "#b42318",
        codeBg: "#e9f0ef", codeHead: "#dde6e6", codeFg: "#1a2a28", codeLn: "#506362",
        redactBg: "#d7e2e1", redactFg: "#425554",
        qrBg: "#f9fcfc", qrFg: "#141f1e", qrBorder: "#162423",
      },
      dark: {
        bg: "#101515", bg2: "#182121", bg3: "#202b2b", stageBg: "#0a0e0e", cardBg: "#101515",
        tableHead: "#182121",
        codePillBg: "#202b2b", codePillBorder: "#354747", codePillFg: "#e9f1f1", codePillRadius: 2,
        ruleStrong: "#cedbdb", ruleMid: "#516666", line: "#243030", line2: "#364848",
        fg: "#e9f1f1", fg2: "#a7b9b8", fg3: "#879b9a",
        accent: "#79b0a9", onAccent: "#101515",
        ok: "#66b593", attn: "#e3a352", danger: "#e3827a",
        codeBg: "#161e1e", codeHead: "#202b2b", codeFg: "#dae8e7", codeLn: "#8a9e9d",
        redactBg: "#222d2d", redactFg: "#9db1b0",
        qrBg: "#bec9c8", qrFg: "#101515", qrBorder: "#455959",
      },
    },
    ragdoll: {
      light: {
        bg: "#f7f5fa", bg2: "#edeaf4", bg3: "#e5e0ef", stageBg: "#eae6f2", cardBg: "#f7f5fa",
        tableHead: "#f0edf6",
        codePillBg: "#ebe7f2", codePillBorder: "#cfc7de", codePillFg: "#1b1824", codePillRadius: 2,
        ruleStrong: "#201c2b", ruleMid: "#87809c", line: "#dcd7e8", line2: "#c3bbd4",
        fg: "#1b1824", fg2: "#4b465d", fg3: "#625c76",
        accent: "#544b79", onAccent: "#fcfbfe",
        ok: "#226655", attn: "#9a4708", danger: "#b42318",
        codeBg: "#f0edf6", codeHead: "#e5e0ef", codeFg: "#231f30", codeLn: "#5f5973",
        redactBg: "#e0daea", redactFg: "#4e4861",
        qrBg: "#fcfbfe", qrFg: "#1b1824", qrBorder: "#201c2b",
      },
      dark: {
        bg: "#13121a", bg2: "#1d1b27", bg3: "#262333", stageBg: "#0d0c12", cardBg: "#13121a",
        tableHead: "#1d1b27",
        codePillBg: "#262333", codePillBorder: "#3e3952", codePillFg: "#efecf6", codePillRadius: 2,
        ruleStrong: "#d6d1e3", ruleMid: "#5d5773", line: "#2b2838", line2: "#3f3a52",
        fg: "#efecf6", fg2: "#b2acc4", fg3: "#928ca6",
        accent: "#a399ce", onAccent: "#13121a",
        ok: "#65b6a2", attn: "#e3a352", danger: "#e3827a",
        codeBg: "#1a1824", codeHead: "#252232", codeFg: "#e2ddf0", codeLn: "#948ea8",
        redactBg: "#282436", redactFg: "#a6a0bc",
        qrBg: "#c6c2d1", qrFg: "#13121a", qrBorder: "#4c4761",
      },
    },
    "black-cat": {
      light: {
        bg: "#f5f5f7", bg2: "#eaeaf0", bg3: "#e3e3e9", stageBg: "#e8e8ee", cardBg: "#f5f5f7",
        tableHead: "#eeeef2",
        codePillBg: "#e8e8ee", codePillBorder: "#cccdd6", codePillFg: "#121215", codePillRadius: 2,
        ruleStrong: "#141418", ruleMid: "#82828e", line: "#d8d8e0", line2: "#bebec9",
        fg: "#121215", fg2: "#44444d", fg3: "#5d5d67",
        accent: "#8c5c05", onAccent: "#fffdf8",
        ok: "#1f6647", attn: "#8c5c05", danger: "#b42318",
        codeBg: "#eeeef2", codeHead: "#e3e3e9", codeFg: "#1b1b21", codeLn: "#5b5b65",
        redactBg: "#dedee5", redactFg: "#4b4b54",
        qrBg: "#fcfcfd", qrFg: "#121215", qrBorder: "#141418",
      },
      dark: {
        bg: "#0e0e10", bg2: "#18181c", bg3: "#212127", stageBg: "#070709", cardBg: "#0e0e10",
        tableHead: "#18181c",
        codePillBg: "#212127", codePillBorder: "#373742", codePillFg: "#f2f2ee", codePillRadius: 2,
        ruleStrong: "#d6d6dc", ruleMid: "#5b5b66", line: "#27272e", line2: "#3b3b46",
        fg: "#f2f2ee", fg2: "#b4b4ba", fg3: "#909099",
        accent: "#dda642", onAccent: "#0e0e10",
        ok: "#64b58d", attn: "#dda642", danger: "#e3827a",
        codeBg: "#151519", codeHead: "#202026", codeFg: "#e6e6e2", codeLn: "#92929b",
        redactBg: "#23232a", redactFg: "#a4a4ad",
        qrBg: "#c5c5cb", qrFg: "#0e0e10", qrBorder: "#4a4a55",
      },
    },
  };

  const FONT_STACKS = {
    sans: '-apple-system, BlinkMacSystemFont, "Inter", "PingFang SC", "Noto Sans CJK SC", "Hiragino Sans GB", "Segoe UI", sans-serif',
    serif: 'ui-serif, Georgia, "Songti SC", "STSong", "Noto Serif CJK SC", "Source Han Serif SC", serif',
    mono: '"SF Mono", "JetBrains Mono", "Noto Sans Mono", ui-monospace, Menlo, Consolas, monospace',
  };

  function getActiveAppearance() {
    const root = typeof document !== "undefined" ? document.documentElement : null;
    const rawTheme = root?.dataset?.theme || "";
    const isDark = rawTheme === "dark"
      || (rawTheme !== "light" && typeof matchMedia === "function" && !!matchMedia("(prefers-color-scheme: dark)")?.matches);
    const rawCoat = root?.dataset?.coat || "border-calico";
    const coat = Object.prototype.hasOwnProperty.call(PALETTE_PRESETS, rawCoat) ? rawCoat : "border-calico";
    const rawFont = root?.dataset?.font || "sans";
    const fontKey = Object.prototype.hasOwnProperty.call(FONT_STACKS, rawFont) ? rawFont : "sans";
    return { theme: isDark ? "dark" : "light", isDark, coat, fontKey };
  }

  function resolvePalette() {
    const app = getActiveAppearance();
    const base = Object.assign({}, PALETTE_PRESETS[app.coat][app.theme]);
    base.theme = app.theme;
    base.isDark = app.isDark;
    base.coat = app.coat;
    base.bodyFont = FONT_STACKS[app.fontKey] || FONT_STACKS.sans;
    base.monoFont = FONT_STACKS.mono;
    return base;
  }

  function formatAppearanceBadge(app) {
    const coatName = tr(`share.coat.${app.coat}`, app.coat);
    const themeName = app.isDark ? tr("share.themeDark", "深色") : tr("share.themeLight", "浅色");
    return `${coatName} · ${themeName}`;
  }

  /* ──────────────────────────────────────────────────────────────────────────
     3. Auto-Sanitization & Markdown Block / Inline AST Parser
     ────────────────────────────────────────────────────────────────────────── */
  const SENSITIVE_PATTERNS = [
    // API keys, bearer tokens, secret assignments
    /\bBearer\s+[A-Za-z0-9._~+/=-]{8,}/g,
    /\b(?:sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{10,}|xox[baprs]-[A-Za-z0-9-]{8,}|AKIA[0-9A-Z]{12,})\b/g,
    /\b(?:api[_-]?key|access[_-]?token|auth[_-]?token|secret[_-]?key|client[_-]?secret|password|passwd)\s*[:=]\s*[^\s,;'"`]+/gi,
    // Private & loopback IPs (with optional port)
    /\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|127\.0\.0\.1)(?::\d{1,5})?\b/g,
    // Email addresses
    /\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b/g,
    // File paths (Unix home/abs/relative repo paths & Windows drive paths)
    /(?:~\/|\/(?:Users|home|data\d*|var|etc|opt|srv|tmp|mnt)\/|\.\.?\/|(?:src|pkg|internal|cmd|web|app|lib|config|migration|scripts)\/)[\w@./:+~-]+/g,
    /[A-Za-z]:\\(?:[^\s\\'"`<>|]+\\)+[^\s\\'"`<>|]*/g,
    // Schema.table, git branch prefixes, env var assignments
    /\bpublic\.[a-zA-Z_][\w]*/g,
    /\b(?:feat|fix|chore|hotfix|release)\/[A-Za-z0-9._/-]+/g,
    /\b[A-Z][A-Z0-9_]{3,}=[^\s,;'"`]+/g,
  ];

  function splitSensitiveSegments(text, sanitize) {
    const s = String(text ?? "");
    if (!sanitize || !s) return [{ kind: "text", text: s }];
    const ranges = [];
    for (const re of SENSITIVE_PATTERNS) {
      re.lastIndex = 0;
      let m;
      while ((m = re.exec(s)) !== null) {
        if (!m[0]) break;
        ranges.push([m.index, m.index + m[0].length]);
      }
    }
    if (!ranges.length) return [{ kind: "text", text: s }];
    ranges.sort((a, b) => a[0] - b[0] || b[1] - a[1]);
    const merged = [];
    for (const r of ranges) {
      if (!merged.length || r[0] > merged[merged.length - 1][1]) {
        merged.push([r[0], r[1]]);
      } else if (r[1] > merged[merged.length - 1][1]) {
        merged[merged.length - 1][1] = r[1];
      }
    }
    const out = [];
    let pos = 0;
    for (const [start, end] of merged) {
      if (start > pos) out.push({ kind: "text", text: s.slice(pos, start) });
      out.push({ kind: "masked", text: "•••" });
      pos = end;
    }
    if (pos < s.length) out.push({ kind: "text", text: s.slice(pos) });
    return out;
  }

  function isSensitiveInlineCode(code) {
    const c = String(code || "");
    if (!c) return false;
    for (const re of SENSITIVE_PATTERNS) {
      re.lastIndex = 0;
      if (re.test(c)) return true;
    }
    return /(?:^|\/)[A-Za-z0-9._-]+\.[a-z0-9]{1,5}:\d+$/i.test(c) || /^(?:GET|POST|PUT|PATCH|DELETE)\s+\/\S+/.test(c);
  }

  function tokenizeInline(raw, sanitize = false, baseStyle = null, depth = 0) {
    const s = String(raw ?? "").replace(/<br\s*\/?>/gi, "\n");
    if (!s) return [];
    const style = baseStyle || { bold: false, italic: false, strike: false, link: false };
    const tokens = [];
    const makeTextKind = (st) => (st.bold ? "bold" : (st.italic ? "italic" : "text"));
    const applyStyleFlags = (tok, st) => {
      if (st.bold) tok.bold = true;
      if (st.italic) tok.italic = true;
      if (st.strike) tok.strike = true;
      if (st.link) tok.link = true;
      return tok;
    };
    const pushPlain = (str, st = style) => {
      if (!str) return;
      const kind = makeTextKind(st);
      if (!sanitize) {
        tokens.push(applyStyleFlags({ kind, text: str }, st));
        return;
      }
      for (const seg of splitSensitiveSegments(str, true)) {
        if (seg.kind === "masked") tokens.push({ kind: "masked", text: "•••" });
        else if (seg.text) tokens.push(applyStyleFlags({ kind, text: seg.text }, st));
      }
    };
    const pushCode = (code, st = style) => {
      if (sanitize && isSensitiveInlineCode(code)) {
        tokens.push({ kind: "masked", text: "•••" });
      } else {
        tokens.push(applyStyleFlags({ kind: "code", text: code }, st));
      }
    };
    const pushNested = (inner, nextStyle) => {
      if (!inner) return;
      if (depth >= 3) {
        pushPlain(inner, nextStyle);
        return;
      }
      for (const tok of tokenizeInline(inner, sanitize, nextStyle, depth + 1)) {
        tokens.push(tok);
      }
    };
    // Match: `code` | <kbd>key</kbd> | [image:path] | ![alt](target) | [label](target) | ***bold+italic*** | **`code`** | **bold** | __bold__ | *italic* | ~~strike~~
    const re = /`([^`\n]+)`|<kbd>([^<\n]+)<\/kbd>|\[image:([^\]]+)\]|!\[([^\]\n]*)\]\(((?:[^()\s]|\([^()\s]*\))+)\)|\[([^\]\n]+)\]\(((?:[^()\s]|\([^()\s]*\))+)\)|\*\*\*([^*\n]+)\*\*\*|\*\*`([^`\n]+)`\*\*|\*\*((?:(?!\*\*).)+?)\*\*|__([^_\n]+)__|(?<![\w*])\*([^*\n]+)\*(?![\w*])|~~([^~\n]+)~~/gi;
    let last = 0;
    let m;
    while ((m = re.exec(s)) !== null) {
      if (m.index > last) pushPlain(s.slice(last, m.index), style);
      if (m[1] !== undefined) {
        pushCode(m[1], style);
      } else if (m[2] !== undefined) {
        pushCode(m[2].trim(), style);
      } else if (m[3] !== undefined) {
        const base = String(m[3]).split("/").pop() || tr("share.imageLabel", "图片");
        tokens.push({ kind: "code", text: tr("share.imageChip", "图片 · {name}", { name: sanitize ? "•••" : base }) });
      } else if (m[4] !== undefined) {
        const alt = String(m[4] || "").trim();
        const fileBase = String(m[5] || "").split(/[?#]/)[0].split("/").pop() || tr("share.imageLabel", "图片");
        const label = alt || fileBase;
        tokens.push({ kind: "code", text: tr("share.imageChip", "图片 · {name}", { name: sanitize ? "•••" : label }) });
      } else if (m[6] !== undefined) {
        pushNested(m[6], { ...style, link: true });
      } else if (m[8] !== undefined) {
        pushNested(m[8], { ...style, bold: true, italic: true });
      } else if (m[9] !== undefined) {
        pushCode(m[9], { ...style, bold: true });
      } else if (m[10] !== undefined || m[11] !== undefined) {
        let inner = m[10] ?? m[11];
        if (m[10] !== undefined && s[re.lastIndex] === "*" && (inner.split("*").length - 1) % 2 === 1) {
          inner += "*";
          re.lastIndex++;
        }
        pushNested(inner, { ...style, bold: true });
      } else if (m[12] !== undefined) {
        pushNested(m[12], { ...style, italic: true });
      } else if (m[13] !== undefined) {
        pushNested(m[13], { ...style, strike: true });
      }
      last = re.lastIndex;
    }
    if (last < s.length) pushPlain(s.slice(last), style);
    return tokens;
  }

  function plainInlineText(raw, sanitize = false) {
    return tokenizeInline(raw, sanitize).map((tok) => (tok.kind === "masked" ? "[•••]" : tok.text)).join("");
  }

  function renderInlineHtml(raw, sanitize = false) {
    return tokenizeInline(raw, sanitize).map((tok) => {
      if (tok.kind === "masked") return `<span class="sc-sens-mask" aria-label="masked">•••</span>`;
      let out = tok.kind === "code"
        ? `<code class="sc-inline-code">${esc(tok.text)}</code>`
        : esc(tok.text);
      if (tok.link) out = `<span class="sc-link">${out}</span>`;
      if (tok.strike) out = `<del>${out}</del>`;
      if (tok.italic || tok.kind === "italic") out = `<em>${out}</em>`;
      if (tok.bold || tok.kind === "bold") out = `<strong>${out}</strong>`;
      return out;
    }).join("");
  }

  function calloutLabel(kind) {
    const k = String(kind || "NOTE").toUpperCase();
    const fallbacks = { NOTE: "说明", TIP: "提示", IMPORTANT: "重要", WARNING: "注意", CAUTION: "风险" };
    return tr(`md.callout.${k}`, fallbacks[k] || "说明");
  }

  function renderCodeLineHtml(raw, sanitize = false) {
    if (!sanitize) return esc(raw);
    return splitSensitiveSegments(raw, true).map((seg) => (
      seg.kind === "masked"
        ? `<span class="sc-sens-mask" aria-label="masked">•••</span>`
        : esc(seg.text)
    )).join("");
  }

  function parseMetricsBlock(raw) {
    const items = [];
    for (const rawLine of String(raw || "").split("\n")) {
      const line = rawLine.trim().replace(/^[-*•]\s+/, "");
      if (!line) continue;
      if (/^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$/.test(line)) continue;
      let label = "", value = "", delta = "";
      if (line.includes("|")) {
        const parts = line.replace(/^\|/, "").replace(/\|$/, "").split(/(?<!\\)\|/).map((s) => s.trim().replace(/\\\|/g, "|"));
        if (parts.length < 2) continue;
        label = parts[0];
        value = parts[1];
        delta = parts.slice(2).filter(Boolean).join(" · ");
      } else {
        const cm = line.match(/^([^:：]+?)\s*[:：]\s*(.+)$/);
        if (!cm) continue;
        label = cm[1].trim();
        value = cm[2].trim();
      }
      if (!label || !value) continue;
      const d = delta.trim();
      const tone = /^(?:[+↑▲↗])/.test(d) ? "pos" : (/^(?:[-−↓▼↘])/.test(d) ? "neg" : "");
      items.push({ label, value, delta: d, tone });
    }
    return items.length ? items : null;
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

  const SC_IMG_EXT_RE = /\.(?:png|jpe?g|gif|webp|bmp|avif|heic|heif|svg)(?:[?#].*)?$/i;
  const SC_UPLOAD_PATH_RE = /(?:~\/|\/(?:home|Users|var|tmp|private|data\d*)\/|[A-Za-z]:\\)[^\s"'`<>]*?\.calico[\\/]uploads[\\/][^\s"'`<>]+/gi;

  function looksLikeAttachPath(line) {
    return /^(?:\/|~\/|\.\.?\/|[A-Za-z]:\\)/.test(String(line || "").trim());
  }

  function classifyAttachPaths(paths) {
    let imageCount = 0;
    let fileCount = 0;
    const seen = new Set();
    for (const raw of paths || []) {
      const p = String(raw || "").trim().replace(/^[ \t]*[-•]\s+/, "").trim();
      if (!p) continue;
      const k = p.toLowerCase();
      if (seen.has(k)) continue;
      seen.add(k);
      if (SC_IMG_EXT_RE.test(p)) imageCount++;
      else fileCount++;
    }
    return { imageCount, fileCount, attachCount: imageCount + fileCount };
  }

  function formatUserAttachLabel(info) {
    const imgN = Number(info?.imageCount) || 0;
    const fileN = Number(info?.fileCount) || 0;
    const total = Number(info?.count ?? info?.attachCount) || (imgN + fileN);
    const parts = [];
    if (imgN > 0) {
      parts.push(imgN === 1
        ? tr("share.imageTagSingle", "[图片]")
        : tr("share.imageTagMulti", "[图片 ×{n}]", { n: imgN }));
    }
    if (fileN > 0) {
      parts.push(fileN === 1
        ? tr("share.attachTagSingle", "[附件]")
        : tr("share.attachTagMulti", "[附件 ×{n}]", { n: fileN }));
    }
    if (!parts.length && total > 0) {
      parts.push(total === 1
        ? tr("share.attachTagSingle", "[附件]")
        : tr("share.attachTagMulti", "[附件 ×{n}]", { n: total }));
    }
    return parts.join(" ");
  }

  function stripUserAttachHeader(rawText) {
    let s = String(rawText ?? "").replace(/\r\n?/g, "\n");
    const pickCut = s.indexOf("\n\n[The human picked");
    if (pickCut >= 0) s = s.slice(0, pickCut);

    let body = s;
    const paths = [];
    const leadMatch = s.match(/^(?:Attached files?|附件)[：:]\s*\n((?:[ \t]*[-•]\s+.+\n?)+)(?:\n([\s\S]*))?$/i);
    if (leadMatch) {
      for (const line of leadMatch[1].trim().split("\n")) {
        const clean = line.replace(/^[ \t]*[-•]\s+/, "").trim();
        if (clean) paths.push(clean);
      }
      body = (leadMatch[2] || "").trim();
    } else {
      const mlIdx = Math.max(
        s.lastIndexOf("附件：\n"),
        s.lastIndexOf("附件:\n"),
        s.lastIndexOf("Attached files:\n"),
        s.lastIndexOf("Attached file:\n")
      );
      if (mlIdx >= 0 && (mlIdx === 0 || s[mlIdx - 1] === "\n")) {
        const nl = s.indexOf("\n", mlIdx);
        const after = nl >= 0 ? s.slice(nl + 1) : "";
        const cand = after.split("\n").map((l) => l.replace(/^[ \t]*[-•]\s+/, "").trim()).filter(Boolean);
        if (cand.length > 0 && cand.every((line) => looksLikeAttachPath(line) && !line.startsWith("[The human picked"))) {
          body = s.slice(0, mlIdx).trimEnd();
          paths.push(...cand);
        }
      } else {
        const slMatch = s.match(/(?:^|\n)(?:Attached files?|附件)[：:][ \t]*((?:\/|~\/|\.\.?\/|[A-Za-z]:\\)[^\n]*(?:\n(?:[ \t]*[-•]\s+)?(?:\/|~\/|\.\.?\/|[A-Za-z]:\\)[^\n]*)*)\s*$/i);
        if (slMatch && slMatch[1]) {
          const cand = slMatch[1].split("\n").map((l) => l.replace(/^[ \t]*[-•]\s+/, "").trim()).filter((line) => line && looksLikeAttachPath(line));
          if (cand.length > 0) {
            body = s.slice(0, slMatch.index).trimEnd();
            paths.push(...cand);
          }
        }
      }
    }

    if (body.includes("[image:")) {
      body = body.replace(/\[image:([^\]]+)\]/gi, (_, p) => {
        const cleaned = String(p || "").trim();
        if (cleaned) paths.push(cleaned);
        return "";
      }).replace(/^\n+|\n+$/g, "");
    }

    if (SC_UPLOAD_PATH_RE.test(body)) {
      SC_UPLOAD_PATH_RE.lastIndex = 0;
      body = body.replace(SC_UPLOAD_PATH_RE, (m) => (
        SC_IMG_EXT_RE.test(m)
          ? tr("share.imageTagSingle", "[图片]")
          : tr("share.attachTagSingle", "[附件]")
      ));
    }
    SC_UPLOAD_PATH_RE.lastIndex = 0;

    const counts = classifyAttachPaths(paths);
    return {
      body: body.trim(),
      attachCount: counts.attachCount,
      imageCount: counts.imageCount,
      fileCount: counts.fileCount,
    };
  }

  function parseTableRowCells(line) {
    const trimmed = line.trim().replace(/^\|/, "").replace(/\|$/, "");
    return trimmed.split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|"));
  }

  function isTableSepLine(line) {
    return /^\s*\|?\s*:?-+:?\s*(?:\|\s*:?-+:?\s*)+\|?\s*$|^\s*\|\s*:?-+:?\s*\|\s*$/.test(line);
  }

  function parseTableAligns(line, colCount) {
    const raw = parseTableRowCells(line);
    const out = [];
    for (let i = 0; i < colCount; i++) {
      const c = String(raw[i] || "").trim();
      if (c.startsWith(":") && c.endsWith(":")) out.push("center");
      else if (c.endsWith(":")) out.push("right");
      else out.push("left");
    }
    return out;
  }

  /* ──────────────────────────────────────────────────────────────────────────
     3b. Pure Static SVG Sanitizer & --calico-* Theme Variable Resolver
     ────────────────────────────────────────────────────────────────────────── */
  const SVG_STATIC_ALLOWED_TAGS = new Set([
    "svg", "g", "defs", "symbol", "use", "title", "desc", "style", "a",
    "path", "rect", "circle", "ellipse", "line", "polyline", "polygon",
    "text", "tspan", "textpath",
    "lineargradient", "radialgradient", "stop",
    "clippath", "mask", "marker", "pattern",
    "filter", "fegaussianblur", "fedropshadow", "feoffset", "femerge",
    "femergenode", "fecolormatrix", "feblend", "fecomposite", "feflood",
  ]);
  const SVG_DRAWABLE_TAGS = new Set([
    "path", "rect", "circle", "ellipse", "line", "polyline", "polygon", "text", "use",
  ]);
  const SVG_HREF_LOCAL_TAGS = new Set([
    "use", "lineargradient", "radialgradient", "pattern", "filter", "textpath",
  ]);
  const SVG_PAINT_ATTRS = new Set([
    "fill", "stroke", "stop-color", "flood-color", "color",
    "filter", "clip-path", "mask", "marker-start", "marker-mid", "marker-end",
  ]);
  const SVG_STATIC_ALLOWED_ATTRS = new Set([
    "id", "class", "style", "lang", "role", "xmlns", "xmlns:xlink", "version", "baseprofile", "xml:space",
    "aria-label", "aria-labelledby", "aria-describedby", "aria-hidden", "viewbox", "preserveaspectratio",
    "x", "y", "x1", "y1", "x2", "y2", "cx", "cy", "r", "rx", "ry", "width", "height", "d", "points", "pathlength",
    "dx", "dy", "rotate", "textlength", "lengthadjust", "startoffset",
    "fill", "fill-opacity", "fill-rule", "stroke", "stroke-width", "stroke-opacity", "stroke-linecap", "stroke-linejoin",
    "stroke-dasharray", "stroke-dashoffset", "stroke-miterlimit", "opacity", "color", "visibility", "display", "overflow",
    "paint-order", "vector-effect", "shape-rendering", "text-rendering", "color-interpolation", "color-interpolation-filters",
    "mix-blend-mode", "isolation", "font-family", "font-size", "font-weight", "font-style", "font-variant", "font-stretch",
    "letter-spacing", "word-spacing", "text-anchor", "dominant-baseline", "alignment-baseline", "baseline-shift",
    "text-decoration", "direction", "unicode-bidi", "writing-mode", "transform", "transform-origin", "transform-box",
    "clip-path", "clip-rule", "clippathunits", "mask", "maskunits", "maskcontentunits",
    "marker-start", "marker-mid", "marker-end", "markerwidth", "markerheight", "markerunits", "refx", "refy", "orient",
    "gradientunits", "gradienttransform", "spreadmethod", "fx", "fy", "fr", "offset", "stop-color", "stop-opacity",
    "patternunits", "patterncontentunits", "patterntransform",
    "filter", "filterunits", "primitiveunits", "in", "in2", "result", "stddeviation", "edgemode",
    "flood-color", "flood-opacity", "mode", "operator", "k1", "k2", "k3", "k4", "values", "type", "slope", "intercept",
    "href", "xlink:href",
  ]);
  const SVG_STATIC_STYLE_PROPS = new Set([
    "fill", "fill-opacity", "fill-rule", "stroke", "stroke-width", "stroke-opacity", "stroke-linecap", "stroke-linejoin",
    "stroke-dasharray", "stroke-dashoffset", "stroke-miterlimit", "opacity", "color", "visibility", "display", "paint-order",
    "font", "font-family", "font-size", "font-weight", "font-style", "font-variant", "text-anchor", "dominant-baseline",
    "alignment-baseline", "letter-spacing", "word-spacing", "transform", "transform-box", "transform-origin", "translate",
    "scale", "rotate", "vector-effect", "clip-path", "clip-rule", "mask", "filter", "marker-start", "marker-mid", "marker-end",
    "rx", "ry", "stop-color", "stop-opacity", "mix-blend-mode", "shape-rendering", "text-rendering", "text-decoration",
  ]);
  const SVG_CANONICAL_TAGS = {
    lineargradient: "linearGradient",
    radialgradient: "radialGradient",
    clippath: "clipPath",
    textpath: "textPath",
    fegaussianblur: "feGaussianBlur",
    fedropshadow: "feDropShadow",
    feoffset: "feOffset",
    femerge: "feMerge",
    femergenode: "feMergeNode",
    fecolormatrix: "feColorMatrix",
    feblend: "feBlend",
    fecomposite: "feComposite",
    feflood: "feFlood",
  };
  const SVG_CANONICAL_ATTRS = {
    viewbox: "viewBox",
    preserveaspectratio: "preserveAspectRatio",
    pathlength: "pathLength",
    textlength: "textLength",
    lengthadjust: "lengthAdjust",
    startoffset: "startOffset",
    baseprofile: "baseProfile",
    clippathunits: "clipPathUnits",
    maskunits: "maskUnits",
    maskcontentunits: "maskContentUnits",
    markerwidth: "markerWidth",
    markerheight: "markerHeight",
    markerunits: "markerUnits",
    refx: "refX",
    refy: "refY",
    gradientunits: "gradientUnits",
    gradienttransform: "gradientTransform",
    spreadmethod: "spreadMethod",
    patternunits: "patternUnits",
    patterncontentunits: "patternContentUnits",
    patterntransform: "patternTransform",
    filterunits: "filterUnits",
    primitiveunits: "primitiveUnits",
    stddeviation: "stdDeviation",
    edgemode: "edgeMode",
  };

  function hashSvgScope(str) {
    let h = 2166136261;
    const s = String(str || "");
    for (let i = 0; i < s.length; i++) {
      h ^= s.charCodeAt(i);
      h = Math.imul(h, 16777619);
    }
    return "scs_" + (h >>> 0).toString(36);
  }

  function decodeXmlEntities(str) {
    return String(str ?? "").replace(/&(?:#x([0-9a-fA-F]+)|#(\d+)|(amp|lt|gt|quot|apos));/g, (m, hex, dec, named) => {
      if (named) {
        if (named === "amp") return "&";
        if (named === "lt") return "<";
        if (named === "gt") return ">";
        if (named === "quot") return '"';
        if (named === "apos") return "'";
      }
      const cp = hex ? parseInt(hex, 16) : parseInt(dec, 10);
      if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return "";
      try { return String.fromCodePoint(cp); } catch { return ""; }
    });
  }

  function calicoSvgThemeVars(pal) {
    const p = pal || resolvePalette();
    const fontSan = String(p.bodyFont || FONT_STACKS.sans).replace(/"/g, "'");
    const monoSan = String(p.monoFont || FONT_STACKS.mono).replace(/"/g, "'");
    return {
      "--calico-bg": p.cardBg || p.bg,
      "--calico-surface": p.bg2,
      "--calico-surface-2": p.bg3 || p.bg2,
      "--calico-ink": p.fg,
      "--calico-fg": p.fg,
      "--calico-fg-2": p.fg2,
      "--calico-muted": p.fg3,
      "--calico-line": p.line,
      "--calico-line-2": p.line2,
      "--calico-accent": p.accent,
      "--calico-on-accent": p.onAccent,
      "--calico-ok": p.ok,
      "--calico-attn": p.attn || p.accent,
      "--calico-danger": p.danger,
      "--calico-font": fontSan,
      "--calico-mono": monoSan,
    };
  }

  function resolveCalicoCssVars(raw, varMap) {
    let s = String(raw ?? "");
    if (!/var\s*\(/i.test(s)) return s;
    for (let pass = 0; pass < 4; pass++) {
      let changed = false;
      let out = "";
      let i = 0;
      while (i < s.length) {
        const m = s.slice(i).match(/^var\s*\(/i);
        if (!m) {
          out += s[i++];
          continue;
        }
        const start = i + m[0].length;
        let depth = 1;
        let j = start;
        let q = "";
        let commaIdx = -1;
        while (j < s.length && depth > 0) {
          const ch = s[j];
          if (q) {
            if (ch === q) q = "";
          } else if (ch === '"' || ch === "'") {
            q = ch;
          } else if (ch === "(") {
            depth++;
          } else if (ch === ")") {
            depth--;
            if (depth === 0) break;
          } else if (ch === "," && depth === 1 && commaIdx < 0) {
            commaIdx = j;
          }
          j++;
        }
        if (depth !== 0) {
          out += s.slice(i);
          break;
        }
        const name = (commaIdx >= 0 ? s.slice(start, commaIdx) : s.slice(start, j)).trim().toLowerCase();
        const fallback = commaIdx >= 0 ? s.slice(commaIdx + 1, j).trim() : "";
        if (Object.prototype.hasOwnProperty.call(varMap, name)) {
          out += varMap[name];
          changed = true;
        } else if (name.startsWith("--calico-")) {
          out += fallback || varMap["--calico-fg"];
          changed = true;
        } else {
          out += s.slice(i, j + 1);
        }
        i = j + 1;
      }
      s = out;
      if (!changed || !/var\s*\(/i.test(s)) break;
    }
    return s;
  }

  function scopeSvgId(rawId, scopeId) {
    const clean = String(rawId || "").trim();
    if (!/^[A-Za-z_][A-Za-z0-9_.:-]*$/.test(clean)) return "";
    return clean.startsWith(scopeId + "_") ? clean : `${scopeId}_${clean}`;
  }

  function normalizeSvgCss(raw) {
    const s = String(raw || "").replace(/\u0000/g, "").replace(/\r\n?/g, "\n").replace(/\\\n/g, "");
    const stripComments = (str) => str.replace(/\/\*[\s\S]*?(?:\*\/|$)/g, "");
    const decodeEscapes = (str) => str
      .replace(/\\([0-9a-fA-F]{1,6})[ \t\n\f]?/g, (_, hex) => {
        const cp = parseInt(hex, 16);
        if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return "";
        try { return String.fromCodePoint(cp); } catch { return ""; }
      })
      .replace(/\\([^\n\f0-9a-fA-F])/g, "$1");
    return stripComments(decodeEscapes(stripComments(s)));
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

  function hasUnsafeSvgUri(val) {
    const compact = String(val || "").replace(/[\u0000-\u0020]+/g, "");
    return /(?:https?|javascript|vbscript|data|file):|\/\//i.test(compact)
      || /expression\s*\(|(?:behavior|-moz-binding)\b|(?:image-set|cross-fade|element)\s*\(|@import/i.test(String(val || ""));
  }

  function sanitizeSvgUrlRefs(val, scopeId) {
    const s = String(val || "");
    if (!/\burl\s*\(/i.test(s)) return s;
    let out = "", pos = 0;
    const re = /\burl\s*\(/gi;
    let m;
    while ((m = re.exec(s)) !== null) {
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

  function sanitizeStaticSvgDecls(rawDecls, scopeId, varMap) {
    const norm = resolveCalicoCssVars(normalizeSvgCss(rawDecls), varMap);
    const out = [];
    for (const part of splitCssTopLevel(norm, ";")) {
      const idx = part.indexOf(":");
      if (idx <= 0) continue;
      const prop = part.slice(0, idx).trim().toLowerCase();
      if (!SVG_STATIC_STYLE_PROPS.has(prop)) continue;
      let val = part.slice(idx + 1).trim().replace(/\s*!important\s*$/i, "").trim();
      if (!val || /[{};<>&]/.test(val) || hasUnsafeSvgUri(val)) continue;
      const urlChecked = sanitizeSvgUrlRefs(val, scopeId);
      if (urlChecked === null) continue;
      val = urlChecked;
      out.push(`${prop}:${val}`);
    }
    return out.join(";");
  }

  function sanitizeStaticSvgStyleSheet(rawCss, scopeId, varMap) {
    const css = normalizeSvgCss(rawCss);
    const out = [];
    const n = css.length;
    let i = 0;
    while (i < n) {
      while (i < n && /[\s;]/.test(css[i])) i++;
      if (i >= n) break;
      const start = i;
      let q = "";
      while (i < n) {
        const ch = css[i];
        if (q) { if (ch === q) q = ""; i++; continue; }
        if (ch === '"' || ch === "'") { q = ch; i++; continue; }
        if (ch === "{" || ch === ";") break;
        i++;
      }
      if (i >= n) break;
      const prelude = css.slice(start, i).trim();
      if (css[i] === ";") { i++; continue; }
      i++; // consume '{'
      const bodyStart = i;
      let depth = 1;
      q = "";
      while (i < n && depth > 0) {
        const ch = css[i];
        if (q) { if (ch === q) q = ""; i++; continue; }
        if (ch === '"' || ch === "'") { q = ch; i++; continue; }
        if (ch === "{") depth++;
        else if (ch === "}") depth--;
        if (depth > 0) i++;
      }
      if (depth !== 0) break;
      const body = css.slice(bodyStart, i);
      i++; // consume '}'
      if (!prelude || prelude.startsWith("@")) continue; // strip @import/@font-face/@keyframes/@media
      const sels = [];
      for (const rawSel of prelude.split(",")) {
        let sel = rawSel.trim().replace(/\s+/g, " ");
        if (!sel || /[\[\]{};@\\"'<>:]/.test(sel)) continue;
        if (!/^[A-Za-z0-9_\s.*#>+~-]+$/.test(sel)) continue;
        if (/(?:^|[\s>+~])(?:html|body|head|script|style)(?=$|[\s>+~.#])/i.test(sel)) continue;
        sel = sel.replace(/#([A-Za-z_][A-Za-z0-9_.:-]*)/g, (_, id) => {
          const scoped = scopeSvgId(id, scopeId);
          return scoped ? `#${scoped}` : `#${id}`;
        });
        if (/^svg(?=$|[\s>+~.#])/i.test(sel)) {
          sel = `svg[data-svg-scope="${scopeId}"]` + sel.slice(3);
        } else {
          sel = `[data-svg-scope="${scopeId}"] ${sel}`;
        }
        sels.push(sel);
      }
      if (!sels.length) continue;
      const decls = sanitizeStaticSvgDecls(body, scopeId, varMap);
      if (decls) out.push(`${sels.join(",")}{${decls}}`);
    }
    return out.join("\n");
  }

  function svgNeedsLightCanvas(rawSrc, pal) {
    if (!pal || !pal.isDark) return false;
    const raw = String(rawSrc || "");
    if (!raw) return false;
    if (/currentColor|prefers-color-scheme|--calico-/i.test(raw)) return false;
    if (/<rect\b[^>]*fill\s*=\s*["']\s*(?:#(?:0[0-9a-f]|1[0-9a-f]|2[0-9a-f])[0-9a-f]{3,5}|#(?:0|1|2)[0-9a-f]{2}|black|rgb\(\s*[0-4]\d)/i.test(raw)) {
      return false;
    }
    if (/(?:stroke|fill)\s*=\s*["']\s*(?:#(?:d|e|f)[0-9a-f]{2,5}|white)/i.test(raw)
      && !/(?:stroke|fill)\s*=\s*["']\s*(?:#(?:0|1|2|3)[0-9a-f]{2,5}|black)/i.test(raw)) {
      return false;
    }
    return true;
  }

  function parseSvgTagAttrs(rawAttrStr) {
    const attrs = [];
    const s = String(rawAttrStr || "");
    const re = /([A-Za-z_:][A-Za-z0-9_.:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
    let m;
    while ((m = re.exec(s)) !== null) {
      const val = m[2] !== undefined ? m[2] : (m[3] !== undefined ? m[3] : (m[4] !== undefined ? m[4] : ""));
      attrs.push([m[1], decodeXmlEntities(val)]);
    }
    return attrs;
  }

  function sanitizeAndThemeSvg(rawInput, pal, sanitize = false) {
    const raw = String(rawInput ?? "").replace(/^\uFEFF/, "").replace(/\u0000/g, "").trim();
    if (!raw || !/<svg[\s>]/i.test(raw)) return null;

    const p = pal || resolvePalette();
    const lightCanvas = svgNeedsLightCanvas(raw, p);
    const varMap = calicoSvgThemeVars(p);
    const scopeId = hashSvgScope(raw);

    // Strip processing instructions, DOCTYPE/ENTITY declarations, and comments before parsing
    const cleanedSrc = raw
      .replace(/<\?[\s\S]*?\?>/g, "")
      .replace(/<!DOCTYPE\b[\s\S]*?(?:\[[\s\S]*?\]\s*)?>/gi, "")
      .replace(/<!(?:ENTITY|ELEMENT|ATTLIST|NOTATION)\b[^>]*>/gi, "")
      .replace(/<!--[\s\S]*?-->/g, "");

    const svgStart = cleanedSrc.search(/<svg(?=[\s>\/])/i);
    if (svgStart < 0) return null;

    const stack = [];
    let rootNode = null;
    let skipDepth = 0;
    let skipTag = "";
    let pos = svgStart;
    const len = cleanedSrc.length;

    while (pos < len) {
      const lt = cleanedSrc.indexOf("<", pos);
      if (lt < 0) {
        if (skipDepth === 0 && stack.length > 0) {
          stack[stack.length - 1].children.push({ type: "text", text: decodeXmlEntities(cleanedSrc.slice(pos)) });
        }
        break;
      }
      if (lt > pos && skipDepth === 0 && stack.length > 0) {
        stack[stack.length - 1].children.push({ type: "text", text: decodeXmlEntities(cleanedSrc.slice(pos, lt)) });
      }
      if (cleanedSrc.startsWith("<![CDATA[", lt)) {
        const cdEnd = cleanedSrc.indexOf("]]>", lt + 9);
        const rawCd = cdEnd >= 0 ? cleanedSrc.slice(lt + 9, cdEnd) : cleanedSrc.slice(lt + 9);
        if (skipDepth === 0 && stack.length > 0) {
          stack[stack.length - 1].children.push({ type: "text", text: rawCd });
        }
        pos = cdEnd >= 0 ? cdEnd + 3 : len;
        continue;
      }

      // Find end of tag respecting quoted attribute values
      let gt = lt + 1;
      let q = "";
      while (gt < len) {
        const ch = cleanedSrc[gt];
        if (q) { if (ch === q) q = ""; }
        else if (ch === '"' || ch === "'") q = ch;
        else if (ch === ">") break;
        gt++;
      }
      if (gt >= len) break;

      const rawTagInner = cleanedSrc.slice(lt + 1, gt).trim();
      pos = gt + 1;
      if (!rawTagInner || rawTagInner.startsWith("!") || rawTagInner.startsWith("?")) continue;

      // Closing tag
      if (rawTagInner.startsWith("/")) {
        const closeName = rawTagInner.slice(1).trim().split(/\s+/)[0].toLowerCase().replace(/^svg:/, "");
        if (skipDepth > 0) {
          if (closeName === skipTag) skipDepth--;
          continue;
        }
        for (let si = stack.length - 1; si >= 0; si--) {
          if (stack[si].lowTag === closeName) {
            stack.length = si;
            break;
          }
        }
        if (stack.length === 0 && rootNode) break;
        continue;
      }

      const selfClosing = rawTagInner.endsWith("/");
      const tagBody = selfClosing ? rawTagInner.slice(0, -1).trim() : rawTagInner;
      const nameMatch = tagBody.match(/^([A-Za-z_:][A-Za-z0-9_.:-]*)/);
      if (!nameMatch) continue;
      const rawName = nameMatch[1];
      const hasDisallowedNs = rawName.includes(":") && !/^svg:/i.test(rawName);
      const lowTag = rawName.toLowerCase().replace(/^svg:/, "");
      const attrPart = tagBody.slice(rawName.length);

      // Inside a skipped unsafe subtree
      if (skipDepth > 0) {
        if (!selfClosing && lowTag === skipTag) skipDepth++;
        continue;
      }

      // Raw-text skip for <script> so '<' inside JS never breaks tag scan
      if (lowTag === "script" || hasDisallowedNs || !SVG_STATIC_ALLOWED_TAGS.has(lowTag)) {
        if (lowTag === "script" && !selfClosing) {
          const endRe = /<\/\s*(?:svg:)?script\s*>/gi;
          endRe.lastIndex = pos;
          const em = endRe.exec(cleanedSrc);
          pos = em ? endRe.lastIndex : len;
        } else if (!selfClosing) {
          skipDepth = 1;
          skipTag = lowTag;
        }
        continue;
      }

      // Special raw-text handling for <style>
      if (lowTag === "style") {
        if (!selfClosing) {
          const endRe = /<\/\s*(?:svg:)?style\s*>/gi;
          endRe.lastIndex = pos;
          const em = endRe.exec(cleanedSrc);
          const rawCss = em ? cleanedSrc.slice(pos, em.index) : cleanedSrc.slice(pos);
          pos = em ? endRe.lastIndex : len;
          const unwrapped = rawCss.replace(/<!\[CDATA\[([\s\S]*?)\]\]>/g, "$1");
          if (stack.length > 0) {
            stack[stack.length - 1].children.push({
              type: "elem",
              lowTag: "style",
              tag: "style",
              attrs: [],
              children: [{ type: "text", text: unwrapped }],
            });
          }
        }
        continue;
      }

      const node = {
        type: "elem",
        lowTag,
        tag: SVG_CANONICAL_TAGS[lowTag] || lowTag,
        attrs: parseSvgTagAttrs(attrPart),
        children: [],
      };
      if (!rootNode) {
        if (lowTag !== "svg") continue;
        rootNode = node;
      } else if (stack.length > 0) {
        stack[stack.length - 1].children.push(node);
      }
      if (!selfClosing) {
        stack.push(node);
      } else if (node === rootNode) {
        break;
      }
    }

    if (!rootNode) return null;

    let usesXlink = false;
    let drawableCount = 0;
    let titleText = "";

    const sanitizeNode = (node, isRoot) => {
      if (node.type === "text") return node;
      const lowTag = node.lowTag;
      if (lowTag === "style") {
        const cssRaw = node.children.map((c) => (c.type === "text" ? c.text : "")).join("");
        const cleanCss = sanitizeStaticSvgStyleSheet(cssRaw, scopeId, varMap);
        if (!cleanCss) return null;
        return { type: "elem", lowTag: "style", tag: "style", attrs: [], children: [{ type: "text", text: cleanCss }] };
      }

      const cleanAttrs = new Map();
      for (const [rawKey, rawVal] of node.attrs) {
        const lowKey = rawKey.toLowerCase();
        if (/^on/i.test(lowKey)) continue;
        if (lowKey === "xmlns") {
          if (isRoot && rawVal.trim() === SVG_NS) cleanAttrs.set("xmlns", SVG_NS);
          continue;
        }
        if (lowKey === "xmlns:xlink") {
          if (isRoot && rawVal.trim() === XLINK_NS) cleanAttrs.set("xmlns:xlink", XLINK_NS);
          continue;
        }
        if (lowKey.startsWith("xmlns:")) continue;
        if (!SVG_STATIC_ALLOWED_ATTRS.has(lowKey)) continue;

        const canonKey = SVG_CANONICAL_ATTRS[lowKey] || lowKey;
        let val = String(rawVal ?? "").trim();

        if (lowKey === "id") {
          const scoped = scopeSvgId(val, scopeId);
          if (scoped) cleanAttrs.set("id", scoped);
          continue;
        }
        if (lowKey === "aria-labelledby" || lowKey === "aria-describedby") {
          const ids = val.split(/\s+/).map((id) => scopeSvgId(id, scopeId)).filter(Boolean);
          if (ids.length) cleanAttrs.set(canonKey, ids.join(" "));
          continue;
        }
        if (lowKey === "href" || lowKey === "xlink:href") {
          if (isRoot || !SVG_HREF_LOCAL_TAGS.has(lowTag) || !val.startsWith("#")) continue;
          const scoped = scopeSvgId(val.slice(1), scopeId);
          if (!scoped) continue;
          if (lowKey === "xlink:href") usesXlink = true;
          cleanAttrs.set(lowKey, "#" + scoped);
          continue;
        }
        if (lowKey === "style") {
          const cleanedStyle = sanitizeStaticSvgDecls(val, scopeId, varMap);
          if (cleanedStyle) cleanAttrs.set("style", cleanedStyle);
          continue;
        }

        val = resolveCalicoCssVars(val, varMap);
        if (hasUnsafeSvgUri(val)) continue;
        if (SVG_PAINT_ATTRS.has(lowKey)) {
          const rewritten = sanitizeSvgUrlRefs(val, scopeId);
          if (rewritten === null) continue;
          val = rewritten;
        }
        cleanAttrs.set(canonKey, val);
      }

      const nextChildren = [];
      for (const ch of node.children) {
        if (ch.type === "text") {
          let txt = ch.text;
          if (lowTag === "title" && !titleText && txt.trim()) {
            titleText = txt.trim();
          }
          if (sanitize && (lowTag === "text" || lowTag === "tspan" || lowTag === "title" || lowTag === "desc")) {
            txt = splitSensitiveSegments(txt, true).map((seg) => (seg.kind === "masked" ? "•••" : seg.text)).join("");
          }
          if (txt) nextChildren.push({ type: "text", text: txt });
        } else {
          const sanitizedChild = sanitizeNode(ch, false);
          if (sanitizedChild) nextChildren.push(sanitizedChild);
        }
      }

      if (SVG_DRAWABLE_TAGS.has(lowTag)) drawableCount++;
      return { type: "elem", lowTag, tag: node.tag, attrs: cleanAttrs, children: nextChildren };
    };

    const cleanRoot = sanitizeNode(rootNode, true);
    if (!cleanRoot || drawableCount === 0) return null;

    // Extract or synthesize viewBox dimensions
    let vbW = 0, vbH = 0;
    const vbRaw = cleanRoot.attrs.get("viewBox") || "";
    const vbNums = vbRaw.trim().split(/[\s,]+/).map(Number);
    if (vbNums.length === 4 && vbNums.every(Number.isFinite) && vbNums[2] > 0 && vbNums[3] > 0) {
      vbW = vbNums[2];
      vbH = vbNums[3];
    } else {
      const aw = parseFloat(cleanRoot.attrs.get("width") || "");
      const ah = parseFloat(cleanRoot.attrs.get("height") || "");
      if (Number.isFinite(aw) && aw > 0 && Number.isFinite(ah) && ah > 0) {
        vbW = aw;
        vbH = ah;
      } else {
        vbW = 480;
        vbH = 220;
      }
      cleanRoot.attrs.set("viewBox", `0 0 ${vbW} ${vbH}`);
    }

    cleanRoot.attrs.set("xmlns", SVG_NS);
    if (usesXlink) cleanRoot.attrs.set("xmlns:xlink", XLINK_NS);
    else cleanRoot.attrs.delete("xmlns:xlink");
    cleanRoot.attrs.set("data-svg-scope", scopeId);
    const rootInk = lightCanvas ? "#111111" : p.fg;
    if (!cleanRoot.attrs.has("color")) cleanRoot.attrs.set("color", rootInk);
    cleanRoot.attrs.delete("width");
    cleanRoot.attrs.delete("height");

    const serialize = (node, rootDimOverride = null) => {
      if (node.type === "text") return esc(node.text);
      const attrs = new Map(node.attrs);
      if (rootDimOverride) {
        attrs.set("width", String(rootDimOverride.w));
        attrs.set("height", String(rootDimOverride.h));
      }
      let attrStr = "";
      for (const [k, v] of attrs.entries()) {
        attrStr += ` ${k}="${esc(v)}"`;
      }
      if (!node.children.length) return `<${node.tag}${attrStr}/>`;
      if (node.lowTag === "style") {
        // CSS text inside <style> must not escape quotes/combinators, only guard '</style'
        const cssText = node.children.map((c) => c.text).join("").replace(/<\/style/gi, "<\\/style");
        return `<style>${cssText}</style>`;
      }
      const inner = node.children.map((c) => serialize(c, null)).join("");
      return `<${node.tag}${attrStr}>${inner}</${node.tag}>`;
    };

    const svgHtml = serialize(cleanRoot, null);
    return {
      svgHtml,
      toCanvasXml(drawW, drawH, scale = 2) {
        const pxW = Math.max(1, Math.round(drawW * scale));
        const pxH = Math.max(1, Math.round(drawH * scale));
        return serialize(cleanRoot, { w: pxW, h: pxH });
      },
      vbW,
      vbH,
      lightCanvas,
      title: sanitize && titleText
        ? splitSensitiveSegments(titleText, true).map((seg) => (seg.kind === "masked" ? "•••" : seg.text)).join("")
        : titleText,
      scopeId,
    };
  }

  function svgToDataUrl(svgXml) {
    return "data:image/svg+xml;charset=utf-8," + encodeURIComponent(String(svgXml || ""));
  }

  const DETAILS_OPEN_ATTR = `(?:\\s+open(?:\\s*=\\s*(?:"(?:open)?"|'(?:open)?'|open)?)?)?`;
  const DETAILS_INLINE_RE = new RegExp(`^\\s*<details(${DETAILS_OPEN_ATTR})\\s*>\\s*(?:<summary>([\\s\\S]*?)<\\/summary>)?\\s*([\\s\\S]*?)<\\/details>\\s*$`, "i");
  const DETAILS_OPEN_RE = new RegExp(`^\\s*<details(${DETAILS_OPEN_ATTR})\\s*>(?:\\s*<summary>([\\s\\S]*?)<\\/summary>(?:\\s*(.*))?)?\\s*$`, "i");
  const DETAILS_CLOSE_RE = /^\s*<\/details>\s*$/i;
  const SUMMARY_LINE_RE = /^\s*<summary>([\s\S]*?)<\/summary>\s*$/i;
  const SUMMARY_OPEN_RE = /^\s*<summary>([\s\S]*)$/i;
  const SUMMARY_CLOSE_RE = /^([\s\S]*?)<\/summary>\s*(.*)$/i;

  function parseMarkdownBlocks(rawSrc, msgPrefix, depth = 0) {
    const src = String(rawSrc || "").replace(/\r\n?/g, "\n");
    const lines = src.split("\n");
    const blocks = [];
    let bi = 0;
    let i = 0;

    while (i < lines.length) {
      const line = lines[i];
      if (!line.trim()) { i++; continue; }

      // Fenced block (metrics, steps, svg, code)
      const fm = line.match(/^( {0,3})(`{3,}|~{3,})(.*)$/);
      if (fm) {
        const fenceChar = fm[2][0];
        const fenceLen = fm[2].length;
        const info = (fm[3] || "").trim();
        const closeRe = new RegExp(`^ {0,3}${fenceChar}{${fenceLen},}\\s*$`);
        const codeLines = [];
        i++;
        while (i < lines.length && !closeRe.test(lines[i])) {
          codeLines.push(lines[i]);
          i++;
        }
        if (i < lines.length) i++;
        const rawCode = codeLines.join("\n");
        const tag = info.split(/[\s{:]/)[0].toLowerCase().replace(/^language-/, "");
        const rid = `${msgPrefix}-b${bi++}`;
        if (tag === "metrics" && rawCode.trim()) {
          const items = parseMetricsBlock(rawCode);
          if (items) {
            blocks.push({ type: "metrics", rid, items });
            continue;
          }
        }
        if (tag === "steps" && rawCode.trim()) {
          const items = parseStepsBlock(rawCode);
          if (items) {
            blocks.push({
              type: "steps",
              rid,
              items: items.map((st, si) => ({
                rid: `${rid}-st${si}`,
                status: st.status,
                title: st.title,
                note: st.note,
              })),
            });
            continue;
          }
        }
        if (tag === "svg" && /<svg[\s>]/i.test(rawCode)) {
          blocks.push({ type: "svg", rid, raw: rawCode.trim() });
          continue;
        }
        const capped = codeLines.slice(0, MAX_CODE_LINES);
        blocks.push({
          type: "code",
          rid,
          lang: info || "code",
          lines: capped.map((ln, li) => ({ rid: `${rid}-ln${li}`, text: ln })),
          omittedLines: Math.max(0, codeLines.length - capped.length),
        });
        continue;
      }

      // Collapsible <details><summary>...</summary>...</details> block (single-line or multi-line)
      if (depth < 2) {
        const inlineDet = line.match(DETAILS_INLINE_RE);
        if (inlineDet) {
          const rid = `${msgPrefix}-b${bi++}`;
          const summary = (inlineDet[2] || "").trim().replace(/^#{1,6}\s+/, "");
          const innerBody = (inlineDet[3] || "").trim();
          const innerBlocks = innerBody ? parseMarkdownBlocks(innerBody, `${rid}-d`, depth + 1) : [];
          blocks.push({ type: "details", rid, open: !!inlineDet[1], summary, blocks: innerBlocks });
          i++;
          continue;
        }
        const openDet = line.match(DETAILS_OPEN_RE);
        if (openDet && !(openDet[3] || "").toLowerCase().includes("</details>")) {
          let nest = 1;
          let closeIdx = -1;
          let inFenceChar = "";
          let inFenceLen = 0;
          for (let j = i + 1; j < lines.length; j++) {
            const scan = lines[j];
            if (inFenceChar) {
              if (new RegExp(`^ {0,3}${inFenceChar}{${inFenceLen},}\\s*$`).test(scan)) {
                inFenceChar = "";
                inFenceLen = 0;
              }
              continue;
            }
            const subF = scan.match(/^( {0,3})(`{3,}|~{3,})/);
            if (subF) {
              inFenceChar = subF[2][0];
              inFenceLen = subF[2].length;
              continue;
            }
            if (DETAILS_INLINE_RE.test(scan)) continue;
            if (DETAILS_OPEN_RE.test(scan)) nest++;
            else if (DETAILS_CLOSE_RE.test(scan)) {
              nest--;
              if (nest === 0) { closeIdx = j; break; }
            }
          }
          if (closeIdx > i) {
            const rid = `${msgPrefix}-b${bi++}`;
            const innerLines = lines.slice(i + 1, closeIdx);
            let summary = "";
            let bodyLines = innerLines;
            if (openDet[2] !== undefined) {
              summary = openDet[2].trim().replace(/^#{1,6}\s+/, "");
              const lead = (openDet[3] || "").trim();
              if (lead) bodyLines = [lead, ...innerLines];
            } else {
              let startIdx = 0;
              while (startIdx < innerLines.length && !innerLines[startIdx].trim()) startIdx++;
              if (startIdx < innerLines.length) {
                const sm = innerLines[startIdx].match(SUMMARY_LINE_RE);
                if (sm) {
                  summary = (sm[1] || "").trim().replace(/^#{1,6}\s+/, "");
                  startIdx++;
                } else {
                  const sOpen = innerLines[startIdx].match(SUMMARY_OPEN_RE);
                  if (sOpen) {
                    const sParts = [sOpen[1]];
                    let k = startIdx + 1;
                    let closed = false;
                    while (k < innerLines.length) {
                      const sClose = innerLines[k].match(SUMMARY_CLOSE_RE);
                      if (sClose) {
                        if (sClose[1]) sParts.push(sClose[1]);
                        summary = sParts.join(" ").trim().replace(/^#{1,6}\s+/, "");
                        const trail = (sClose[2] || "").trim();
                        bodyLines = trail ? [trail, ...innerLines.slice(k + 1)] : innerLines.slice(k + 1);
                        closed = true;
                        break;
                      }
                      sParts.push(innerLines[k]);
                      k++;
                    }
                    if (closed) startIdx = -1;
                  }
                }
              }
              if (startIdx >= 0) bodyLines = innerLines.slice(startIdx);
            }
            const bodySrc = bodyLines.join("\n").trim();
            const innerBlocks = bodySrc ? parseMarkdownBlocks(bodySrc, `${rid}-d`, depth + 1) : [];
            blocks.push({ type: "details", rid, open: !!openDet[1], summary, blocks: innerBlocks });
            i = closeIdx + 1;
            continue;
          }
        }
      }

      // Horizontal rule
      if (/^\s*(?:[-*_]\s*){3,}$/.test(line)) {
        blocks.push({ type: "hr" });
        i++;
        continue;
      }

      // Heading (# to ######)
      const hm = line.match(/^\s*(#{1,6})\s+(.+?)\s*#*$/);
      if (hm) {
        blocks.push({ type: "heading", rid: `${msgPrefix}-b${bi++}`, level: Math.min(4, hm[1].length), text: hm[2].trim() });
        i++;
        continue;
      }

      // Standalone [image:...] run
      if (/^\s*(?:\[image:[^\]]+\]\s*)+$/.test(line)) {
        const names = [];
        const imgRe = /\[image:([^\]]+)\]/g;
        let im;
        while ((im = imgRe.exec(line)) !== null) {
          names.push(im[1].split("/").pop() || tr("share.imageLabel", "图片"));
        }
        blocks.push({ type: "image", rid: `${msgPrefix}-b${bi++}`, names });
        i++;
        continue;
      }

      // GFM Pipe Table
      if (line.includes("|") && i + 1 < lines.length && isTableSepLine(lines[i + 1])) {
        const rid = `${msgPrefix}-b${bi++}`;
        const headers = parseTableRowCells(line);
        const aligns = parseTableAligns(lines[i + 1], headers.length);
        i += 2;
        const rows = [];
        let ri = 0;
        while (i < lines.length && lines[i].trim() && lines[i].includes("|")) {
          rows.push({ rid: `${rid}-tr${ri++}`, cells: parseTableRowCells(lines[i]) });
          i++;
        }
        blocks.push({ type: "table", rid, headers, aligns, rows });
        continue;
      }

      // Blockquote or GFM Callout (> [!NOTE|TIP|IMPORTANT|WARNING|CAUTION])
      if (/^\s*>\s?/.test(line)) {
        const qLines = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
          qLines.push(lines[i].replace(/^\s*>\s?/, ""));
          i++;
        }
        const firstLine = (qLines[0] || "").trim();
        const cm = firstLine.match(/^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:\s+(.*))?$/i);
        if (cm) {
          const kind = cm[1].toUpperCase();
          const extra = (cm[2] || "").trim();
          const bodyText = qLines.slice(1).join("\n").trim();
          blocks.push({
            type: "callout",
            rid: `${msgPrefix}-b${bi++}`,
            kind,
            extra: bodyText ? extra : "",
            text: bodyText || extra,
          });
        } else {
          blocks.push({ type: "quote", rid: `${msgPrefix}-b${bi++}`, text: qLines.join("\n").trim() });
        }
        continue;
      }

      // Lists (unordered / task / ordered)
      const ulM = line.match(/^\s*[-*•]\s+(.+)$/);
      const olM = line.match(/^\s*(\d+)[.)]\s+(.+)$/);
      if (ulM || olM) {
        const ordered = !!olM;
        const rid = `${msgPrefix}-b${bi++}`;
        const items = [];
        let ii = 0;
        while (i < lines.length) {
          const cur = lines[i];
          const mItem = ordered ? cur.match(/^\s*(\d+)[.)]\s+(.+)$/) : cur.match(/^\s*[-*•]\s+(.+)$/);
          if (!mItem) break;
          let marker = ordered ? `${mItem[1]}.` : "•";
          let itemText = (ordered ? mItem[2] : mItem[1]).trim();
          if (!ordered) {
            const tm = itemText.match(/^\[([xX ])\]\s+(.+)$/);
            if (tm) {
              marker = (tm[1] === "x" || tm[1] === "X") ? "☑" : "☐";
              itemText = tm[2].trim();
            }
          }
          items.push({
            rid: `${rid}-li${ii++}`,
            marker,
            text: itemText,
          });
          i++;
        }
        blocks.push({ type: "list", rid, ordered, items });
        continue;
      }

      // Paragraph (accumulate consecutive plain lines until blank line or block start)
      const pLines = [line.trim()];
      i++;
      while (i < lines.length) {
        const nxt = lines[i];
        if (!nxt.trim()) break;
        if (/^( {0,3})(`{3,}|~{3,})/.test(nxt)
          || (depth < 2 && (DETAILS_INLINE_RE.test(nxt) || DETAILS_OPEN_RE.test(nxt)))
          || /^\s*#{1,6}\s+/.test(nxt)
          || /^\s*(?:[-*_]\s*){3,}$/.test(nxt)
          || /^\s*>\s?/.test(nxt)
          || /^\s*(?:[-*•]|\d+[.)])\s+/.test(nxt)
          || (nxt.includes("|") && i + 1 < lines.length && isTableSepLine(lines[i + 1]))) {
          break;
        }
        pLines.push(nxt.trim());
        i++;
      }
      blocks.push({ type: "paragraph", rid: `${msgPrefix}-b${bi++}`, text: pLines.join("\n") });
    }
    return blocks;
  }

  function parseMessageBlocks(entry, msgPrefix) {
    const role = entry?.role === "user" ? "user" : "calico";
    const fileCount = Array.isArray(entry?.files) ? entry.files.length : 0;

    if (role === "user") {
      const split = stripUserAttachHeader(entry?.text || "");
      const body = split.body.trim();
      const entryFiles = Array.isArray(entry?.files) ? entry.files : [];
      const entryCounts = classifyAttachPaths(entryFiles);
      const imageCount = Math.max(split.imageCount, entryCounts.imageCount);
      const nonImgCount = Math.max(split.fileCount, entryCounts.fileCount);
      const totalAttach = Math.max(split.attachCount, fileCount, imageCount + nonImgCount);
      const blocks = [];
      if (body) {
        const paras = body.split(/\n{2,}/).map((p) => p.trim()).filter(Boolean);
        paras.forEach((p, idx) => {
          blocks.push({ type: "paragraph", rid: `${msgPrefix}-p${idx}`, text: p });
        });
      }
      if (totalAttach > 0) {
        blocks.push({ type: "attach", rid: `${msgPrefix}-att`, count: totalAttach, imageCount, fileCount: nonImgCount });
      }
      if (!blocks.length) {
        blocks.push({ type: "paragraph", rid: `${msgPrefix}-p0`, text: "…" });
      }
      return blocks;
    }

    const blocks = parseMarkdownBlocks(entry?.text || "", msgPrefix, 0);
    if (fileCount > 0) {
      blocks.push({ type: "attach", rid: `${msgPrefix}-att`, count: fileCount });
    }
    if (!blocks.length) {
      blocks.push({ type: "paragraph", rid: `${msgPrefix}-b0`, text: "…" });
    }
    return blocks;
  }

  /* ──────────────────────────────────────────────────────────────────────────
     3b. Selection DOM -> Markdown Serializer (lazy-loaded with share-card.js)
         Accepts either a live Range or a lightweight snapshot captured before
         WebKit collapses selection on touch press:
           { frag, rawText, preLang, listTag, olStart, isTaskList, preWrap,
             inStrong, inEm, inDel, inCode, inBlockquote }
     ────────────────────────────────────────────────────────────────────────── */
  const SEL_SHARE_MAX_CHARS = 12000;
  const SEL_SHARE_STRIP_SEL = [
    "button", "script", "style", "noscript", "[hidden]", ".katex-mathml",
    ".md-code-bar", ".md-code-fold-btn", ".md-float-acts", ".md-table-acts", ".md-task-box",
    ".msg-acts", ".msg-suggest-row", ".re", ".re-draft", ".src-badge", ".pin-ind",
    ".msg-workers", ".msg-artifacts", ".grounding-meta", ".grounding-btn", ".td-grounding-btn",
    ".decision-wrap", ".reply-opts", ".reply-receipt", ".reply-receipt-wrap", ".reply-inline",
    ".inplace-receipts", ".mine-state-bar", ".mine-reply-row", ".silent-ack-slot",
    ".td-node-top", ".td-node-acts", ".td-branch-ref", ".td-branch-break", ".td-rail", ".td-older", ".td-page-status",
    ".rv-head", ".rv-foot", ".uf-toggle", ".ri-quote",
    ".att", ".thumbs", ".mine-media", ".mine-videos",
  ].join(", ");

  function normalizeSelectionShareFallback(raw) {
    const s = String(raw ?? "")
      .replace(/\r\n?/g, "\n")
      .replace(/[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F]+/g, "")
      .split("\n")
      .map((ln) => ln.replace(/[ \t]+$/g, ""))
      .join("\n")
      .replace(/\n{3,}/g, "\n\n")
      .trim();
    if (!s) return "";
    return s.length > SEL_SHARE_MAX_CHARS ? s.slice(0, SEL_SHARE_MAX_CHARS - 1).trimEnd() + "…" : s;
  }

  function wrapSelectionInlineMark(text, marker) {
    const raw = String(text ?? "");
    if (!raw.trim()) return raw;
    const lead = (raw.match(/^\s*/) || [""])[0];
    const trail = (raw.match(/\s*$/) || [""])[0];
    const core = raw.slice(lead.length, raw.length - trail.length);
    if (!core) return raw;
    if (core.includes("\n")) {
      return lead + core.split("\n").map((ln) => (ln.trim() ? `${marker}${ln.trim()}${marker}` : "")).join("\n") + trail;
    }
    return `${lead}${marker}${core}${marker}${trail}`;
  }

  function wrapSelectionInlineCode(text) {
    const raw = String(text ?? "");
    if (!raw.trim()) return raw;
    const lead = (raw.match(/^\s*/) || [""])[0];
    const trail = (raw.match(/\s*$/) || [""])[0];
    const core = raw.slice(lead.length, raw.length - trail.length);
    if (!core) return raw;
    const ticks = core.match(/`+/g);
    const maxRun = ticks ? ticks.reduce((m, t) => Math.max(m, t.length), 0) : 0;
    const fence = "`".repeat(maxRun + 1);
    const pad = (core.startsWith("`") || core.endsWith("`")) ? " " : "";
    return `${lead}${fence}${pad}${core}${pad}${fence}${trail}`;
  }

  function fenceSelectionCodeBlock(code, lang = "") {
    const clean = String(code ?? "").replace(/\r\n?/g, "\n").replace(/\n+$/g, "");
    if (!clean.trim()) return "";
    const runs = clean.match(/`{3,}/g);
    const maxRun = runs ? runs.reduce((m, r) => Math.max(m, r.length), 2) : 2;
    const fence = "`".repeat(Math.max(3, maxRun + 1));
    const safeLang = String(lang || "").trim().replace(/[^A-Za-z0-9_+.#-]/g, "").slice(0, 24);
    return `${fence}${safeLang}\n${clean}\n${fence}`;
  }

  function extractCodeNodeText(node) {
    if (!node) return "";
    if (node.nodeType === 3) return String(node.nodeValue ?? "");
    if (node.nodeType === 1) {
      if (node.hidden || node.matches?.(".md-code-bar, .md-code-fold-btn, button, script, style, [hidden]")) return "";
      if (node.tagName === "BR") return "\n";
    }
    const children = Array.from(node.childNodes || []);
    if (!children.length) return String(node.textContent ?? "");
    let out = "";
    let prevDiff = false;
    for (const ch of children) {
      const isDiffLine = ch.nodeType === 1 && !!ch.classList?.contains?.("diff-line");
      if (isDiffLine && prevDiff && out && !out.endsWith("\n")) out += "\n";
      const piece = extractCodeNodeText(ch);
      if (piece) {
        out += piece;
        prevDiff = isDiffLine;
      }
    }
    return out;
  }

  function snapshotFromRange(source, fallbackText = "") {
    const rawText = String((source && source.rawText) || fallbackText || "");
    if (!source) return { frag: null, rawText };
    let frag = source.frag || null;
    if (!frag && typeof source.cloneContents === "function") {
      try { frag = source.cloneContents(); } catch { return { frag: null, rawText }; }
    }
    if (!frag) return { frag: null, rawText };
    const toEl = (n) => (!n ? null : (n.nodeType === 1 ? n : (n.parentElement || null)));
    const ancEl = toEl(source.anc !== undefined ? source.anc : source.commonAncestorContainer);
    const startEl = toEl(source.start !== undefined ? source.start : source.startContainer);
    const ancPre = ancEl?.closest?.("pre") || null;
    const codeEl = ancPre ? (ancEl?.closest?.("code") || ancPre.querySelector?.("code") || null) : null;
    const ancList = ancEl?.closest?.("ol, ul") || null;
    let olStart = 1;
    if (ancList && ancList.tagName === "OL") {
      const startAttr = parseInt(ancList.getAttribute?.("start") || "1", 10);
      olStart = Number.isFinite(startAttr) && startAttr > 0 ? startAttr : 1;
      const startLi = startEl?.closest?.("li") || null;
      if (startLi && startLi.parentElement === ancList) {
        let idx = 0;
        for (const ch of Array.from(ancList.children || [])) {
          if (ch === startLi) break;
          if (ch.tagName === "LI") idx++;
        }
        olStart += idx;
      }
    }
    return {
      frag,
      rawText,
      inPre: !!ancPre,
      preLang: codeEl?.getAttribute?.("data-lang") || codeEl?.dataset?.lang || "",
      listTag: ancList?.tagName || "",
      olStart,
      isTaskList: !!ancList?.classList?.contains?.("md-task-list"),
      preWrap: !!ancEl?.closest?.(".mine-text, .td-user-text, .msg.user"),
      inCode: !ancPre && !!ancEl?.closest?.("code, kbd"),
      inStrong: !!ancEl?.closest?.("strong, b"),
      inEm: !!ancEl?.closest?.("em, i"),
      inDel: !!ancEl?.closest?.("del, s"),
      inBlockquote: !!ancEl?.closest?.("blockquote"),
    };
  }

  function extractSelectionMarkdown(source, fallbackText = "") {
    if (!source) return normalizeSelectionShareFallback(fallbackText);
    const snap = (typeof source.cloneContents === "function" || source.anc !== undefined)
      ? snapshotFromRange(source, fallbackText)
      : source;
    const fb = snap.rawText || fallbackText;
    const frag = snap.frag || null;
    if (!frag) return normalizeSelectionShareFallback(fb);

    if (snap.inPre) {
      const fenced = fenceSelectionCodeBlock(extractCodeNodeText(frag), snap.preLang || "");
      return fenced || normalizeSelectionShareFallback(fb);
    }

    const preservePreWrap = !!snap.preWrap;
    let bareOlStart = Number.isFinite(snap.olStart) && snap.olStart > 0 ? snap.olStart : 1;

    const isExcludedEl = (el) => {
      if (!el || el.nodeType !== 1) return false;
      if (el.hidden) return true;
      if (typeof el.matches === "function") {
        try { if (el.matches(SEL_SHARE_STRIP_SEL)) return true; } catch {}
      }
      return false;
    };

    const serializeChildren = (parent, ctx) => {
      let out = "";
      for (const ch of Array.from(parent.childNodes || [])) {
        out += serializeNode(ch, ctx);
      }
      return out;
    };

    const serializeListItems = (nodes, ordered, startNum, isTaskList, ctx) => {
      const lines = [];
      let num = startNum;
      for (const node of nodes) {
        if (!node || node.nodeType !== 1 || node.tagName !== "LI" || isExcludedEl(node)) continue;
        if (node.classList?.contains?.("md-step")) {
          const titleEl = node.querySelector?.(".md-step-title");
          const noteEl = node.querySelector?.(".md-step-note");
          const title = titleEl ? serializeChildren(titleEl, { ...ctx, inlineOnly: true }).trim() : "";
          const note = noteEl ? serializeChildren(noteEl, { ...ctx, inlineOnly: true }).trim() : "";
          const body = title
            ? `**${title}**${note ? `：${note}` : ""}`
            : serializeChildren(node, ctx).trim();
          if (body) lines.push(`${num++}. ${body.replace(/\n+/g, " ")}`);
          continue;
        }
        const nestedLists = [];
        let lead = "";
        for (const ch of Array.from(node.childNodes || [])) {
          if (ch.nodeType === 1 && (ch.tagName === "UL" || ch.tagName === "OL")) {
            nestedLists.push(ch);
          } else {
            lead += serializeNode(ch, { ...ctx, inListItem: true });
          }
        }
        lead = lead.replace(/\n{2,}/g, "\n").trim();
        if (lead) {
          const isTask = isTaskList || node.classList?.contains?.("md-task-item");
          const prefix = isTask
            ? (node.classList?.contains?.("is-done") ? "- [x] " : "- [ ] ")
            : (ordered ? `${num++}. ` : "- ");
          lines.push(`${prefix}${lead.replace(/\n+/g, " ")}`);
        }
        for (const sub of nestedLists) {
          const subMd = serializeNode(sub, ctx).trim();
          if (subMd) lines.push(subMd);
        }
      }
      return lines.join("\n");
    };

    const serializeTable = (tableEl, ctx) => {
      const rows = Array.from(tableEl.querySelectorAll?.("tr") || []).filter((tr) => !isExcludedEl(tr));
      if (!rows.length) return "";
      const parsed = rows.map((tr) => {
        const cells = Array.from(tr.children || []).filter((c) => c.tagName === "TH" || c.tagName === "TD");
        return {
          isHead: !!(tr.parentElement?.tagName === "THEAD" || (cells.length > 0 && cells.every((c) => c.tagName === "TH"))),
          cells: cells.map((c) => serializeChildren(c, { ...ctx, inlineOnly: true }).replace(/\s*\n\s*/g, " ").replace(/\|/g, "\\|").trim()),
        };
      }).filter((r) => r.cells.length > 0 && r.cells.some(Boolean));
      if (!parsed.length) return "";
      const maxCols = parsed.reduce((m, r) => Math.max(m, r.cells.length), 0);
      if (parsed[0].isHead && maxCols >= 2) {
        const padRow = (arr) => {
          const copy = arr.slice(0, maxCols);
          while (copy.length < maxCols) copy.push("");
          return `| ${copy.join(" | ")} |`;
        };
        const out = [
          padRow(parsed[0].cells),
          `| ${new Array(maxCols).fill("---").join(" | ")} |`,
        ];
        for (let i = 1; i < parsed.length; i++) out.push(padRow(parsed[i].cells));
        return out.join("\n");
      }
      return parsed.map((r) => `- ${r.cells.filter(Boolean).join(" · ")}`).join("\n");
    };

    const serializeNode = (node, ctx) => {
      if (!node) return "";
      if (node.nodeType === 3) {
        const raw = String(node.nodeValue ?? "");
        if (!raw) return "";
        if (ctx.preWrap) return raw.replace(/\r\n?/g, "\n");
        return raw.replace(/[\r\n\t]+/g, " ").replace(/ {2,}/g, " ");
      }
      if (node.nodeType === 11) return serializeChildren(node, ctx);
      if (node.nodeType !== 1) return "";
      if (isExcludedEl(node)) return "";

      const tag = String(node.tagName || "").toUpperCase();
      if (tag === "SVG") return "";
      if (tag === "BR") return "\n";
      if (tag === "HR") return ctx.inlineOnly ? " " : "\n\n---\n\n";

      if (tag === "STRONG" || tag === "B") return wrapSelectionInlineMark(serializeChildren(node, ctx), "**");
      if (tag === "EM" || tag === "I") return wrapSelectionInlineMark(serializeChildren(node, ctx), "*");
      if (tag === "DEL" || tag === "S") return wrapSelectionInlineMark(serializeChildren(node, ctx), "~~");
      if (tag === "CODE" || tag === "KBD") return wrapSelectionInlineCode(node.textContent || "");
      if (tag === "A") {
        const inner = serializeChildren(node, ctx).trim();
        if (!inner) return "";
        const href = String(node.getAttribute?.("href") || "").trim();
        if (/^https?:\/\//i.test(href) && href !== inner && !inner.includes("](")) {
          return `[${inner}](${href})`;
        }
        return inner;
      }
      if (node.classList?.contains?.("md-code") || tag === "PRE") {
        const codeEl = tag === "PRE"
          ? (node.querySelector?.("code") || node)
          : (node.querySelector?.("pre code") || node.querySelector?.("pre") || node);
        const lang = codeEl?.getAttribute?.("data-lang")
          || codeEl?.dataset?.lang
          || node.querySelector?.(".md-code-lang")?.textContent?.trim()
          || "";
        const fenced = fenceSelectionCodeBlock(extractCodeNodeText(codeEl), lang);
        return fenced ? `\n\n${fenced}\n\n` : "";
      }
      if (node.classList?.contains?.("md-callout")) {
        const kind = String(node.getAttribute?.("data-callout") || node.dataset?.callout || "NOTE").toUpperCase();
        const bodyEl = node.querySelector?.(".md-callout-body");
        const body = (bodyEl ? serializeChildren(bodyEl, ctx) : serializeChildren(node, ctx)).trim();
        if (!body) return "";
        const quoted = body.split("\n").map((ln) => (ln.trim() ? `> ${ln}` : ">")).join("\n");
        return `\n\n> [!${kind}]\n${quoted}\n\n`;
      }
      if (node.classList?.contains?.("md-table-card") || node.classList?.contains?.("md-table") || tag === "TABLE") {
        const tbl = tag === "TABLE" ? node : node.querySelector?.("table");
        if (!tbl) return serializeChildren(node, ctx);
        const tblMd = serializeTable(tbl, ctx);
        return tblMd ? `\n\n${tblMd}\n\n` : "";
      }
      if (node.classList?.contains?.("md-metrics")) {
        const items = Array.from(node.querySelectorAll?.(".md-metric") || []).map((m) => {
          const lbl = m.querySelector?.(".md-metric-label")?.textContent?.trim() || "";
          const val = m.querySelector?.(".md-metric-val")?.textContent?.trim() || "";
          const dlt = m.querySelector?.(".md-metric-delta")?.textContent?.trim() || "";
          if (!lbl && !val) return "";
          return `- ${lbl ? `**${lbl}**：` : ""}${val}${dlt ? ` (${dlt})` : ""}`;
        }).filter(Boolean);
        return items.length ? `\n\n${items.join("\n")}\n\n` : "";
      }
      if (tag === "BLOCKQUOTE") {
        const inner = serializeChildren(node, ctx).trim();
        if (!inner) return "";
        const quoted = inner.split("\n").map((ln) => (ln.trim() ? `> ${ln}` : ">")).join("\n");
        return `\n\n${quoted}\n\n`;
      }
      if (/^H[1-6]$/.test(tag)) {
        const level = Math.min(4, parseInt(tag.slice(1), 10) || 2);
        const inner = serializeChildren(node, { ...ctx, inlineOnly: true }).trim();
        return inner ? `\n\n${"#".repeat(level)} ${inner}\n\n` : "";
      }
      if (tag === "P") {
        const inner = serializeChildren(node, ctx).trim();
        return inner ? (ctx.inListItem ? `${inner}\n` : `\n\n${inner}\n\n`) : "";
      }
      if (tag === "UL" || tag === "OL") {
        const ordered = tag === "OL";
        const startAttr = ordered ? parseInt(node.getAttribute?.("start") || "1", 10) : 1;
        const startNum = Number.isFinite(startAttr) && startAttr > 0 ? startAttr : 1;
        const isTask = !!node.classList?.contains?.("md-task-list");
        const listMd = serializeListItems(Array.from(node.children || []), ordered, startNum, isTask, ctx);
        return listMd ? `\n\n${listMd}\n\n` : "";
      }
      if (tag === "LI") {
        const ordered = snap.listTag === "OL";
        const isTask = !!(snap.isTaskList || node.classList?.contains?.("md-task-item"));
        const one = serializeListItems([node], ordered, bareOlStart++, isTask, ctx);
        return one ? `${one}\n` : "";
      }
      if (tag === "DETAILS") {
        const sumEl = node.querySelector?.("summary");
        const bodyEl = node.querySelector?.(".md-fold-body");
        const sum = sumEl ? serializeChildren(sumEl, { ...ctx, inlineOnly: true }).trim() : "";
        const body = bodyEl ? serializeChildren(bodyEl, ctx).trim() : "";
        if (sum && body) return `\n\n<details>\n<summary>${sum}</summary>\n\n${body}\n</details>\n\n`;
        return body ? `\n\n${body}\n\n` : (sum ? `\n\n${sum}\n\n` : "");
      }
      if (tag === "DIV" || tag === "SECTION" || tag === "ARTICLE") {
        const inner = serializeChildren(node, ctx);
        if (!inner.trim()) return "";
        return ctx.inlineOnly ? inner : `${inner}\n`;
      }
      return serializeChildren(node, ctx);
    };

    let mdOut = "";
    const topChildren = Array.from(frag.childNodes || []);
    const hasBareLi = topChildren.some((n) => n.nodeType === 1 && n.tagName === "LI");
    if (hasBareLi) {
      const ordered = snap.listTag === "OL";
      const isTask = !!snap.isTaskList;
      let liBuf = [];
      const flushLi = () => {
        if (!liBuf.length) return;
        const listMd = serializeListItems(liBuf, ordered, bareOlStart, isTask, { preWrap: preservePreWrap });
        bareOlStart += liBuf.length;
        liBuf = [];
        if (listMd) mdOut += `\n\n${listMd}\n\n`;
      };
      for (const ch of topChildren) {
        if (ch.nodeType === 1 && ch.tagName === "LI") liBuf.push(ch);
        else {
          flushLi();
          mdOut += serializeNode(ch, { preWrap: preservePreWrap });
        }
      }
      flushLi();
    } else {
      mdOut = serializeNode(frag, { preWrap: preservePreWrap });
    }

    if (snap.inCode && !mdOut.trim().startsWith("`")) {
      mdOut = wrapSelectionInlineCode(mdOut.trim());
    } else {
      if (snap.inStrong && !/^\*\*[\s\S]*\*\*$/.test(mdOut.trim())) {
        mdOut = wrapSelectionInlineMark(mdOut.trim(), "**");
      }
      if (snap.inEm && !/^\*[^*][\s\S]*\*$/.test(mdOut.trim())) {
        mdOut = wrapSelectionInlineMark(mdOut.trim(), "*");
      }
      if (snap.inDel && !/^~~[\s\S]*~~$/.test(mdOut.trim())) {
        mdOut = wrapSelectionInlineMark(mdOut.trim(), "~~");
      }
    }
    if (snap.inBlockquote && !/^\s*>/.test(mdOut.trim())) {
      const inner = mdOut.trim();
      if (inner) mdOut = inner.split("\n").map((ln) => (ln.trim() ? `> ${ln}` : ">")).join("\n");
    }

    const lines = String(mdOut || "").replace(/\r\n?/g, "\n").split("\n");
    const cleaned = [];
    let inFence = false;
    for (const ln of lines) {
      if (/^`{3,}/.test(ln.trim())) {
        inFence = !inFence;
        cleaned.push(ln.trimEnd());
        continue;
      }
      cleaned.push(inFence ? ln : ln.replace(/[ \t]+$/g, ""));
    }
    const result = cleaned.join("\n").replace(/\n{3,}/g, "\n\n").trim();
    if (!result) return normalizeSelectionShareFallback(fb);
    return result.length > SEL_SHARE_MAX_CHARS ? result.slice(0, SEL_SHARE_MAX_CHARS - 1).trimEnd() + "…" : result;
  }

  /* ──────────────────────────────────────────────────────────────────────────
     4. Context Resolution (with-q | reply-only | multi)
     ────────────────────────────────────────────────────────────────────────── */
  function entryIdOf(e) {
    return String(e?.id || "").trim();
  }

  function normalizeTopicKey(raw) {
    if (typeof raw !== "string") return "";
    let s = raw.replace(/[\r\n\t]+/g, " ").replace(/[\u0000-\u001F\u007F-\u009F]/g, "");
    s = s.replace(/\s+/g, " ").trim();
    if (!s) return "";
    const chars = Array.from(s);
    if (chars.length > 64) s = chars.slice(0, 64).join("").trim();
    return s ? s.toLowerCase() : "";
  }

  function entryTopicKeyOf(e) {
    if (!e || typeof e !== "object") return "";
    return normalizeTopicKey(e.topic || e.topic_id || "");
  }

  function replyTargetIdOf(e) {
    if (!e || typeof e !== "object") return "";
    const candidates = [
      e.re && typeof e.re === "object" ? e.re.entry : (typeof e.re === "string" ? e.re : ""),
      e.reply_to && typeof e.reply_to === "object" ? e.reply_to.entry : e.reply_to,
      e.in_reply_to,
    ];
    for (const raw of candidates) {
      const id = String(raw || "").trim();
      if (id) return id;
    }
    return "";
  }

  function isNonHumanQuote(e) {
    const r = e?.re;
    if (!r || typeof r !== "object") return false;
    return !!(String(r.worker || "").trim() || String(r.kind || "").trim() === "trigger");
  }

  function formatHHMM(rawAt) {
    if (!rawAt) return "";
    const d = new Date(rawAt);
    if (Number.isNaN(d.getTime())) return "";
    const hh = String(d.getHours()).padStart(2, "0");
    const mm = String(d.getMinutes()).padStart(2, "0");
    return `${hh}:${mm}`;
  }

  function formatDateDot(rawAt) {
    if (!rawAt) return "";
    const d = new Date(rawAt);
    if (Number.isNaN(d.getTime())) return "";
    const yyyy = String(d.getFullYear());
    const mm = String(d.getMonth() + 1).padStart(2, "0");
    const dd = String(d.getDate()).padStart(2, "0");
    return `${yyyy}.${mm}.${dd}`;
  }

  function isShortExcerptModel(model) {
    if (!model || !Array.isArray(model.messages) || model.messages.length !== 1) return false;
    const m = model.messages[0];
    if (!m || m.role !== "calico") return false;
    if (!Array.isArray(m.blocks) || m.blocks.length === 0 || m.blocks.length > 2) return false;
    if (!m.blocks.every((b) => b.type === "paragraph" || b.type === "quote")) return false;
    let totalLineBreaks = 0;
    let charCount = 0;
    for (const b of m.blocks) {
      const plain = plainInlineText(b.text, !!model.sanitize);
      totalLineBreaks += plain.split("\n").length - 1;
      charCount += plain.replace(/\s+/g, "").length;
    }
    return charCount > 0 && charCount <= 140 && totalLineBreaks <= 3;
  }

  function snippetOf(entry) {
    const split = entry?.role === "user" ? stripUserAttachHeader(entry?.text || "") : null;
    const raw = split ? split.body : String(entry?.text || "");
    const clean = raw
      .replace(/```[\s\S]*?```/g, " [code] ")
      .replace(/<\/?(?:details|summary)(?:\s+[^>]*)?>/gi, " ")
      .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
      .replace(/[#>*`*_~]/g, "")
      .replace(/\s+/g, " ")
      .trim();
    if (!clean) {
      if (split && split.attachCount > 0) return formatUserAttachLabel(split);
      if (entry?.files?.length) return formatUserAttachLabel(classifyAttachPaths(entry.files));
      return "…";
    }
    return clean.length > 48 ? clean.slice(0, 48) + "…" : clean;
  }

  function resolveContextBundle(ctx) {
    const target = ctx?.target || null;
    if (!target) return null;
    const targetId = entryIdOf(target);
    const allEntries = Array.isArray(ctx?.entries)
      ? ctx.entries.filter((e) => e && (e.role === "user" || e.role === "calico") && entryIdOf(e))
      : [];
    const byId = new Map();
    for (const e of allEntries) byId.set(entryIdOf(e), e);
    if (targetId && !byId.has(targetId)) byId.set(targetId, target);

    const threadList = Array.isArray(ctx?.thread?.list)
      ? ctx.thread.list.filter((e) => e && (e.role === "user" || e.role === "calico") && entryIdOf(e))
      : [];
    for (const e of threadList) {
      const eid = entryIdOf(e);
      if (eid && !byId.has(eid)) byId.set(eid, e);
    }

    const pool = threadList.length >= 2 && threadList.some((e) => entryIdOf(e) === targetId)
      ? threadList
      : (allEntries.some((e) => entryIdOf(e) === targetId) ? allEntries : [target]);

    const tIdx = Math.max(0, pool.findIndex((e) => entryIdOf(e) === targetId));

    // Track explicit topics: direct entry topic > explicit thread topic > reply-backbound topic.
    // Never treat display-only thread.title or ctx.topic fallback snippets as explicit topics.
    const threadExplicitTopicKey = normalizeTopicKey(ctx?.thread?.topic || ctx?.thread?.topicKey || "");
    const threadIdSet = new Set(threadList.map(entryIdOf));
    const backboundTopicById = new Map();
    const recordBackbound = (list) => {
      for (const e of list) {
        if (!e || isNonHumanQuote(e)) continue;
        const tk = entryTopicKeyOf(e);
        if (!tk) continue;
        const pid = replyTargetIdOf(e);
        if (!pid || backboundTopicById.has(pid)) continue;
        const parent = byId.get(pid);
        if (parent && !entryTopicKeyOf(parent)) {
          backboundTopicById.set(pid, tk);
        }
      }
    };
    recordBackbound(allEntries);
    recordBackbound(threadList);

    const effectiveTopicKeyOf = (e) => {
      if (!e || typeof e !== "object") return "";
      const direct = entryTopicKeyOf(e);
      if (direct) return direct;
      const eid = entryIdOf(e);
      if (threadExplicitTopicKey && eid && threadIdSet.has(eid)) return threadExplicitTopicKey;
      if (eid && backboundTopicById.has(eid)) return backboundTopicById.get(eid);
      return "";
    };

    const resolveExplicitUserParent = (entry) => {
      if (!entry || isNonHumanQuote(entry)) return { found: null, explicitMissing: false };
      let cur = entry;
      const seen = new Set([entryIdOf(entry)]);
      for (let depth = 0; depth < 16; depth++) {
        if (!cur || isNonHumanQuote(cur)) return { found: null, explicitMissing: false };
        const pid = replyTargetIdOf(cur);
        if (!pid) return { found: null, explicitMissing: false };
        if (seen.has(pid)) return { found: null, explicitMissing: false };
        seen.add(pid);
        const parent = byId.get(pid);
        if (!parent) return { found: null, explicitMissing: true };
        if (parent.role === "user") return { found: parent, explicitMissing: false };
        cur = parent;
      }
      return { found: null, explicitMissing: false };
    };

    const targetTopicKey = effectiveTopicKeyOf(target);

    // Mode 1: with-q (3-level precise pairing: explicit reply_to -> same-topic backtrack -> untopic adjacent fallback)
    let withQIds = [targetId];
    if (target.role === "calico") {
      let qEntry = null;
      // Priority 1: explicit reply_to / re.entry targeting a human message (even across interleaved topics)
      const p1 = resolveExplicitUserParent(target);
      if (p1.found && entryIdOf(p1.found) !== targetId) {
        qEntry = p1.found;
      } else if (!p1.explicitMissing) {
        if (targetTopicKey) {
          // Priority 2: explicit topic on target — backtrack only within the exact same topic
          const findPrevSameTopicUser = (list) => {
            const idx = list.findIndex((e) => entryIdOf(e) === targetId);
            if (idx <= 0) return null;
            for (let i = idx - 1; i >= 0; i--) {
              if (list[i].role === "user" && effectiveTopicKeyOf(list[i]) === targetTopicKey) {
                return list[i];
              }
            }
            return null;
          };
          qEntry = findPrevSameTopicUser(pool);
          if (!qEntry && pool !== allEntries) {
            qEntry = findPrevSameTopicUser(allEntries);
          }
        } else {
          // Priority 3: untopic target — only pair with an immediately adjacent untopic user message;
          // never cross a Calico reply or grab a user message belonging to another topic.
          const prev = tIdx > 0 ? pool[tIdx - 1] : null;
          if (prev && prev.role === "user" && !effectiveTopicKeyOf(prev)) {
            qEntry = prev;
          }
        }
      }
      if (qEntry && entryIdOf(qEntry) !== targetId) {
        withQIds = [entryIdOf(qEntry), targetId];
      }
    } else {
      let aEntry = null;
      for (let i = tIdx + 1; i < pool.length; i++) {
        if (pool[i].role === "calico" && !isNonHumanQuote(pool[i]) && replyTargetIdOf(pool[i]) === targetId) {
          aEntry = pool[i];
          break;
        }
      }
      if (!aEntry) {
        if (targetTopicKey) {
          for (let i = tIdx + 1; i < pool.length; i++) {
            if (pool[i].role === "user" && effectiveTopicKeyOf(pool[i]) === targetTopicKey) break;
            if (pool[i].role === "calico" && effectiveTopicKeyOf(pool[i]) === targetTopicKey) {
              aEntry = pool[i];
              break;
            }
          }
        } else {
          const next = tIdx + 1 < pool.length ? pool[tIdx + 1] : null;
          if (next && next.role === "calico" && !effectiveTopicKeyOf(next) && !replyTargetIdOf(next)) {
            aEntry = next;
          }
        }
      }
      if (aEntry && entryIdOf(aEntry) !== targetId) {
        withQIds = [targetId, entryIdOf(aEntry)];
      }
    }

    // Candidate window around target for Multi-select (up to MAX_MULTI_CANDIDATES)
    let winStart = Math.max(0, tIdx - 4);
    let winEnd = Math.min(pool.length, winStart + MAX_MULTI_CANDIDATES);
    if (winEnd - winStart < MAX_MULTI_CANDIDATES) {
      winStart = Math.max(0, winEnd - MAX_MULTI_CANDIDATES);
    }
    const candidates = pool.slice(winStart, winEnd);
    // Make sure triggering question or linked reply from outside window is included in chronological order
    for (let wi = 0; wi < withQIds.length; wi++) {
      const wid = withQIds[wi];
      if (!candidates.some((e) => entryIdOf(e) === wid) && byId.has(wid)) {
        if (wi === 0 && wid !== targetId) candidates.unshift(byId.get(wid));
        else candidates.push(byId.get(wid));
      }
    }

    // Default multi selection: withQIds + up to 2 neighboring messages (follow-up or prior turn)
    const defaultMultiSet = new Set(withQIds);
    const candIdx = candidates.findIndex((e) => entryIdOf(e) === targetId);
    for (let i = candIdx + 1; i < candidates.length && defaultMultiSet.size < 4; i++) {
      defaultMultiSet.add(entryIdOf(candidates[i]));
    }
    for (let i = candIdx - 1; i >= 0 && defaultMultiSet.size < 4; i--) {
      defaultMultiSet.add(entryIdOf(candidates[i]));
    }
    const defaultMultiIds = candidates.map(entryIdOf).filter((id) => defaultMultiSet.has(id));

    const topicRaw = String(ctx?.topic || ctx?.thread?.title || target.topic || "").trim();
    const fallbackTopic = snippetOf(byId.get(withQIds[0]) || target);
    const topic = topicRaw || (fallbackTopic && fallbackTopic !== "…" ? fallbackTopic : tr("share.defaultTopic", "对话摘录"));

    return {
      target,
      targetId,
      byId,
      candidates,
      withQIds,
      replyOnlyIds: [targetId],
      defaultMultiIds,
      topic,
      assistantName: String(ctx?.assistantName || "Calico").trim() || "Calico",
      userLabel: String(ctx?.userLabel || tr("share.userSelf", "我")).trim() || tr("share.userSelf", "我"),
    };
  }

  function buildRenderModel(bundle, opts) {
    if (!bundle) return null;
    const mode = opts.contextMode || "with-q";
    const selectionText = String(opts.selectionText || "").trim();
    const isSelectionExcerpt = !!(opts.selectionActive && selectionText && mode !== "multi");
    let ids;
    if (mode === "reply-only") {
      ids = bundle.replyOnlyIds;
    } else if (mode === "multi") {
      const picked = bundle.candidates
        .map(entryIdOf)
        .filter((id) => opts.multiSelectedIds && opts.multiSelectedIds.has(id));
      ids = picked.length ? picked : bundle.defaultMultiIds;
    } else {
      ids = (isSelectionExcerpt && bundle.target?.role === "user") ? bundle.replyOnlyIds : bundle.withQIds;
    }
    const messages = [];
    for (let idx = 0; idx < ids.length; idx++) {
      const e = bundle.byId.get(ids[idx]);
      if (!e) continue;
      const eid = entryIdOf(e) || `idx${idx}`;
      const useSelection = isSelectionExcerpt && eid === bundle.targetId;
      const renderEntry = useSelection ? { ...e, text: selectionText, files: [] } : e;
      const blockPrefix = useSelection ? `sel-${eid}` : `m${eid}`;
      messages.push({
        id: eid,
        role: e.role === "user" ? "user" : "calico",
        at: e.at || "",
        date: formatDateDot(e.at),
        time: formatHHMM(e.at),
        isExcerpt: useSelection,
        blocks: parseMessageBlocks(renderEntry, blockPrefix),
      });
    }
    if (!messages.length) return null;

    const shortMode = isShortExcerptModel({ messages, sanitize: !!opts.sanitize });
    const hasUser = messages.some((m) => m.role === "user");
    const hasCalico = messages.some((m) => m.role === "calico");
    const modeTag = isSelectionExcerpt
      ? ((hasUser && hasCalico)
        ? tr("share.modeQASelection", "问答 · 精选摘录")
        : tr("share.modeSelection", "精选摘录"))
      : ((hasUser && hasCalico)
        ? tr("share.modeQA", "问答")
        : tr("share.modeExcerpt", "摘录"));
    const firstDated = messages.find((m) => m.date || m.time) || null;
    const metaParts = [];
    if (!opts.hideUser && firstDated) {
      if (firstDated.date) metaParts.push(firstDated.date);
      if (firstDated.time) metaParts.push(firstDated.time);
    }
    metaParts.push(modeTag);

    return {
      topic: bundle.topic,
      assistantName: bundle.assistantName,
      userLabel: opts.hideUser ? tr("share.anonUser", "提问者 · 已匿名") : bundle.userLabel,
      hideUser: !!opts.hideUser,
      showEyebrow: !!opts.showEyebrow,
      sanitize: !!opts.sanitize,
      showStamp: !!opts.showStamp,
      contextMode: mode,
      isSelectionExcerpt,
      shortMode,
      hasUser,
      hasCalico,
      redactedIds: opts.redactedIds || new Set(),
      eyebrowMeta: metaParts.join(" · "),
      messages,
    };
  }

  /* ──────────────────────────────────────────────────────────────────────────
     5. Live WYSIWYG DOM Card Renderer (Click any block to redact)
     ────────────────────────────────────────────────────────────────────────── */
  function buildDomCardHtml(model, palOverride = null) {
    const pal = palOverride || resolvePalette();
    const rLabel = esc(tr("share.redactOverlay", "已打码 · 点击恢复"));
    const rTitle = esc(tr("share.redactClickTitle", "点击切换此段打码"));
    const rAttrs = (rid, allow = true) => {
      if (!allow || !rid) return "";
      const isR = model.redactedIds.has(rid);
      return ` class="sc-redactable${isR ? " is-redacted" : ""}" data-rid="${esc(rid)}" data-redact-label="${rLabel}" title="${rTitle}"`;
    };
    const rCls = (base, rid, allow = true) => {
      if (!allow || !rid) return ` class="${base}"`;
      const isR = model.redactedIds.has(rid);
      return ` class="${base} sc-redactable${isR ? " is-redacted" : ""}" data-rid="${esc(rid)}" data-redact-label="${rLabel}" title="${rTitle}"`;
    };

    const renderAiBlocksHtml = (blocks, allowRedact = true) => {
      let out = "";
      for (const b of blocks) {
        if (b.type === "hr") {
          out += `<hr class="sc-hr">`;
        } else if (b.type === "heading") {
          out += `<div${rCls(`sc-h sc-h-${b.level}`, b.rid, allowRedact)}>${renderInlineHtml(b.text, model.sanitize)}</div>`;
        } else if (b.type === "paragraph") {
          out += `<p${rCls("sc-p", b.rid, allowRedact)}>${renderInlineHtml(b.text, model.sanitize).replace(/\n/g, "<br>")}</p>`;
        } else if (b.type === "quote") {
          out += `<blockquote${rCls("sc-quote", b.rid, allowRedact)}>${renderInlineHtml(b.text, model.sanitize).replace(/\n/g, "<br>")}</blockquote>`;
        } else if (b.type === "callout") {
          const cKind = String(b.kind || "NOTE").toLowerCase();
          const headExtra = b.extra ? ` · ${renderInlineHtml(b.extra, model.sanitize)}` : "";
          const bodyPart = b.text ? `<div class="sc-callout-body">${renderInlineHtml(b.text, model.sanitize).replace(/\n/g, "<br>")}</div>` : "";
          out += `<div${rCls(`sc-callout is-${cKind}`, b.rid, allowRedact)}><div class="sc-callout-head">${esc(calloutLabel(b.kind))}${headExtra}</div>${bodyPart}</div>`;
        } else if (b.type === "details") {
          const sumText = b.summary || tr("common.expandDetails", "展开详情");
          const innerHtml = Array.isArray(b.blocks) && b.blocks.length
            ? `<div class="sc-details-body">${renderAiBlocksHtml(b.blocks, false)}</div>`
            : "";
          out += `<div${rCls("sc-details", b.rid, allowRedact)}><div class="sc-details-head"><span class="sc-details-chev" aria-hidden="true">${DETAILS_CHEV_SVG}</span><span class="sc-details-title">${renderInlineHtml(sumText, model.sanitize)}</span></div>${innerHtml}</div>`;
        } else if (b.type === "svg") {
          const prep = sanitizeAndThemeSvg(b.raw, pal, model.sanitize);
          if (prep) {
            const aria = prep.title ? ` aria-label="${esc(prep.title)}"` : ` aria-label="${esc(tr("rv.svgChart", "SVG 图表"))}"`;
            out += `<div${rCls(`sc-svg-card${prep.lightCanvas ? " is-light-canvas" : ""}`, b.rid, allowRedact)} role="img"${aria} style="--sc-svg-maxw:${Math.round(prep.vbW)}px">${prep.svgHtml}</div>`;
          } else {
            out += `<div${rCls("sc-chip-placeholder", b.rid, allowRedact)}>${esc(tr("rv.svgChart", "SVG 图表"))}</div>`;
          }
        } else if (b.type === "image") {
          const label = b.names.map((nm) => tr("share.imageChip", "图片 · {name}", { name: model.sanitize ? "•••" : nm })).join(" · ");
          out += `<div${rCls("sc-chip-placeholder", b.rid, allowRedact)}>${esc(label)}</div>`;
        } else if (b.type === "attach") {
          out += `<div${rCls("sc-chip-placeholder", b.rid, allowRedact)}>${esc(tr("share.attachChip", "附件 · {n} 个文件", { n: b.count }))}</div>`;
        } else if (b.type === "metrics") {
          const cols = b.items.length === 4 ? 2 : Math.min(3, Math.max(1, b.items.length));
          out += `<div${rCls("sc-metrics", b.rid, allowRedact)} data-cols="${cols}" style="--sc-mcols:${cols}"><div class="sc-metrics-grid">${b.items.map((it) => `
            <div class="sc-metric">
              <span class="sc-metric-label">${renderInlineHtml(it.label, model.sanitize)}</span>
              <span class="sc-metric-val">${renderInlineHtml(it.value, model.sanitize)}</span>
              ${it.delta ? `<span class="sc-metric-delta${it.tone ? " is-" + it.tone : ""}">${renderInlineHtml(it.delta, model.sanitize)}</span>` : ""}
            </div>`).join("")}</div></div>`;
        } else if (b.type === "steps") {
          out += `<ol class="sc-steps">${b.items.map((st) => {
            const icon = st.status === "done"
              ? STEP_DONE_SVG
              : (st.status === "error" ? STEP_ERR_SVG : `<span class="sc-step-dot" aria-hidden="true"></span>`);
            const notePart = st.note ? `：${renderInlineHtml(st.note, model.sanitize)}` : "";
            return `<li class="sc-step is-${esc(st.status)}"><span class="sc-step-node" aria-hidden="true">${icon}</span><div${rCls("sc-step-body", st.rid, allowRedact)}><span class="sc-step-title">${renderInlineHtml(st.title, model.sanitize)}</span>${notePart}</div></li>`;
          }).join("")}</ol>`;
        } else if (b.type === "list") {
          out += `<ul class="sc-list">${b.items.map((it) => (
            it.marker === "•"
              ? `<li class="sc-list-item"><span class="sc-list-marker is-sq" aria-hidden="true"></span><div${rAttrs(it.rid, allowRedact)}>${renderInlineHtml(it.text, model.sanitize)}</div></li>`
              : `<li class="sc-list-item"><span class="sc-list-marker" aria-hidden="true">${esc(it.marker)}</span><div${rAttrs(it.rid, allowRedact)}>${renderInlineHtml(it.text, model.sanitize)}</div></li>`
          )).join("")}</ul>`;
        } else if (b.type === "code") {
          const langDisplay = model.sanitize && isSensitiveInlineCode(b.lang) ? "code · •••" : b.lang;
          out += `<div class="sc-code">
            <div class="sc-code-head"><span>${esc(langDisplay)}</span></div>
            <div class="sc-code-body">${b.lines.map((ln, li) => `
              <div${rCls("sc-code-line", ln.rid, allowRedact)}><span class="sc-code-ln">${li + 1}</span><span class="sc-code-txt">${renderCodeLineHtml(ln.text, model.sanitize)}</span></div>`).join("")}
              ${b.omittedLines > 0 ? `<div class="sc-code-more">${esc(tr("share.moreLines", "… 其余 {n} 行已省略", { n: b.omittedLines }))}</div>` : ""}
            </div>
          </div>`;
        } else if (b.type === "table") {
          const aligns = Array.isArray(b.aligns) ? b.aligns : [];
          const alignStyle = (ci) => {
            const a = aligns[ci];
            return (a === "center" || a === "right") ? ` style="text-align:${a}"` : "";
          };
          out += `<div class="sc-table-wrap"><table class="sc-table">
            <thead><tr>${b.headers.map((h, ci) => `<th${alignStyle(ci)}>${renderInlineHtml(h, model.sanitize)}</th>`).join("")}</tr></thead>
            <tbody>${b.rows.map((row) => `<tr${rAttrs(row.rid, allowRedact)}>${b.headers.map((_, ci) => `<td${alignStyle(ci)}>${renderInlineHtml(row.cells[ci] || "", model.sanitize)}</td>`).join("")}</tr>`).join("")}</tbody>
          </table></div>`;
        }
      }
      return out;
    };

    const shortMode = model.shortMode !== undefined ? !!model.shortMode : isShortExcerptModel(model);
    const hasUser = model.hasUser !== undefined ? !!model.hasUser : model.messages.some((m) => m.role === "user");
    const qSeal = tr("share.qSeal", "问");
    const aTag = tr("share.aTag", "答");
    const selBadge = tr("share.selBadge", "精选摘录");
    const bylineRole = model.isSelectionExcerpt ? selBadge : (hasUser ? aTag : "");

    let html = "";
    if (model.showEyebrow) {
      html += `<div class="sc-eyebrow">
        <span class="sc-topic">
          <span class="sc-topic-hash" aria-hidden="true">#</span>
          <span${rCls("sc-topic-txt", "topic")}>${renderInlineHtml(model.topic, model.sanitize)}</span>
        </span>
        <span class="sc-eyebrow-meta">${esc(model.eyebrowMeta)}</span>
      </div>`;
    }

    if (shortMode) {
      const m = model.messages[0];
      const pullHtml = m.blocks.map((b) => (
        `<p${rCls("sc-pullquote-txt", b.rid)}>${renderInlineHtml(b.text, model.sanitize).replace(/\n/g, "<br>")}</p>`
      )).join("");
      html += `<div class="sc-pullquote">
        <span class="sc-pullquote-bar" aria-hidden="true"></span>
        <div class="sc-pullquote-body">${pullHtml}</div>
        <div class="sc-pullquote-attr"><span class="sc-pullquote-dash" aria-hidden="true"></span><span>${esc(model.assistantName)}</span>${model.isSelectionExcerpt ? `<span class="sc-ai-dot" aria-hidden="true">·</span><span class="sc-ai-role">${esc(selBadge)}</span>` : ""}</div>
      </div>`;
    } else {
      html += `<div class="sc-turns">`;
      let prevRole = "";
      for (let mi = 0; mi < model.messages.length; mi++) {
        const m = model.messages[mi];
        if (mi > 0 && prevRole === "calico" && m.role === "user") {
          html += `<div class="sc-turn-sep" aria-hidden="true"></div>`;
        }
        if (m.role === "user") {
          const singleBlock = m.blocks.length === 1;
          const qBody = m.blocks.map((b) => {
            if (b.type === "attach") {
              const label = formatUserAttachLabel(b);
              return `<p${rCls("sc-q-p sc-q-attach", b.rid)}>${esc(label)}</p>`;
            }
            return `<p${rCls("sc-q-p", b.rid)}>${renderInlineHtml(b.text, model.sanitize).replace(/\n/g, "<br>")}</p>`;
          }).join("");
          html += `<div class="sc-turn-user${singleBlock ? " is-single" : ""}">
            <span class="sc-q-seal" aria-hidden="true">${esc(qSeal)}</span>
            <div class="sc-q-body">${qBody}</div>
          </div>`;
        } else {
          const showAiHead = prevRole !== "calico";
          const blocksHtml = renderAiBlocksHtml(m.blocks, true);
          html += `<div class="sc-turn-ai">
            ${showAiHead ? `<div class="sc-ai-head">
              <span class="sc-ai-who">
                <span class="sc-ai-avatar">${CALICO_MARK_IMG}</span>
                <span class="sc-ai-name">${esc(model.assistantName)}</span>
                ${bylineRole ? `<span class="sc-ai-dot" aria-hidden="true">·</span><span class="sc-ai-role">${esc(bylineRole)}</span>` : ""}
              </span>
            </div>` : ""}
            ${blocksHtml}
          </div>`;
        }
        prevRole = m.role;
      }
      html += `</div>`;
    }

    if (model.showStamp) {
      html += `<footer class="sc-colophon">
        <div class="sc-colophon-left">
          <span class="sc-colophon-emblem">${CALICO_MARK_IMG}</span>
          <span class="sc-colophon-copy">
            <span class="sc-colophon-title">${esc(tr("share.brandTitle", "Calico · 你的个人 Super Agent"))}</span>
            <span class="sc-colophon-sub">${esc(tr("share.brandSub", "开源 · 本地优先"))}</span>
          </span>
        </div>
        <div class="sc-colophon-right">
          <span class="sc-colophon-url-wrap">
            <span class="sc-colophon-url">${esc(REPO_DISPLAY)}</span>
            <span class="sc-colophon-hint">${esc(tr("share.brandUrlHint", "扫码查看开源项目"))}</span>
          </span>
          <span class="sc-qr-box">${qrToSvg(REPO_URL)}</span>
        </div>
      </footer>`;
    }
    return html;
  }

  /* ──────────────────────────────────────────────────────────────────────────
     6. Pure Frontend Canvas 2D Engine (2× Retina Swiss Broadsheet, True Pixel Redaction)
     ────────────────────────────────────────────────────────────────────────── */
  const BROADSHEET_W = 640;
  const BROADSHEET_PAD_X = 44;
  const BROADSHEET_INNER_W = BROADSHEET_W - BROADSHEET_PAD_X * 2; // 552px
  const EDITORIAL_Q_BADGE_COL = 32;
  const EDITORIAL_Q_RIGHT_BREATH = 28;
  const EDITORIAL_Q_LINE_H = 23.5;
  const EDITORIAL_Q_BLOCK_GAP = 8;
  const COLOPHON_QR_SIZE = 52;

  function hRule(ctx, x, y, w, thickness, color) {
    ctx.fillStyle = color;
    ctx.fillRect(x, y, w, thickness);
  }

  function vRule(ctx, x, y, h, thickness, color) {
    ctx.fillStyle = color;
    ctx.fillRect(x, y, thickness, h);
  }

  function frameRect(ctx, x, y, w, h, thickness, color) {
    const t = Math.max(0.5, Number(thickness) || 1);
    hRule(ctx, x, y, w, t, color);
    hRule(ctx, x, y + h - t, w, t, color);
    vRule(ctx, x, y, h, t, color);
    vRule(ctx, x + w - t, y, h, t, color);
  }

  function roundRectPath(ctx, x, y, w, h, r) {
    let tl, tr, br, bl;
    if (Array.isArray(r)) {
      tl = Math.max(0, Number(r[0]) || 0);
      tr = Math.max(0, Number(r[1] ?? r[0]) || 0);
      br = Math.max(0, Number(r[2] ?? r[0]) || 0);
      bl = Math.max(0, Number(r[3] ?? r[1] ?? r[0]) || 0);
    } else {
      tl = tr = br = bl = Math.max(0, Number(r) || 0);
    }
    const f = Math.min(
      1,
      tl + tr > 0 ? w / (tl + tr) : 1,
      bl + br > 0 ? w / (bl + br) : 1,
      tl + bl > 0 ? h / (tl + bl) : 1,
      tr + br > 0 ? h / (tr + br) : 1,
    );
    tl *= f;
    tr *= f;
    br *= f;
    bl *= f;
    ctx.beginPath();
    ctx.moveTo(x + tl, y);
    ctx.arcTo(x + w, y, x + w, y + h, tr);
    ctx.arcTo(x + w, y + h, x, y + h, br);
    ctx.arcTo(x, y + h, x, y, bl);
    ctx.arcTo(x, y, x + w, y, tl);
    ctx.closePath();
  }

  function drawQrCanvas(ctx, x, y, size, url, pal, scale = 2) {
    ctx.save();
    const qrBg = pal.qrBg || (pal.isDark ? "#c6c2b8" : "#fcfbf8");
    const qrFg = pal.qrFg || (pal.isDark ? "#111113" : "#141413");
    const qrBorder = pal.qrBorder || (pal.isDark ? "#4e4c48" : "#191816");
    ctx.fillStyle = qrBg;
    ctx.fillRect(x, y, size, size);
    frameRect(ctx, x, y, size, size, 1, qrBorder);

    const m = buildQrMatrix(url);
    const N = m.length;
    const quiet = 2;
    const totalMods = N + quiet * 2;
    const inner = Math.max(1, size - 2);
    const pxScale = Math.max(1, Number(scale) || 2);
    const modDevPx = Math.max(1, Math.floor((inner * pxScale) / totalMods));
    const modLogical = modDevPx / pxScale;
    const qrSpan = modLogical * N;
    const originX = Math.round((x + (size - qrSpan) / 2) * pxScale) / pxScale;
    const originY = Math.round((y + (size - qrSpan) / 2) * pxScale) / pxScale;

    ctx.fillStyle = qrFg;
    for (let r = 0; r < N; r++) {
      let c = 0;
      while (c < N) {
        if (!m[r][c]) { c++; continue; }
        let run = 1;
        while (c + run < N && m[r][c + run]) run++;
        ctx.fillRect(originX + c * modLogical, originY + r * modLogical, run * modLogical, modLogical);
        c += run;
      }
    }
    ctx.restore();
  }

  function drawRedactedBlockCanvas(ctx, x, y, w, h, pal, radius = 0) {
    ctx.save();
    if (radius && ((Array.isArray(radius) && radius.some((v) => v > 0)) || Number(radius) > 0)) {
      roundRectPath(ctx, x, y, w, h, radius);
      ctx.fillStyle = pal.redactBg;
      ctx.fill();
      ctx.clip();
    } else {
      ctx.beginPath();
      ctx.moveTo(x, y);
      ctx.lineTo(x + w, y);
      ctx.lineTo(x + w, y + h);
      ctx.lineTo(x, y + h);
      ctx.closePath();
      ctx.fillStyle = pal.redactBg;
      ctx.fill();
      ctx.clip();
    }
    ctx.strokeStyle = pal.fg3;
    ctx.globalAlpha = 0.16;
    ctx.lineWidth = 1.5;
    for (let dx = -h; dx < w + h; dx += 10) {
      ctx.beginPath();
      ctx.moveTo(x + dx, y);
      ctx.lineTo(x + dx + h, y + h);
      ctx.stroke();
    }
    ctx.restore();
    if (w >= 72 && h >= 16) {
      ctx.save();
      ctx.fillStyle = pal.redactFg;
      ctx.font = `500 10.5px ${pal.monoFont}`;
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      const lbl = w >= 170 ? tr("share.redactCanvas", "REDACTED · 已隐私打码") : "REDACTED";
      ctx.fillText(lbl, x + w / 2, y + h / 2);
      ctx.restore();
    }
  }

  function measureTextWidth(ctx, str) {
    const m = ctx.measureText(str);
    return m && typeof m.width === "number" ? m.width : str.length * 7;
  }

  function wrapPlainLines(ctx, text, maxW, font) {
    ctx.font = font;
    const out = [];
    for (const para of String(text ?? "").split("\n")) {
      if (!para) { out.push(""); continue; }
      let cur = "";
      for (const ch of para) {
        const next = cur + ch;
        if (measureTextWidth(ctx, next) > maxW && cur.length > 0) {
          out.push(cur);
          cur = ch === " " ? "" : ch;
        } else {
          cur = next;
        }
      }
      if (cur || !para.length) out.push(cur);
    }
    return out.length ? out : [""];
  }

  // Kinsoku line-break punctuation sets (CJK + Latin)
  const KINSOKU_NO_START_RE = /^[）)\]】》」』〕〉｝〗”’、。，：；！？·・…—～％‰℃℉°,.:;!?%]$/;
  const KINSOKU_NO_END_RE = /^[（(\[【《「『〔〈｛〖“‘¥￥$]$/;
  // Atomic Latin / numeric / unit / ratio / range runs + spaces + individual Unicode codepoints
  const PROSE_RUN_RE = /[ \t]+|[+\-−~±≈≤≥]\d+(?:[._:/\-–~+×*,]\d+)*(?:[A-Za-z%‰℃℉°×+]+)?|[A-Za-z0-9]+(?:[._:/\-–~+×*,'’][A-Za-z0-9]+)*[%‰℃℉°×+]*|[\s\S]/gu;

  function segmentProseRuns(text) {
    const s = String(text ?? "");
    if (!s) return [];
    return s.match(PROSE_RUN_RE) || [];
  }

  // Adaptive metrics-card typography & line-wrapping constants
  const METRIC_COL_PAD = 16;
  const METRIC_LABEL_FS = 11;
  const METRIC_LABEL_LH = 15;
  const METRIC_DELTA_FS = 11.5;
  const METRIC_DELTA_LH = 15.5;
  const METRIC_VAL_SINGLE_SIZES = [24, 22, 20, 18, 16, 15];
  const METRIC_ROW_GAP = 14;
  const METRIC_CJK_CHAR_RE = /^[\u4e00-\u9fff]$/;
  const METRIC_LATIN_UNIT_RE = /^[A-Za-z%‰℃℉°µμΩ]{1,5}$/;
  const METRIC_NUM_PREFIX_RE = /^(?:[+\-−~±≈≤≥$¥￥€£])?\d/;
  const METRIC_SEP_TOKEN_RE = /^[/／|·•]$/;
  const METRIC_OVERLONG_SUB_RE = /[^/\-_–~.,]+[/\-_–~.,]*|[/\-_–~.,]+/g;

  function wrapMetricLines(ctx, text, maxW, font, opts = null) {
    const safeMaxW = Math.max(24, Number(maxW) || 24);
    const bindUnits = !!opts?.bindUnits;
    const bindSlashes = !!opts?.bindSlashes;
    ctx.font = font;

    const pushOverlongToken = (lines, curLine, rawTok) => {
      const emitChars = (str, line) => {
        let cur = line;
        for (const ch of Array.from(str)) {
          const cand = cur + ch;
          if (cur.length > 0 && measureTextWidth(ctx, cand) > safeMaxW) {
            lines.push(cur.replace(/[ \t]+$/, ""));
            cur = (ch === " " || ch === "\t") ? "" : ch;
          } else {
            cur = cand;
          }
        }
        return cur;
      };

      const subs = String(rawTok).match(METRIC_OVERLONG_SUB_RE);
      if (subs && subs.length > 1) {
        let cur = curLine;
        for (const sub of subs) {
          const cand = cur + sub;
          if (measureTextWidth(ctx, cand) <= safeMaxW) {
            cur = cand;
            continue;
          }
          if (cur.length > 0) {
            lines.push(cur.replace(/[ \t]+$/, ""));
            cur = "";
          }
          if (measureTextWidth(ctx, sub) <= safeMaxW) {
            cur = sub;
          } else {
            cur = emitChars(sub, "");
          }
        }
        return cur;
      }
      return emitChars(rawTok, curLine);
    };

    const out = [];
    for (const rawPara of String(text ?? "").split("\n")) {
      const para = rawPara.replace(/[ \t]+$/, "");
      if (!para) {
        out.push("");
        continue;
      }
      if (measureTextWidth(ctx, para) <= safeMaxW) {
        out.push(para);
        continue;
      }

      const runs = segmentProseRuns(para);
      const items = [];
      let ri = 0;
      while (ri < runs.length) {
        const r = runs[ri];
        if (/^[ \t]+$/.test(r)) {
          if (items.length > 0 && items[items.length - 1].type === "cluster"
            && ri + 1 < runs.length && !/^[ \t]+$/.test(runs[ri + 1]) && KINSOKU_NO_START_RE.test(runs[ri + 1])) {
            let tail = r;
            ri++;
            while (ri < runs.length && !/^[ \t]+$/.test(runs[ri]) && KINSOKU_NO_START_RE.test(runs[ri])) {
              tail += runs[ri];
              ri++;
            }
            items[items.length - 1].text += tail;
            continue;
          }
          items.push({ type: "space", text: r });
          ri++;
          continue;
        }
        if (KINSOKU_NO_START_RE.test(r) && items.length > 0 && items[items.length - 1].type === "cluster") {
          items[items.length - 1].text += r;
          ri++;
          continue;
        }
        let chunk = r;
        ri++;
        if (KINSOKU_NO_END_RE.test(r)) {
          while (ri < runs.length && !/^[ \t]+$/.test(runs[ri]) && KINSOKU_NO_END_RE.test(runs[ri])) {
            chunk += runs[ri];
            ri++;
          }
          if (ri < runs.length && !/^[ \t]+$/.test(runs[ri])) {
            chunk += runs[ri];
            ri++;
          }
        }
        while (ri < runs.length && !/^[ \t]+$/.test(runs[ri]) && KINSOKU_NO_START_RE.test(runs[ri])) {
          chunk += runs[ri];
          ri++;
        }
        items.push({ type: "cluster", text: chunk });
      }

      const grouped = [];
      let gi = 0;
      while (gi < items.length) {
        const it = items[gi];
        if (it.type !== "cluster") {
          grouped.push(it);
          gi++;
          continue;
        }
        let textAcc = it.text;
        gi++;
        if (bindUnits && METRIC_NUM_PREFIX_RE.test(textAcc)) {
          let look = gi;
          let sp = "";
          if (look < items.length && items[look].type === "space") {
            sp = items[look].text;
            look++;
          }
          if (look < items.length && items[look].type === "cluster") {
            const firstUnit = items[look].text;
            if (METRIC_CJK_CHAR_RE.test(firstUnit)) {
              let cjkEnd = look;
              let unitTxt = "";
              while (cjkEnd < items.length && items[cjkEnd].type === "cluster" && METRIC_CJK_CHAR_RE.test(items[cjkEnd].text)) {
                unitTxt += items[cjkEnd].text;
                cjkEnd++;
              }
              const cjkCount = cjkEnd - look;
              if (cjkCount >= 1 && cjkCount <= 3) {
                const cand = textAcc + sp + unitTxt;
                if (measureTextWidth(ctx, cand) <= safeMaxW) {
                  textAcc = cand;
                  gi = cjkEnd;
                }
              }
            } else if (sp && METRIC_LATIN_UNIT_RE.test(firstUnit)) {
              const cand = textAcc + sp + firstUnit;
              if (measureTextWidth(ctx, cand) <= safeMaxW) {
                textAcc = cand;
                gi = look + 1;
              }
            }
          }
        }
        if (bindSlashes) {
          let look = gi;
          let sp = "";
          if (look < items.length && items[look].type === "space") {
            sp = items[look].text;
            look++;
          }
          if (look < items.length && items[look].type === "cluster" && METRIC_SEP_TOKEN_RE.test(items[look].text)) {
            const cand = textAcc + sp + items[look].text;
            if (measureTextWidth(ctx, cand) <= safeMaxW) {
              textAcc = cand;
              gi = look + 1;
            }
          }
        }
        grouped.push({ type: "cluster", text: textAcc });
      }

      const paraLines = [];
      let cur = "";
      let pendingSpace = "";
      for (const it of grouped) {
        if (it.type === "space") {
          if (cur.length > 0) pendingSpace = it.text;
          continue;
        }
        const tok = it.text;
        const tokW = measureTextWidth(ctx, tok);
        if (tokW <= safeMaxW) {
          const cand = cur.length > 0 ? (cur + pendingSpace + tok) : tok;
          if (cur.length > 0 && measureTextWidth(ctx, cand) > safeMaxW) {
            paraLines.push(cur.replace(/[ \t]+$/, ""));
            cur = tok;
          } else {
            cur = cand;
          }
          pendingSpace = "";
          continue;
        }
        pendingSpace = "";
        if (cur.length > 0) {
          paraLines.push(cur.replace(/[ \t]+$/, ""));
          cur = "";
        }
        cur = pushOverlongToken(paraLines, "", tok);
      }
      if (cur.length > 0) paraLines.push(cur.replace(/[ \t]+$/, ""));
      for (const pl of paraLines) out.push(pl);
    }
    return out.length ? out : [""];
  }

  function layoutMetricsBlockCanvas(mCtx, b, availW, indentX, y, model, pal) {
    const cols = b.items.length === 4 ? 2 : Math.min(3, Math.max(1, b.items.length));
    const colW = availW / cols;
    const labelFont = `500 ${METRIC_LABEL_FS}px ${pal.bodyFont}`;
    const deltaFont = `500 ${METRIC_DELTA_FS}px ${pal.bodyFont}`;
    const numRows = Math.ceil(b.items.length / cols);
    const rows = [];
    const flatItems = [];
    let curRowY = 16;

    for (let r = 0; r < numRows; r++) {
      const rowCells = [];
      for (let col = 0; col < cols; col++) {
        const idx = r * cols + col;
        if (idx >= b.items.length) break;
        const it = b.items[idx];
        const padLeft = col > 0 ? METRIC_COL_PAD : 0;
        const padRight = col < cols - 1 ? METRIC_COL_PAD : 0;
        const cellMaxW = Math.max(48, colW - padLeft - padRight);
        const xOff = col * colW + padLeft;

        const label = plainInlineText(it.label, model.sanitize);
        const value = plainInlineText(it.value, model.sanitize);
        const delta = it.delta ? plainInlineText(it.delta, model.sanitize) : "";

        const labelLines = wrapMetricLines(mCtx, label, cellMaxW, labelFont);
        let valueSize = 0;
        let valueLines = null;
        if (!value.includes("\n")) {
          for (const fs of METRIC_VAL_SINGLE_SIZES) {
            mCtx.font = `700 ${fs}px ${pal.bodyFont}`;
            if (measureTextWidth(mCtx, value) <= cellMaxW) {
              valueSize = fs;
              valueLines = [value];
              break;
            }
          }
        }
        if (!valueLines) {
          valueSize = cellMaxW < 110 ? 15 : 16;
          valueLines = wrapMetricLines(mCtx, value, cellMaxW, `700 ${valueSize}px ${pal.bodyFont}`, {
            bindUnits: true,
            bindSlashes: true,
          });
        }
        const valueLineH = Math.round(valueSize * 1.24);
        const deltaLines = delta ? wrapMetricLines(mCtx, delta, cellMaxW, deltaFont) : [];

        rowCells.push({
          col,
          xOff,
          cellMaxW,
          padLeft,
          padRight,
          label,
          value,
          delta,
          tone: it.tone,
          labelLines,
          valueSize,
          valueLineH,
          valueLines,
          deltaLines,
          labelY: 13,
          valueY: 43,
          deltaY: 0,
          contentBottom: 0,
        });
      }

      const uniformLabelLines = rowCells.length > 0 && rowCells.every((c) => c.labelLines.length === rowCells[0].labelLines.length);
      const rowMaxSingleValFs = rowCells.reduce(
        (mx, c) => (c.valueLines.length === 1 && c.valueSize > mx ? c.valueSize : mx),
        0
      );

      for (const c of rowCells) {
        c.labelY = 13;
        const labelBottomY = 16 + (c.labelLines.length - 1) * METRIC_LABEL_LH;
        const valTopY = labelBottomY + 8;
        const valAscent = Math.round(c.valueSize * 0.80);
        const alignDrop = (uniformLabelLines && c.valueLines.length === 1 && rowMaxSingleValFs > c.valueSize)
          ? Math.round((rowMaxSingleValFs - c.valueSize) * 0.65)
          : 0;
        c.valueY = valTopY + valAscent + alignDrop;
        const valDescent = Math.ceil(c.valueSize * 0.24);
        const valueBottomY = c.valueY + (c.valueLines.length - 1) * c.valueLineH + valDescent;
        if (c.deltaLines.length > 0) {
          c.deltaY = valueBottomY + 14;
          c.contentBottom = c.deltaY + (c.deltaLines.length - 1) * METRIC_DELTA_LH + 5;
        } else {
          c.deltaY = 0;
          c.contentBottom = valueBottomY + 5;
        }
        flatItems.push(c);
      }

      const rowContentH = Math.max(66, ...rowCells.map((c) => c.contentBottom));
      const rowH = rowContentH + 8;
      const offsetY = curRowY;
      curRowY += rowH;
      let sepY = null;
      if (r < numRows - 1) {
        sepY = curRowY + Math.floor(METRIC_ROW_GAP / 2);
        curRowY += METRIC_ROW_GAP;
      }
      rows.push({
        index: r,
        offsetY,
        h: rowH,
        dividerTop: 2,
        dividerBottom: rowH - 12,
        sepY,
        cells: rowCells,
      });
    }

    const totalH = curRowY;
    return {
      kind: "metrics",
      rid: b.rid,
      xOff: indentX,
      availW,
      y,
      cols,
      colW,
      rows,
      items: flatItems,
      h: totalH,
    };
  }

  function inlineFontFor(tok, fontSize, pal, baseWeight = 400) {
    const kind = tok.kind;
    const isBold = kind === "bold" || !!tok.bold;
    const isItalic = kind === "italic" || !!tok.italic;
    if (kind === "code") return `${isItalic ? "italic " : ""}${isBold ? 600 : 400} ${Math.max(10.5, fontSize - 1.5)}px ${pal.monoFont}`;
    if (kind === "masked") return `500 ${Math.max(9.5, fontSize - 2.5)}px ${pal.monoFont}`;
    const w = isBold ? 650 : baseWeight;
    return `${isItalic ? "italic " : ""}${w} ${fontSize}px ${pal.bodyFont}`;
  }

  function inlineCodePadX(fontSize) {
    return fontSize <= 12 ? 9 : 11;
  }

  function measureInlineNaturalMetrics(ctx, tokens, fontSize, pal, baseWeight = 400) {
    const padX = inlineCodePadX(fontSize);
    let maxLineW = 0;
    let curLineW = 0;
    let maxAtomW = 0;
    let curClusterW = 0;
    let bindNext = false;

    const flushCluster = () => {
      if (curClusterW > maxAtomW) maxAtomW = curClusterW;
      curClusterW = 0;
      bindNext = false;
    };

    for (const tok of tokens) {
      const font = inlineFontFor(tok, fontSize, pal, baseWeight);
      ctx.font = font;
      if (tok.kind === "masked") {
        const w = Math.max(fontSize <= 12 ? 26 : 30, measureTextWidth(ctx, "•••") + (fontSize <= 12 ? 10 : 12));
        curLineW += w;
        if (bindNext) { curClusterW += w; bindNext = false; }
        else { flushCluster(); curClusterW = w; }
        continue;
      }
      if (tok.kind === "code") {
        const w = measureTextWidth(ctx, tok.text) + padX;
        curLineW += w;
        if (bindNext) { curClusterW += w; bindNext = false; }
        else { flushCluster(); curClusterW = w; }
        continue;
      }
      const parts = String(tok.text ?? "").split("\n");
      for (let pi = 0; pi < parts.length; pi++) {
        if (pi > 0) {
          flushCluster();
          if (curLineW > maxLineW) maxLineW = curLineW;
          curLineW = 0;
        }
        const runs = segmentProseRuns(parts[pi]);
        for (const r of runs) {
          const rw = measureTextWidth(ctx, r);
          curLineW += rw;
          if (/^[ \t]+$/.test(r)) {
            flushCluster();
            continue;
          }
          if (KINSOKU_NO_START_RE.test(r)) {
            curClusterW += rw;
          } else if (KINSOKU_NO_END_RE.test(r)) {
            if (!bindNext) flushCluster();
            curClusterW += rw;
            bindNext = true;
          } else if (bindNext) {
            curClusterW += rw;
            bindNext = false;
          } else {
            flushCluster();
            curClusterW = rw;
          }
        }
      }
    }
    flushCluster();
    if (curLineW > maxLineW) maxLineW = curLineW;
    return { naturalW: maxLineW, maxAtomW };
  }

  function computeTableColWidths(ctx, headers, rows, innerW, pal, sanitize) {
    const colCount = Math.max(1, headers.length);
    if (colCount === 1) return [innerW];
    const cellPadX = 18;
    const minFloor = Math.min(46, Math.floor(innerW / colCount));
    const prefW = new Array(colCount).fill(minFloor);
    const minW = new Array(colCount).fill(minFloor);
    const atomCap = Math.max(minFloor, Math.floor(innerW * 0.44));

    for (let ci = 0; ci < colCount; ci++) {
      const hToks = tokenizeInline(headers[ci] || "", sanitize);
      const hm = measureInlineNaturalMetrics(ctx, hToks, 12, pal, 650);
      let maxNat = hm.naturalW;
      let maxAtom = Math.min(hm.naturalW, hm.maxAtomW);
      for (const row of rows) {
        const cToks = tokenizeInline(row.cells[ci] || "", sanitize);
        const cm = measureInlineNaturalMetrics(ctx, cToks, 12, pal, 400);
        if (cm.naturalW > maxNat) maxNat = cm.naturalW;
        if (cm.maxAtomW > maxAtom) maxAtom = cm.maxAtomW;
      }
      prefW[ci] = Math.max(minFloor, Math.ceil(maxNat + cellPadX));
      minW[ci] = Math.max(minFloor, Math.min(atomCap, Math.ceil(maxAtom + cellPadX)));
    }

    const sumPref = prefW.reduce((a, b) => a + b, 0);
    let widths;
    if (sumPref <= innerW) {
      const extra = innerW - sumPref;
      widths = prefW.map((w) => w + (sumPref > 0 ? extra * (w / sumPref) : extra / colCount));
    } else {
      const sumMin = minW.reduce((a, b) => a + b, 0);
      if (sumMin >= innerW) {
        widths = minW.map((w) => (innerW * w) / sumMin);
      } else {
        const rem = innerW - sumMin;
        const weights = prefW.map((w, ci) => Math.pow(Math.max(0, w - minW[ci]), 0.85));
        const sumWeights = weights.reduce((a, b) => a + b, 0);
        widths = minW.map((mw, ci) => mw + (sumWeights > 0 ? rem * (weights[ci] / sumWeights) : rem / colCount));
      }
    }

    const rounded = widths.map((w) => Math.max(36, Math.round(w)));
    const diff = innerW - rounded.reduce((a, b) => a + b, 0);
    rounded[rounded.length - 1] = Math.max(36, rounded[rounded.length - 1] + diff);
    return rounded;
  }

  function layoutInlineTokens(ctx, tokens, maxW, fontSize, pal, baseWeight = 400) {
    const safeMaxW = Math.max(24, Number(maxW) || 24);
    const padX = inlineCodePadX(fontSize);
    const lines = [[]];
    let curW = 0;

    const pushNewLine = () => {
      lines.push([]);
      curW = 0;
    };

    const canMergeSeg = (a, b) => a && b
      && a.kind !== "code" && a.kind !== "masked"
      && b.kind !== "code" && b.kind !== "masked"
      && a.kind === b.kind
      && !!a.bold === !!b.bold
      && !!a.italic === !!b.italic
      && !!a.strike === !!b.strike
      && !!a.link === !!b.link;

    const appendPiece = (pc) => {
      const line = lines[lines.length - 1];
      if (pc.kind === "masked") {
        line.push({ kind: "masked", text: "•••", w: pc.w });
        curW += pc.w;
        return;
      }
      if (pc.kind === "code") {
        line.push({ kind: "code", text: pc.text, w: pc.w, ...pc.flags });
        curW += pc.w;
        return;
      }
      const prev = line.length ? line[line.length - 1] : null;
      const cand = { kind: pc.kind, text: pc.text, w: pc.w, ...pc.flags };
      if (canMergeSeg(prev, cand)) {
        prev.text += pc.text;
        ctx.font = pc.font;
        const nextW = measureTextWidth(ctx, prev.text);
        curW += nextW - prev.w;
        prev.w = nextW;
      } else {
        line.push(cand);
        curW += pc.w;
      }
    };

    // Split token stream into explicit '\n'-delimited paragraph lines of atomic pieces
    const paraPieceLines = [[]];
    for (const tok of tokens) {
      const font = inlineFontFor(tok, fontSize, pal, baseWeight);
      ctx.font = font;
      if (tok.kind === "masked") {
        const w = Math.max(fontSize <= 12 ? 26 : 30, measureTextWidth(ctx, "•••") + (fontSize <= 12 ? 10 : 12));
        paraPieceLines[paraPieceLines.length - 1].push({
          isSpace: false, kind: "masked", text: "•••", w, flags: {}, font, noStart: false, noEnd: false,
        });
        continue;
      }
      if (tok.kind === "code") {
        const flags = { bold: !!tok.bold, italic: !!tok.italic, strike: !!tok.strike, link: !!tok.link };
        const w = measureTextWidth(ctx, tok.text) + padX;
        paraPieceLines[paraPieceLines.length - 1].push({
          isSpace: false, kind: "code", text: tok.text, w, flags, font, noStart: false, noEnd: false,
        });
        continue;
      }
      const flags = {
        bold: tok.kind === "bold" || !!tok.bold,
        italic: tok.kind === "italic" || !!tok.italic,
        strike: !!tok.strike,
        link: !!tok.link,
      };
      const parts = String(tok.text ?? "").split("\n");
      for (let pi = 0; pi < parts.length; pi++) {
        if (pi > 0) paraPieceLines.push([]);
        const target = paraPieceLines[paraPieceLines.length - 1];
        for (const run of segmentProseRuns(parts[pi])) {
          const isSpace = /^[ \t]+$/.test(run);
          const rw = measureTextWidth(ctx, run);
          target.push({
            isSpace,
            kind: tok.kind,
            text: run,
            w: rw,
            flags,
            font,
            noStart: !isSpace && KINSOKU_NO_START_RE.test(run),
            noEnd: !isSpace && KINSOKU_NO_END_RE.test(run),
          });
        }
      }
    }

    const splitOverlongSubtokens = (str) => {
      const subs = String(str || "").match(/[^/\-_–~]+[/\-_–~]*|[/\-_–~]+/g);
      return subs && subs.length > 1 ? subs : null;
    };

    const emitForceBrokenCode = (pc, reserveTailW = 0) => {
      ctx.font = pc.font;
      const emitCharChunk = (rawStr, tailReserve) => {
        const chars = Array.from(rawStr);
        let chunk = "";
        for (let ci = 0; ci < chars.length; ci++) {
          const ch = chars[ci];
          const nxt = chunk + ch;
          const nxtW = measureTextWidth(ctx, nxt) + padX;
          if (curW + nxtW > safeMaxW && (chunk.length > 0 || curW > 0)) {
            if (chunk.length > 0) {
              appendPiece({ ...pc, text: chunk, w: measureTextWidth(ctx, chunk) + padX });
            }
            pushNewLine();
            chunk = ch;
          } else {
            chunk = nxt;
          }
        }
        if (chunk.length > 0) {
          const cw = measureTextWidth(ctx, chunk) + padX;
          if (tailReserve > 0 && curW + cw + tailReserve > safeMaxW) {
            const chunkChars = Array.from(chunk);
            if (chunkChars.length >= 2) {
              const head = chunkChars.slice(0, -1).join("");
              const tail = chunkChars[chunkChars.length - 1];
              appendPiece({ ...pc, text: head, w: measureTextWidth(ctx, head) + padX });
              pushNewLine();
              appendPiece({ ...pc, text: tail, w: measureTextWidth(ctx, tail) + padX });
              return;
            }
          }
          appendPiece({ ...pc, text: chunk, w: cw });
        }
      };

      const subs = splitOverlongSubtokens(pc.text);
      if (subs) {
        let acc = "";
        for (let si = 0; si < subs.length; si++) {
          const isLast = si === subs.length - 1;
          const sub = subs[si];
          const cand = acc + sub;
          const candW = measureTextWidth(ctx, cand) + padX;
          const needW = candW + (isLast ? reserveTailW : 0);
          if (curW + needW <= safeMaxW) {
            acc = cand;
            continue;
          }
          if (acc) {
            appendPiece({ ...pc, text: acc, w: measureTextWidth(ctx, acc) + padX });
            acc = "";
            pushNewLine();
          } else if (curW > 0) {
            pushNewLine();
          }
          const subW = measureTextWidth(ctx, sub) + padX;
          if (subW + (isLast ? reserveTailW : 0) <= safeMaxW) {
            acc = sub;
          } else {
            emitCharChunk(sub, isLast ? reserveTailW : 0);
          }
        }
        if (acc) {
          appendPiece({ ...pc, text: acc, w: measureTextWidth(ctx, acc) + padX });
        }
        return;
      }
      emitCharChunk(pc.text, reserveTailW);
    };

    const emitForceBrokenText = (pc, reserveTailW = 0) => {
      ctx.font = pc.font;
      const emitCharChunk = (rawStr, tailReserve) => {
        const chars = Array.from(rawStr);
        let chunk = "";
        for (let ci = 0; ci < chars.length; ci++) {
          const ch = chars[ci];
          const nxt = chunk + ch;
          const nxtW = measureTextWidth(ctx, nxt);
          if (curW + nxtW > safeMaxW && (chunk.length > 0 || curW > 0)) {
            if (chunk.length > 0) {
              appendPiece({ ...pc, text: chunk, w: measureTextWidth(ctx, chunk) });
            }
            pushNewLine();
            chunk = ch;
          } else {
            chunk = nxt;
          }
        }
        if (chunk.length > 0) {
          const cw = measureTextWidth(ctx, chunk);
          if (tailReserve > 0 && curW + cw + tailReserve > safeMaxW) {
            const chunkChars = Array.from(chunk);
            if (chunkChars.length >= 2) {
              let cut = chunkChars.length - 1;
              while (cut > 1 && KINSOKU_NO_START_RE.test(chunkChars[cut])) cut--;
              const head = chunkChars.slice(0, cut).join("");
              const tail = chunkChars.slice(cut).join("");
              appendPiece({ ...pc, text: head, w: measureTextWidth(ctx, head) });
              pushNewLine();
              appendPiece({ ...pc, text: tail, w: measureTextWidth(ctx, tail) });
              return;
            }
          }
          appendPiece({ ...pc, text: chunk, w: cw });
        }
      };

      const subs = splitOverlongSubtokens(pc.text);
      if (subs) {
        let acc = "";
        for (let si = 0; si < subs.length; si++) {
          const isLast = si === subs.length - 1;
          const sub = subs[si];
          const cand = acc + sub;
          const candW = measureTextWidth(ctx, cand);
          const needW = candW + (isLast ? reserveTailW : 0);
          if (curW + needW <= safeMaxW) {
            acc = cand;
            continue;
          }
          if (acc) {
            appendPiece({ ...pc, text: acc, w: measureTextWidth(ctx, acc) });
            acc = "";
            pushNewLine();
          } else if (curW > 0) {
            pushNewLine();
          }
          const subW = measureTextWidth(ctx, sub);
          if (subW + (isLast ? reserveTailW : 0) <= safeMaxW) {
            acc = sub;
          } else {
            emitCharChunk(sub, isLast ? reserveTailW : 0);
          }
        }
        if (acc) {
          appendPiece({ ...pc, text: acc, w: measureTextWidth(ctx, acc) });
        }
        return;
      }
      emitCharChunk(pc.text, reserveTailW);
    };

    for (let pli = 0; pli < paraPieceLines.length; pli++) {
      if (pli > 0) pushNewLine();
      const pieces = paraPieceLines[pli];
      if (!pieces.length) continue;

      // Group pieces into Kinsoku clusters (opening brackets bind forward, closing/trailing punctuation binds backward across token & optional-space boundaries)
      const items = [];
      let idx = 0;
      while (idx < pieces.length) {
        const p = pieces[idx];
        if (p.isSpace) {
          if (items.length > 0 && items[items.length - 1].type === "cluster"
            && idx + 1 < pieces.length && !pieces[idx + 1].isSpace && pieces[idx + 1].noStart) {
            const prev = items[items.length - 1];
            prev.pieces.push(p);
            prev.w += p.w;
            idx++;
            while (idx < pieces.length && !pieces[idx].isSpace && pieces[idx].noStart) {
              prev.pieces.push(pieces[idx]);
              prev.w += pieces[idx].w;
              idx++;
            }
            continue;
          }
          items.push({ type: "space", piece: p, w: p.w });
          idx++;
          continue;
        }
        if (p.noStart && items.length > 0 && items[items.length - 1].type === "cluster") {
          const prev = items[items.length - 1];
          prev.pieces.push(p);
          prev.w += p.w;
          idx++;
          continue;
        }
        const cluster = { type: "cluster", pieces: [p], w: p.w };
        idx++;
        if (p.noEnd) {
          while (idx < pieces.length && !pieces[idx].isSpace && pieces[idx].noEnd) {
            cluster.pieces.push(pieces[idx]);
            cluster.w += pieces[idx].w;
            idx++;
          }
          if (idx < pieces.length && !pieces[idx].isSpace) {
            cluster.pieces.push(pieces[idx]);
            cluster.w += pieces[idx].w;
            idx++;
          }
        }
        while (idx < pieces.length && !pieces[idx].isSpace && pieces[idx].noStart) {
          cluster.pieces.push(pieces[idx]);
          cluster.w += pieces[idx].w;
          idx++;
        }
        items.push(cluster);
      }

      let pendingSpace = null;
      let emittedInPara = false;
      for (const item of items) {
        if (item.type === "space") {
          if (!emittedInPara && curW === 0) {
            appendPiece(item.piece);
          } else if (curW > 0) {
            pendingSpace = item.piece;
          }
          continue;
        }
        emittedInPara = true;
        const spW = pendingSpace ? pendingSpace.w : 0;
        if (item.w <= safeMaxW) {
          if (curW > 0 && curW + spW + item.w > safeMaxW) {
            pushNewLine();
            pendingSpace = null;
          }
          if (pendingSpace) {
            appendPiece(pendingSpace);
            pendingSpace = null;
          }
          for (const pc of item.pieces) appendPiece(pc);
          continue;
        }

        // Single cluster exceeds entire line width: start cleanly on a new line and force-break safely without stranding noStart punctuation
        pendingSpace = null;
        if (curW > 0) pushNewLine();

        let tailStart = item.pieces.length;
        while (tailStart > 0 && item.pieces[tailStart - 1].noStart) tailStart--;
        let tailNoStartW = 0;
        for (let t = tailStart; t < item.pieces.length; t++) tailNoStartW += item.pieces[t].w;
        const reserveTail = tailNoStartW > 0 && tailNoStartW < safeMaxW * 0.5 ? tailNoStartW : 0;

        for (let k = 0; k < item.pieces.length; k++) {
          const pc = item.pieces[k];
          const isBeforeTail = reserveTail > 0 && k === tailStart - 1;
          const tailExtra = isBeforeTail ? reserveTail : 0;
          if (pc.kind === "masked") {
            if (curW > 0 && curW + pc.w > safeMaxW) pushNewLine();
            appendPiece(pc);
          } else if (pc.kind === "code") {
            if (curW + pc.w + tailExtra <= safeMaxW) {
              appendPiece(pc);
            } else if (curW > 0 && pc.w + tailExtra <= safeMaxW) {
              pushNewLine();
              appendPiece(pc);
            } else {
              emitForceBrokenCode(pc, tailExtra);
            }
          } else if (pc.noStart) {
            if (curW > 0 && curW + pc.w > safeMaxW) pushNewLine();
            appendPiece(pc);
          } else {
            if (curW + pc.w + tailExtra <= safeMaxW) {
              appendPiece(pc);
            } else if (curW > 0 && pc.w + tailExtra <= safeMaxW) {
              pushNewLine();
              appendPiece(pc);
            } else {
              emitForceBrokenText(pc, tailExtra);
            }
          }
        }
      }
    }
    return lines;
  }

  function layoutInlineLines(ctx, rawText, maxW, fontSize, pal, sanitize, baseWeight = 400) {
    return layoutInlineTokens(ctx, tokenizeInline(rawText, sanitize), maxW, fontSize, pal, baseWeight);
  }

  function paintInlineLines(ctx, lines, x, y, lineH, fontSize, color, pal, onDarkBubble = false, baseWeight = 400, opts = null) {
    ctx.textAlign = "left";
    ctx.textBaseline = "alphabetic";
    const padX = inlineCodePadX(fontSize);
    const codeHalfPad = padX / 2;
    const codeFill = opts?.codeBg || (onDarkBubble ? "rgba(255,255,255,0.15)" : (pal.codePillBg || pal.bg2));
    const codeBorder = opts?.codeBorder || (onDarkBubble ? "rgba(255,255,255,0.20)" : (pal.codePillBorder || pal.line2));
    const codeFg = opts?.codeFg || (onDarkBubble ? color : (pal.codePillFg || color));
    const codeRadius = opts?.codeRadius ?? pal.codePillRadius ?? 2;
    const boldColor = opts?.boldColor || color;
    const align = opts?.align || "left";
    const boxW = Number(opts?.maxW || 0);

    for (let li = 0; li < lines.length; li++) {
      let cx = x;
      if (boxW > 0 && (align === "right" || align === "center")) {
        const lw = lines[li].reduce((acc, s) => acc + s.w, 0);
        if (lw < boxW) {
          cx += align === "right" ? (boxW - lw) : (boxW - lw) / 2;
        }
      }
      const ly = y + li * lineH;
      for (const seg of lines[li]) {
        if (seg.kind === "masked") {
          const pillH = Math.round(fontSize * 1.24);
          const py = ly - Math.round(fontSize * 0.94);
          ctx.save();
          roundRectPath(ctx, cx + 1, py, seg.w - 2, pillH, 2);
          ctx.fillStyle = onDarkBubble ? "rgba(255,255,255,0.18)" : pal.redactBg;
          ctx.fill();
          ctx.fillStyle = onDarkBubble ? "rgba(255,255,255,0.85)" : pal.redactFg;
          ctx.font = `500 ${Math.max(9.5, fontSize - 2.5)}px ${pal.monoFont}`;
          ctx.textAlign = "center";
          ctx.textBaseline = "middle";
          ctx.fillText("•••", cx + seg.w / 2, py + pillH / 2);
          ctx.restore();
          cx += seg.w;
        } else if (seg.kind === "code") {
          const pillH = Math.round(fontSize * 1.28);
          const py = ly - Math.round(fontSize * 0.96);
          ctx.save();
          if (codeRadius > 0) {
            roundRectPath(ctx, cx + 1, py, seg.w - 2, pillH, codeRadius);
            ctx.fillStyle = codeFill;
            ctx.fill();
            ctx.strokeStyle = codeBorder;
            ctx.lineWidth = 1;
            ctx.stroke();
          } else {
            ctx.fillStyle = codeFill;
            ctx.fillRect(cx + 1, py, seg.w - 2, pillH);
            frameRect(ctx, cx + 1, py, seg.w - 2, pillH, 1, codeBorder);
          }
          ctx.fillStyle = codeFg;
          ctx.font = `${seg.italic ? "italic " : ""}${seg.bold ? 600 : 400} ${Math.max(10.5, fontSize - 1.5)}px ${pal.monoFont}`;
          ctx.textAlign = "left";
          ctx.textBaseline = "alphabetic";
          ctx.fillText(seg.text, cx + codeHalfPad, ly - 0.5);
          if (seg.strike) {
            ctx.strokeStyle = codeFg;
            ctx.globalAlpha = 0.65;
            ctx.lineWidth = 1;
            ctx.beginPath();
            ctx.moveTo(cx + 4, ly - fontSize * 0.34);
            ctx.lineTo(cx + seg.w - 4, ly - fontSize * 0.34);
            ctx.stroke();
          }
          ctx.restore();
          cx += seg.w;
        } else {
          const isBold = seg.kind === "bold" || !!seg.bold;
          const isItalic = seg.kind === "italic" || !!seg.italic;
          const w = isBold ? 650 : baseWeight;
          ctx.fillStyle = isBold ? boldColor : color;
          ctx.font = `${isItalic ? "italic " : ""}${w} ${fontSize}px ${pal.bodyFont}`;
          ctx.fillText(seg.text, cx, ly);
          if (seg.link) {
            ctx.save();
            ctx.strokeStyle = onDarkBubble ? color : pal.line2;
            ctx.globalAlpha = onDarkBubble ? 0.55 : 1;
            ctx.lineWidth = 1;
            ctx.beginPath();
            ctx.moveTo(cx, ly + 2);
            ctx.lineTo(cx + seg.w, ly + 2);
            ctx.stroke();
            ctx.restore();
          }
          if (seg.strike) {
            ctx.save();
            ctx.strokeStyle = isBold ? boldColor : color;
            ctx.globalAlpha = 0.6;
            ctx.lineWidth = 1;
            ctx.beginPath();
            ctx.moveTo(cx, ly - fontSize * 0.34);
            ctx.lineTo(cx + seg.w, ly - fontSize * 0.34);
            ctx.stroke();
            ctx.restore();
          }
          cx += seg.w;
        }
      }
    }
  }

  const SVG_IMG_CACHE_MAX = 32;
  const svgImageCache = new Map();

  function probeSvgImageClean(img) {
    try {
      const probe = document.createElement("canvas");
      probe.width = 2;
      probe.height = 2;
      const pCtx = probe.getContext?.("2d");
      if (!pCtx || typeof pCtx.drawImage !== "function") return true;
      pCtx.drawImage(img, 0, 0, 2, 2);
      if (typeof probe.toDataURL === "function") {
        probe.toDataURL("image/png");
      } else if (typeof pCtx.getImageData === "function") {
        pCtx.getImageData(0, 0, 1, 1);
      }
      return true;
    } catch {
      return false;
    }
  }

  function loadSafeSvgImage(dataUrl, timeoutMs = 2500) {
    const cached = svgImageCache.get(dataUrl);
    if (cached) return Promise.resolve(cached);
    if (typeof Image !== "function") return Promise.resolve(null);
    return new Promise((resolve) => {
      let settled = false;
      const img = new Image();
      const finish = (val) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        img.onload = null;
        img.onerror = null;
        resolve(val);
      };
      const timer = setTimeout(() => finish(null), timeoutMs);
      img.onload = () => {
        const nw = Number(img.naturalWidth ?? img.width ?? 0);
        const nh = Number(img.naturalHeight ?? img.height ?? 0);
        if (nw <= 0 || nh <= 0 || !probeSvgImageClean(img)) {
          finish(null);
          return;
        }
        if (svgImageCache.size >= SVG_IMG_CACHE_MAX) {
          const oldest = svgImageCache.keys().next().value;
          if (oldest !== undefined) svgImageCache.delete(oldest);
        }
        svgImageCache.set(dataUrl, img);
        finish(img);
      };
      img.onerror = () => finish(null);
      try {
        img.src = dataUrl;
      } catch {
        finish(null);
      }
    });
  }

  function drawSvgFallbackCanvas(ctx, x, y, w, h, title, pal) {
    ctx.save();
    ctx.fillStyle = pal.bg2;
    ctx.fillRect(x, y, w, h);
    frameRect(ctx, x, y, w, h, 1, pal.line2);

    const cx = x + w / 2;
    const cy = y + h / 2;
    ctx.strokeStyle = pal.fg3;
    ctx.lineWidth = 1.4;
    frameRect(ctx, cx - 14, cy - 20, 28, 20, 1.2, pal.fg3);
    ctx.beginPath();
    ctx.moveTo(cx - 9, cy - 5);
    ctx.lineTo(cx - 3, cy - 11);
    ctx.lineTo(cx + 2, cy - 7);
    ctx.lineTo(cx + 9, cy - 15);
    ctx.stroke();

    ctx.fillStyle = pal.fg2;
    ctx.font = `500 11.5px ${pal.bodyFont}`;
    ctx.textAlign = "center";
    ctx.textBaseline = "alphabetic";
    const lbl = title ? `${tr("rv.svgChart", "SVG 图表")} · ${title}` : tr("rv.svgChart", "SVG 图表");
    const clipped = lbl.length > 42 ? lbl.slice(0, 42) + "…" : lbl;
    ctx.fillText(clipped, cx, cy + 16);
    ctx.restore();
  }

  function layoutAiBlocksCanvas(mCtx, blocks, startY, availW, indentX, model, pal) {
    const ops = [];
    let y = startY;
    const bodyFs = 14;
    const bodyLh = 24;

    for (let bi = 0; bi < blocks.length; bi++) {
      const b = blocks[bi];
      const nextType = blocks[bi + 1]?.type;

      if (b.type === "hr") {
        ops.push({ kind: "hr", xOff: indentX, availW, y: y + 8 });
        y += 18;
      } else if (b.type === "heading") {
        if (bi > 0) y += (b.level === 1 ? 16 : (b.level === 2 ? 14 : 12));
        const fs = b.level === 1 ? 21 : (b.level === 2 ? 18.5 : (b.level === 3 ? 16.5 : 15));
        const lh = Math.round(fs * 1.38);
        const lines = layoutInlineLines(mCtx, b.text, availW, fs, pal, model.sanitize, 700);
        const h = lines.length * lh;
        ops.push({ kind: "heading", rid: b.rid, level: b.level, xOff: indentX, availW, y, fs, lh, h, lines });
        y += h + 11;
      } else if (b.type === "paragraph") {
        const lines = layoutInlineLines(mCtx, b.text, availW, bodyFs, pal, model.sanitize, 400);
        const h = lines.length * bodyLh;
        ops.push({ kind: "paragraph", rid: b.rid, xOff: indentX, availW, y, fs: bodyFs, lh: bodyLh, h, lines });
        y += h + (nextType === "metrics" ? 12 : 15);
      } else if (b.type === "quote") {
        const qFs = 13.5;
        const qLh = 22;
        const lines = layoutInlineLines(mCtx, b.text, Math.max(40, availW - 28), qFs, pal, model.sanitize, 400);
        const h = lines.length * qLh + 18;
        ops.push({ kind: "quote", rid: b.rid, xOff: indentX, availW, y, fs: qFs, lh: qLh, h, lines });
        y += h + 16;
      } else if (b.type === "callout") {
        const headLh = 17;
        const lh = 20;
        const headTxt = b.extra ? `${calloutLabel(b.kind)} · ${plainInlineText(b.extra, model.sanitize)}` : calloutLabel(b.kind);
        const headLines = layoutInlineLines(mCtx, headTxt, Math.max(40, availW - 28), 11.5, pal, false, 650);
        const headH = Math.max(headLh, headLines.length * headLh);
        const lines = b.text ? layoutInlineLines(mCtx, b.text, Math.max(40, availW - 28), 13, pal, model.sanitize, 400) : [];
        const h = 10 + headH + (lines.length ? 4 + lines.length * lh + 10 : 10);
        ops.push({ kind: "callout", rid: b.rid, xOff: indentX, availW, y, calloutKind: b.kind, headTxt, headLines, headLh, headH, lh, h, lines });
        y += h + 16;
      } else if (b.type === "details") {
        const sumText = b.summary || tr("common.expandDetails", "展开详情");
        const headLh = 20;
        const headLines = layoutInlineLines(mCtx, sumText, Math.max(40, availW - 20), 13.5, pal, model.sanitize, 650);
        const headH = Math.max(20, headLines.length * headLh);
        const bodyTop = y + headH + 8;
        const hasChildren = Array.isArray(b.blocks) && b.blocks.length > 0;
        let childOps = [];
        let bodyH = 0;
        if (hasChildren) {
          const childLayout = layoutAiBlocksCanvas(mCtx, b.blocks, bodyTop + 2, Math.max(80, availW - 18), indentX + 18, model, pal);
          childOps = childLayout.ops;
          bodyH = Math.max(12, childLayout.endY - bodyTop - 10);
        }
        const totalH = headH + (hasChildren ? bodyH + 10 : 4);
        ops.push({
          kind: "details",
          rid: b.rid,
          xOff: indentX,
          availW,
          y,
          headLh,
          headH,
          headLines,
          bodyY: bodyTop,
          bodyH,
          children: childOps,
          h: totalH,
        });
        y += totalH + 14;
      } else if (b.type === "svg") {
        const prep = sanitizeAndThemeSvg(b.raw, pal, model.sanitize);
        const pad = 12;
        const maxDrawW = Math.max(80, availW - pad * 2);
        let drawW = Math.min(maxDrawW, 360);
        let drawH = 88;
        if (prep) {
          const ratio = Math.min(1, maxDrawW / prep.vbW, 420 / prep.vbH);
          drawW = Math.max(48, Math.round(prep.vbW * ratio));
          drawH = Math.max(48, Math.round(prep.vbH * ratio));
        }
        const boxH = drawH + pad * 2;
        ops.push({
          kind: "svg",
          rid: b.rid,
          xOff: indentX,
          availW,
          y,
          pad,
          drawW,
          drawH,
          h: boxH,
          prepared: prep,
          title: prep?.title || "",
        });
        y += boxH + 18;
      } else if (b.type === "image" || b.type === "attach") {
        const label = b.type === "image"
          ? b.names.map((nm) => tr("share.imageChip", "图片 · {name}", { name: model.sanitize ? "•••" : nm })).join(" · ")
          : tr("share.attachChip", "附件 · {n} 个文件", { n: b.count });
        ops.push({ kind: "chip", rid: b.rid, xOff: indentX, availW, y, label, h: 28 });
        y += 38;
      } else if (b.type === "metrics") {
        const mOp = layoutMetricsBlockCanvas(mCtx, b, availW, indentX, y, model, pal);
        ops.push(mOp);
        y += mOp.h + 20;
      } else if (b.type === "steps") {
        const stepLayouts = b.items.map((st) => {
          const titleTokens = tokenizeInline(st.title, model.sanitize, { bold: true, italic: false, strike: false, link: false });
          const stepTokens = st.note
            ? [...titleTokens, { kind: "text", text: "：" }, ...tokenizeInline(st.note, model.sanitize)]
            : titleTokens;
          const lines = layoutInlineTokens(mCtx, stepTokens, Math.max(40, availW - 26), 13.5, pal, 400);
          const bh = Math.max(22, lines.length * 21);
          return { rid: st.rid, status: st.status, lines, h: bh };
        });
        let totalH = 0;
        for (let si = 0; si < stepLayouts.length; si++) {
          totalH += stepLayouts[si].h + (si < stepLayouts.length - 1 ? 10 : 0);
        }
        ops.push({ kind: "steps", xOff: indentX, availW, y, steps: stepLayouts, h: totalH });
        y += totalH + 16;
      } else if (b.type === "list") {
        const textIndent = b.ordered ? 24 : 18;
        const listItems = b.items.map((it) => {
          const lines = layoutInlineLines(mCtx, it.text, Math.max(40, availW - textIndent), bodyFs, pal, model.sanitize, 400);
          const ih = Math.max(bodyLh, lines.length * bodyLh);
          return { rid: it.rid, marker: it.marker, lines, h: ih };
        });
        let totalH = 0;
        for (let li = 0; li < listItems.length; li++) {
          totalH += listItems[li].h + (li < listItems.length - 1 ? 7 : 0);
        }
        ops.push({ kind: "list", ordered: !!b.ordered, textIndent, xOff: indentX, availW, y, fs: bodyFs, lh: bodyLh, items: listItems, h: totalH });
        y += totalH + 18;
      } else if (b.type === "code") {
        const codeFont = `400 11.5px ${pal.monoFont}`;
        const codeMaxW = Math.max(60, availW - 46);
        const wrappedLines = b.lines.map((ln, idx) => {
          const segs = splitSensitiveSegments(ln.text, model.sanitize);
          const safeRaw = segs.map((sg) => (sg.kind === "masked" ? "[•••]" : sg.text)).join("");
          const sub = wrapPlainLines(mCtx, safeRaw, codeMaxW, codeFont);
          return { rid: ln.rid, lnNum: idx + 1, subLines: sub, h: Math.max(19, sub.length * 18) };
        });
        let bodyH = 10;
        for (const wl of wrappedLines) bodyH += wl.h + 2;
        if (b.omittedLines > 0) bodyH += 20;
        const boxH = 28 + bodyH + 8;
        ops.push({
          kind: "code",
          rid: b.rid,
          xOff: indentX,
          availW,
          y,
          lang: model.sanitize && isSensitiveInlineCode(b.lang) ? "code · •••" : b.lang,
          lines: wrappedLines,
          omittedLines: b.omittedLines,
          h: boxH,
        });
        y += boxH + 18;
      } else if (b.type === "table") {
        const fs = 12;
        const colWidths = computeTableColWidths(mCtx, b.headers, b.rows, availW, pal, model.sanitize);
        const aligns = Array.isArray(b.aligns) ? b.aligns : b.headers.map(() => "left");
        const headLineH = 18;
        const bodyLineH = 19;
        const headWrapped = b.headers.map((h, ci) => (
          layoutInlineLines(mCtx, h || "", Math.max(24, colWidths[ci] - 18), fs, pal, model.sanitize, 650)
        ));
        const maxHeadLines = Math.max(1, ...headWrapped.map((c) => c.length));
        const headH = Math.max(34, maxHeadLines * headLineH + 14);
        const bodyRows = b.rows.map((row) => {
          const cellWrapped = b.headers.map((_, ci) => (
            layoutInlineLines(mCtx, row.cells[ci] || "", Math.max(24, colWidths[ci] - 18), fs, pal, model.sanitize, 400)
          ));
          const maxLines = Math.max(1, ...cellWrapped.map((c) => c.length));
          return { rid: row.rid, cells: cellWrapped, h: Math.max(35, maxLines * bodyLineH + 15) };
        });
        let totalH = headH;
        for (const r of bodyRows) totalH += r.h;
        ops.push({
          kind: "table",
          rid: b.rid,
          xOff: indentX,
          availW,
          y,
          fs,
          headers: headWrapped,
          colWidths,
          aligns,
          headLineH,
          bodyLineH,
          headH,
          rows: bodyRows,
          h: totalH,
        });
        y += totalH + 20;
      }
    }
    return { ops, endY: y };
  }

  function layoutCardCanvas(mCtx, model, pal) {
    const cardW = BROADSHEET_W;
    const padX = BROADSHEET_PAD_X;
    const innerW = BROADSHEET_INNER_W;
    const outerPad = 0;
    const shortMode = model.shortMode !== undefined ? !!model.shortMode : isShortExcerptModel(model);
    const hasUser = model.hasUser !== undefined ? !!model.hasUser : model.messages.some((m) => m.role === "user");
    const ops = [];
    let y = 30;

    if (model.showEyebrow) {
      ops.push({ kind: "masthead", y });
      y += shortMode ? 36 : 48;
    }

    if (shortMode) {
      const m = model.messages[0];
      const fs = 20.5;
      const lh = 36;
      const quoteMeasure = Math.round(innerW * 0.84);
      const laidBlocks = [];
      let quoteTextH = 0;
      for (let bi = 0; bi < m.blocks.length; bi++) {
        const b = m.blocks[bi];
        const lines = layoutInlineLines(mCtx, b.text, quoteMeasure, fs, pal, model.sanitize, 500);
        const h = Math.max(lh, lines.length * lh);
        laidBlocks.push({ rid: b.rid, lines, h, offsetY: quoteTextH });
        quoteTextH += h + (bi < m.blocks.length - 1 ? 16 : 0);
      }
      const topBreath = model.showEyebrow ? 72 : 52;
      const botBreath = model.showStamp ? 78 : 56;
      const accentRuleH = 24;
      const bylineH = 34;
      ops.push({
        kind: "pullquote",
        y: y + topBreath,
        blocks: laidBlocks,
        fs,
        lh,
        quoteTextH,
        accentRuleH,
        bylineH,
        measure: quoteMeasure,
      });
      y += topBreath + accentRuleH + quoteTextH + bylineH + botBreath;
    } else {
      let prevRole = "";
      for (let mi = 0; mi < model.messages.length; mi++) {
        const m = model.messages[mi];
        if (mi > 0 && prevRole === "calico" && m.role === "user") {
          ops.push({ kind: "turn-sep", y: y + 2 });
          y += 22;
        }

        if (m.role === "user") {
          const badgeColW = EDITORIAL_Q_BADGE_COL;
          const textW = innerW - badgeColW - EDITORIAL_Q_RIGHT_BREATH;
          const fs = 14;
          const lh = EDITORIAL_Q_LINE_H;
          const laidBlocks = [];
          let totalTextH = 0;
          for (let bi = 0; bi < m.blocks.length; bi++) {
            const b = m.blocks[bi];
            const txt = b.type === "attach" ? formatUserAttachLabel(b) : b.text;
            const lines = layoutInlineLines(mCtx, txt, textW, fs, pal, model.sanitize, 450);
            const h = Math.max(lh, lines.length * lh);
            laidBlocks.push({ rid: b.rid, lines, h, offsetY: totalTextH });
            totalTextH += h + (bi < m.blocks.length - 1 ? EDITORIAL_Q_BLOCK_GAP : 0);
          }
          const contentH = Math.max(24, totalTextH);
          const blockH = contentH + 14;
          ops.push({
            kind: "editorial-q",
            y,
            badgeColW,
            textW,
            fs,
            lh,
            blocks: laidBlocks,
            contentH,
            h: blockH,
          });
          y += blockH + 22;
        } else {
          if (prevRole !== "calico") {
            const bylineTag = model.isSelectionExcerpt
              ? tr("share.selBadge", "精选摘录")
              : (hasUser ? tr("share.aTag", "答") : "");
            ops.push({ kind: "broadsheet-byline", y, showAnswerTag: hasUser, bylineTag });
            y += 34;
          }
          const laid = layoutAiBlocksCanvas(mCtx, m.blocks, y, innerW, 0, model, pal);
          for (const subOp of laid.ops) ops.push(subOp);
          y = laid.endY + 4;
        }
        prevRole = m.role;
      }
      y += 6;
    }

    if (model.showStamp) {
      ops.push({ kind: "colophon", y });
      y += 74;
    }

    const cardH = y + 32;
    const totalW = cardW;
    const totalH = cardH;
    let scale = 2;
    if (totalW * totalH * scale * scale > SAFARI_MAX_CANVAS_AREA) {
      scale = Math.max(1, Math.floor(Math.sqrt(SAFARI_MAX_CANVAS_AREA / (totalW * totalH)) * 4) / 4);
    }
    return { cardW, cardH, padX, innerW, outerPad, totalW, totalH, scale, shortMode, ops };
  }

  function renderShareCanvas(model, palOverride = null) {
    if (!model) return null;
    const pal = palOverride || resolvePalette();
    const scratch = document.createElement("canvas");
    const mCtx = scratch.getContext("2d");
    const layout = layoutCardCanvas(mCtx, model, pal);

    const cv = document.createElement("canvas");
    cv.width = Math.round(layout.totalW * layout.scale);
    cv.height = Math.round(layout.totalH * layout.scale);
    const ctx = cv.getContext("2d");
    ctx.scale(layout.scale, layout.scale);

    const { padX, innerW, totalW, totalH, ops } = layout;
    const baseX = padX;

    // Full-bleed archival paper / dark-ink broadsheet surface (zero outer gray stage, zero rounded floating card)
    ctx.fillStyle = pal.cardBg;
    ctx.fillRect(0, 0, totalW, totalH);

    const redacted = model.redactedIds;
    const pendingSvgTasks = [];
    let markTask = null;
    const drawMark = (x, y, size) => {
      const paint = (img) => {
        ctx.save();
        if (img) {
          ctx.imageSmoothingQuality = "high";
          ctx.drawImage(img, x, y, size, size);
        } else {
          ctx.font = `700 ${Math.round(size * 0.62)}px ${pal.bodyFont}`;
          ctx.fillStyle = pal.fg;
          ctx.textAlign = "center";
          ctx.textBaseline = "middle";
          ctx.fillText("C", x + size / 2, y + size / 2);
        }
        ctx.restore();
      };
      const cached = svgImageCache.get(CALICO_MARK_SRC);
      if (cached || typeof Image !== "function") return paint(cached || null);
      markTask ||= loadSafeSvgImage(CALICO_MARK_SRC);
      pendingSvgTasks.push(markTask.then(paint));
    };
    const ruleStrong = pal.ruleStrong || pal.fg;
    const ruleMid = pal.ruleMid || pal.fg3;
    const tableHeadBg = pal.tableHead || pal.bg2;

    const clipToWidth = (str, maxW) => {
      if (measureTextWidth(ctx, str) <= maxW) return str;
      const chars = Array.from(str);
      let acc = "";
      for (const ch of chars) {
        if (measureTextWidth(ctx, acc + ch + "…") > maxW) break;
        acc += ch;
      }
      return (acc || chars[0] || "") + "…";
    };

    const paintOps = (opList) => {
      for (const op of opList) {
        const oy = op.y;
        const x0 = baseX + (op.xOff || 0);
        const blockW = op.availW || innerW;

        if (op.kind === "masthead") {
          const textBaseY = oy + 14;
          ctx.textBaseline = "alphabetic";
          ctx.font = `400 10.5px ${pal.monoFont}`;
          ctx.fillStyle = pal.fg3;
          ctx.textAlign = "right";
          const metaStr = String(model.eyebrowMeta || "");
          const metaW = metaStr ? measureTextWidth(ctx, metaStr) : 0;
          if (metaStr) ctx.fillText(metaStr, x0 + innerW, textBaseY);
          ctx.textAlign = "left";

          ctx.font = `700 13px ${pal.monoFont}`;
          ctx.fillStyle = pal.accent;
          ctx.fillText("#", x0, textBaseY);

          const maxTopicW = Math.max(80, innerW - 14 - metaW - (metaW ? 18 : 0));
          if (redacted.has("topic")) {
            drawRedactedBlockCanvas(ctx, x0 + 14, oy + 1, Math.min(210, maxTopicW), 18, pal, 0);
          } else {
            ctx.font = `600 13px ${pal.bodyFont}`;
            ctx.fillStyle = pal.fg;
            const topicTokens = tokenizeInline(model.topic, model.sanitize);
            const safeTopic = topicTokens.map((t) => (t.kind === "masked" ? "[•••]" : t.text)).join("");
            ctx.fillText(clipToWidth(safeTopic, maxTopicW), x0 + 14, textBaseY);
          }

          // Classic Swiss double hairline rule (1.5px strong ink + 2.5px gap + 0.5px fine ink)
          hRule(ctx, x0, oy + 26, innerW, 1.5, ruleStrong);
          hRule(ctx, x0, oy + 30, innerW, 0.5, ruleMid);
        } else if (op.kind === "pullquote") {
          // Single-point vermilion editorial micro-rule (28px × 2px)
          hRule(ctx, x0, oy, 28, 2, pal.accent);

          const textStartTop = oy + op.accentRuleH;
          for (const blk of op.blocks) {
            const by = textStartTop + blk.offsetY;
            if (redacted.has(blk.rid)) {
              drawRedactedBlockCanvas(ctx, x0, by, op.measure, blk.h, pal, 0);
            } else {
              paintInlineLines(ctx, blk.lines, x0, by + 18, op.lh, op.fs, pal.fg, pal, false, 500);
            }
          }

          // Quiet editorial attribution beneath quote
          const attrY = textStartTop + op.quoteTextH + 24;
          hRule(ctx, x0, attrY - 4.5, 14, 1, pal.fg3);
          ctx.textAlign = "left";
          ctx.textBaseline = "alphabetic";
          ctx.font = `600 12px ${pal.bodyFont}`;
          ctx.fillStyle = pal.fg2;
          ctx.fillText(model.assistantName, x0 + 21, attrY);
          if (model.isSelectionExcerpt) {
            const nameW = measureTextWidth(ctx, model.assistantName);
            ctx.font = `400 11px ${pal.monoFont}`;
            ctx.fillStyle = pal.fg3;
            ctx.fillText("·", x0 + 21 + nameW + 7, attrY - 0.5);
            ctx.font = `500 11px ${pal.bodyFont}`;
            ctx.fillText(tr("share.selBadge", "精选摘录"), x0 + 21 + nameW + 17, attrY - 0.5);
          }
        } else if (op.kind === "turn-sep") {
          hRule(ctx, x0, oy, innerW, 1, pal.line2);
        } else if (op.kind === "editorial-q") {
          // Sharp 1px vermilion-bordered square "问 / Q" editorial seal (0px radius!)
          const boxSz = 20;
          frameRect(ctx, x0, oy, boxSz, boxSz, 1, pal.accent);
          ctx.textAlign = "center";
          ctx.textBaseline = "middle";
          ctx.font = `650 11px ${pal.bodyFont}`;
          ctx.fillStyle = pal.accent;
          ctx.fillText(tr("share.qSeal", "问"), x0 + boxSz / 2, oy + boxSz / 2 + 0.5);
          ctx.textAlign = "left";
          ctx.textBaseline = "alphabetic";

          const tx = x0 + op.badgeColW;
          for (const blk of op.blocks) {
            const by = oy + blk.offsetY;
            if (redacted.has(blk.rid)) {
              drawRedactedBlockCanvas(ctx, tx, by, op.textW, blk.h, pal, 0);
            } else {
              paintInlineLines(ctx, blk.lines, tx, by + 15, op.lh, op.fs, pal.fg2, pal, false, 450);
            }
          }

          // Razor-sharp 1px horizontal divider separating question from reply
          hRule(ctx, x0, oy + op.h, innerW, 1, pal.line);
        } else if (op.kind === "broadsheet-byline") {
          const sz = 22;
          frameRect(ctx, x0, oy, sz, sz, 1, pal.line2);
          drawMark(x0 + 2.5, oy + 2.5, 17);

          const textBaseY = oy + 16;
          ctx.textAlign = "left";
          ctx.textBaseline = "alphabetic";
          ctx.font = `700 13px ${pal.bodyFont}`;
          ctx.fillStyle = pal.fg;
          ctx.fillText(model.assistantName, x0 + sz + 10, textBaseY);

          const bylineTag = op.bylineTag !== undefined ? op.bylineTag : (op.showAnswerTag ? tr("share.aTag", "答") : "");
          if (bylineTag) {
            const nameW = measureTextWidth(ctx, model.assistantName);
            ctx.font = `400 11px ${pal.monoFont}`;
            ctx.fillStyle = pal.fg3;
            ctx.fillText("·", x0 + sz + 10 + nameW + 7, textBaseY - 0.5);
            ctx.font = `500 11px ${pal.bodyFont}`;
            ctx.fillText(bylineTag, x0 + sz + 10 + nameW + 17, textBaseY - 0.5);
          }
        } else if (op.kind === "hr") {
          hRule(ctx, x0, oy, blockW, 1, pal.line);
        } else if (op.kind === "heading") {
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy, blockW, op.h, pal, 0);
          } else {
            paintInlineLines(ctx, op.lines, x0, oy + Math.round(op.fs * 0.92), op.lh, op.fs, pal.fg, pal, false, 700);
          }
        } else if (op.kind === "paragraph") {
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy, blockW, op.h, pal, 0);
          } else {
            paintInlineLines(ctx, op.lines, x0, oy + 15, op.lh, op.fs || 14, pal.fg, pal, false, 400);
          }
        } else if (op.kind === "quote") {
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy, blockW, op.h, pal, 0);
          } else {
            ctx.fillStyle = pal.bg2;
            ctx.fillRect(x0, oy, blockW, op.h);
            vRule(ctx, x0, oy, op.h, 2.5, ruleMid);
            hRule(ctx, x0, oy, blockW, 0.5, pal.line);
            hRule(ctx, x0, oy + op.h - 0.5, blockW, 0.5, pal.line);
            paintInlineLines(ctx, op.lines, x0 + 14, oy + 22, op.lh, op.fs || 13.5, pal.fg2, pal, false, 400, {
              codeBg: pal.isDark ? pal.codePillBg : pal.cardBg,
            });
          }
        } else if (op.kind === "callout") {
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy, blockW, op.h, pal, 0);
          } else {
            const ck = String(op.calloutKind || "NOTE").toUpperCase();
            const barColor = ck === "CAUTION" ? pal.danger
              : (ck === "TIP" ? pal.ok
                : (ck === "WARNING" ? pal.attn : pal.fg2));
            // Flat sharp broadsheet note strip (0px corners, amber WARNING restored)
            ctx.fillStyle = pal.bg2;
            ctx.fillRect(x0, oy, blockW, op.h);
            vRule(ctx, x0, oy, op.h, 2.5, barColor);
            hRule(ctx, x0, oy, blockW, 0.5, pal.line);
            hRule(ctx, x0, oy + op.h - 0.5, blockW, 0.5, pal.line);

            const calloutCodeBg = pal.isDark ? pal.codePillBg : pal.cardBg;
            paintInlineLines(ctx, op.headLines, x0 + 14, oy + 20, op.headLh, 11.5, barColor, pal, false, 650, {
              codeBg: calloutCodeBg,
            });
            if (op.lines.length) {
              paintInlineLines(ctx, op.lines, x0 + 14, oy + 10 + op.headH + 15, op.lh, 13, pal.fg2, pal, false, 400, {
                codeBg: calloutCodeBg,
              });
            }
          }
        } else if (op.kind === "details") {
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy, blockW, op.h, pal, 0);
          } else {
            ctx.save();
            ctx.strokeStyle = pal.fg2;
            ctx.lineWidth = 1.6;
            ctx.lineCap = "round";
            ctx.lineJoin = "round";
            ctx.beginPath();
            ctx.moveTo(x0 + 2.5, oy + 8);
            ctx.lineTo(x0 + 6, oy + 11.5);
            ctx.lineTo(x0 + 9.5, oy + 8);
            ctx.stroke();
            ctx.restore();

            paintInlineLines(ctx, op.headLines, x0 + 18, oy + 14, op.headLh, 13.5, pal.fg, pal, false, 650);

            if (op.children && op.children.length) {
              vRule(ctx, x0 + 5.5, op.bodyY, Math.max(10, op.bodyH), 1, pal.line2);
              paintOps(op.children);
            }
          }
        } else if (op.kind === "svg") {
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy, blockW, op.h, pal, 0);
          } else if (!op.prepared) {
            drawSvgFallbackCanvas(ctx, x0, oy, blockW, op.h, op.title, pal);
          } else {
            const bgColor = op.prepared.lightCanvas ? "#f4f4f2" : pal.cardBg;
            ctx.fillStyle = bgColor;
            ctx.fillRect(x0, oy, blockW, op.h);
            frameRect(ctx, x0, oy, blockW, op.h, 1, pal.line2);

            const dx = x0 + Math.round((blockW - op.drawW) / 2);
            const dy = oy + op.pad;
            const dataUrl = svgToDataUrl(op.prepared.toCanvasXml(op.drawW, op.drawH, layout.scale));
            const cachedImg = svgImageCache.get(dataUrl);
            if (cachedImg && typeof ctx.drawImage === "function") {
              try {
                ctx.drawImage(cachedImg, dx, dy, op.drawW, op.drawH);
              } catch {
                drawSvgFallbackCanvas(ctx, x0, oy, blockW, op.h, op.title, pal);
              }
            } else if (typeof Image === "function" && typeof ctx.drawImage === "function") {
              pendingSvgTasks.push(
                loadSafeSvgImage(dataUrl).then((img) => {
                  if (!img) {
                    drawSvgFallbackCanvas(ctx, x0, oy, blockW, op.h, op.title, pal);
                    return;
                  }
                  try {
                    ctx.drawImage(img, dx, dy, op.drawW, op.drawH);
                  } catch {
                    drawSvgFallbackCanvas(ctx, x0, oy, blockW, op.h, op.title, pal);
                  }
                })
              );
            } else {
              drawSvgFallbackCanvas(ctx, x0, oy, blockW, op.h, op.title, pal);
            }
          }
        } else if (op.kind === "chip") {
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy, Math.min(200, blockW), op.h, pal, 0);
          } else {
            ctx.font = `400 12px ${pal.bodyFont}`;
            const cw = Math.min(blockW, measureTextWidth(ctx, op.label) + 22);
            ctx.fillStyle = pal.bg2;
            ctx.fillRect(x0, oy, cw, op.h);
            frameRect(ctx, x0, oy, cw, op.h, 1, pal.line2);
            ctx.fillStyle = pal.fg2;
            ctx.textAlign = "left";
            ctx.textBaseline = "alphabetic";
            ctx.fillText(op.label, x0 + 11, oy + 18);
          }
        } else if (op.kind === "metrics") {
          // Broadsheet data strip: strong 1.5px top rule, 1px fine bottom rule, razor 1px vertical guides
          hRule(ctx, x0, oy, blockW, 1.5, ruleStrong);
          if (redacted.has(op.rid)) {
            drawRedactedBlockCanvas(ctx, x0, oy + 10, blockW, Math.max(24, op.h - 18), pal, 0);
          } else {
            const colW = blockW / op.cols;
            ctx.textAlign = "left";
            ctx.textBaseline = "alphabetic";
            for (const row of op.rows) {
              const ry = oy + row.offsetY;
              for (const cell of row.cells) {
                const cx = x0 + cell.xOff;
                if (cell.col > 0) {
                  vRule(ctx, x0 + cell.col * colW, ry + row.dividerTop, Math.max(12, row.dividerBottom - row.dividerTop), 1, pal.line);
                }
                ctx.font = `500 ${METRIC_LABEL_FS}px ${pal.bodyFont}`;
                ctx.fillStyle = pal.fg3;
                for (let li = 0; li < cell.labelLines.length; li++) {
                  ctx.fillText(cell.labelLines[li], cx, ry + cell.labelY + li * METRIC_LABEL_LH);
                }
                ctx.font = `700 ${cell.valueSize}px ${pal.bodyFont}`;
                ctx.fillStyle = pal.fg;
                for (let vi = 0; vi < cell.valueLines.length; vi++) {
                  ctx.fillText(cell.valueLines[vi], cx, ry + cell.valueY + vi * cell.valueLineH);
                }
                if (cell.deltaLines.length > 0) {
                  ctx.font = `500 ${METRIC_DELTA_FS}px ${pal.bodyFont}`;
                  ctx.fillStyle = cell.tone === "pos" ? pal.ok : (cell.tone === "neg" ? pal.danger : pal.fg3);
                  for (let di = 0; di < cell.deltaLines.length; di++) {
                    ctx.fillText(cell.deltaLines[di], cx, ry + cell.deltaY + di * METRIC_DELTA_LH);
                  }
                }
              }
              if (row.sepY !== null) {
                hRule(ctx, x0, oy + row.sepY, blockW, 1, pal.line);
              }
            }
          }
          hRule(ctx, x0, oy + op.h, blockW, 1, pal.line2);
        } else if (op.kind === "steps") {
          let sy = oy;
          op.steps.forEach((sl, idx) => {
            if (idx < op.steps.length - 1) {
              vRule(ctx, x0 + 6.5, sy + 17, sl.h - 3, 1, pal.line2);
            }
            const sqX = x0 + 1;
            const sqY = sy + 4;
            if (sl.status === "done") {
              ctx.fillStyle = ruleStrong;
              ctx.fillRect(sqX, sqY, 12, 12);
              ctx.strokeStyle = pal.cardBg;
              ctx.lineWidth = 1.6;
              ctx.lineCap = "round";
              ctx.lineJoin = "round";
              ctx.beginPath();
              ctx.moveTo(sqX + 2.5, sqY + 6);
              ctx.lineTo(sqX + 5, sqY + 8.5);
              ctx.lineTo(sqX + 9.5, sqY + 3.5);
              ctx.stroke();
              ctx.lineWidth = 1;
            } else if (sl.status === "error") {
              ctx.fillStyle = pal.danger;
              ctx.fillRect(sqX, sqY, 12, 12);
              ctx.fillStyle = "#ffffff";
              ctx.font = `700 9.5px ${pal.bodyFont}`;
              ctx.textAlign = "center";
              ctx.textBaseline = "middle";
              ctx.fillText("!", sqX + 6, sqY + 6.5);
              ctx.textAlign = "left";
              ctx.textBaseline = "alphabetic";
            } else {
              ctx.fillStyle = pal.cardBg;
              ctx.fillRect(sqX, sqY, 12, 12);
              frameRect(ctx, sqX, sqY, 12, 12, 1, sl.status === "active" ? pal.accent : pal.line2);
              if (sl.status === "active") {
                ctx.fillStyle = pal.accent;
                ctx.fillRect(sqX + 3.5, sqY + 3.5, 5, 5);
              }
            }
            if (redacted.has(sl.rid)) {
              drawRedactedBlockCanvas(ctx, x0 + 24, sy, blockW - 24, sl.h, pal, 0);
            } else {
              paintInlineLines(ctx, sl.lines, x0 + 24, sy + 14.5, 21, 13.5, pal.fg2, pal, false, 400, { boldColor: pal.fg });
            }
            sy += sl.h + 10;
          });
        } else if (op.kind === "list") {
          let ly = oy;
          for (const it of op.items) {
            if (it.marker === "•") {
              // Sharp monochrome Swiss 3.5×3.5 square marker
              ctx.fillStyle = pal.fg3;
              ctx.fillRect(x0 + 2, ly + 8.5, 3.5, 3.5);
            } else if (it.marker === "☑" || it.marker === "☐") {
              const bx = x0 + 1;
              const by = ly + 5;
              if (it.marker === "☑") {
                ctx.fillStyle = ruleStrong;
                ctx.fillRect(bx, by, 10, 10);
                ctx.strokeStyle = pal.cardBg;
                ctx.lineWidth = 1.4;
                ctx.beginPath();
                ctx.moveTo(bx + 2, by + 5);
                ctx.lineTo(bx + 4.2, by + 7.2);
                ctx.lineTo(bx + 8, by + 2.8);
                ctx.stroke();
                ctx.lineWidth = 1;
              } else {
                frameRect(ctx, bx, by, 10, 10, 1, pal.line2);
              }
            } else {
              ctx.font = `500 12px ${pal.monoFont}`;
              ctx.fillStyle = pal.fg3;
              ctx.textAlign = "right";
              ctx.textBaseline = "alphabetic";
              ctx.fillText(it.marker, x0 + 16, ly + 15);
              ctx.textAlign = "left";
            }
            if (redacted.has(it.rid)) {
              drawRedactedBlockCanvas(ctx, x0 + op.textIndent, ly, blockW - op.textIndent, it.h, pal, 0);
            } else {
              paintInlineLines(ctx, it.lines, x0 + op.textIndent, ly + 15, op.lh || 24, op.fs || 14, pal.fg, pal, false, 400);
            }
            ly += it.h + 7;
          }
        } else if (op.kind === "code") {
          // Sharp Swiss technical code sheet (0px corners, lifted dark header surface)
          ctx.fillStyle = pal.codeBg;
          ctx.fillRect(x0, oy, blockW, op.h);
          ctx.fillStyle = pal.codeHead;
          ctx.fillRect(x0, oy, blockW, 28);
          frameRect(ctx, x0, oy, blockW, op.h, 1, pal.line2);
          hRule(ctx, x0, oy + 28, blockW, 1, pal.line2);

          ctx.textAlign = "left";
          ctx.textBaseline = "alphabetic";
          ctx.font = `500 10.5px ${pal.monoFont}`;
          ctx.fillStyle = pal.fg3;
          ctx.fillText(op.lang, x0 + 12, oy + 18);

          let cy = oy + 46;
          for (const wl of op.lines) {
            if (redacted.has(wl.rid)) {
              drawRedactedBlockCanvas(ctx, x0 + 10, cy - 12, blockW - 20, wl.h, pal, 0);
            } else {
              ctx.font = `400 11.5px ${pal.monoFont}`;
              ctx.fillStyle = pal.codeLn;
              ctx.textAlign = "right";
              ctx.fillText(String(wl.lnNum), x0 + 28, cy);
              ctx.textAlign = "left";
              ctx.fillStyle = pal.codeFg;
              wl.subLines.forEach((sub, si) => {
                ctx.fillText(sub, x0 + 38, cy + si * 18);
              });
            }
            cy += wl.h + 2;
          }
          if (op.omittedLines > 0) {
            ctx.font = `400 11px ${pal.monoFont}`;
            ctx.fillStyle = pal.fg3;
            ctx.fillText(tr("share.moreLines", "… 其余 {n} 行已省略", { n: op.omittedLines }), x0 + 12, cy + 2);
          }
        } else if (op.kind === "table") {
          // Pure Swiss horizontal-rule broadsheet table with clearly lifted header band
          const top = oy;
          ctx.fillStyle = tableHeadBg;
          ctx.fillRect(x0, top + 1.5, blockW, op.headH - 1.5);
          hRule(ctx, x0, top, blockW, 1.5, ruleStrong);

          let colX = x0;
          op.headers.forEach((hLines, ci) => {
            const cw = op.colWidths[ci];
            paintInlineLines(ctx, hLines, colX + 9, top + 22, op.headLineH, op.fs || 12, pal.fg2, pal, false, 650, {
              codeBg: pal.cardBg,
              align: op.aligns[ci],
              maxW: Math.max(24, cw - 18),
            });
            colX += cw;
          });

          hRule(ctx, x0, top + op.headH, blockW, 1, ruleStrong);

          let ry = top + op.headH;
          op.rows.forEach((row, ri) => {
            if (ri > 0) hRule(ctx, x0, ry, blockW, 1, pal.line);
            if (redacted.has(row.rid)) {
              drawRedactedBlockCanvas(ctx, x0 + 4, ry + 4, blockW - 8, row.h - 8, pal, 0);
            } else {
              let cx = x0;
              row.cells.forEach((cLines, ci) => {
                const cw = op.colWidths[ci];
                paintInlineLines(ctx, cLines, cx + 9, ry + 22, op.bodyLineH, op.fs || 12, pal.fg, pal, false, 400, {
                  align: op.aligns[ci],
                  maxW: Math.max(24, cw - 18),
                });
                cx += cw;
              });
            }
            ry += row.h;
          });

          hRule(ctx, x0, top + op.h - 1.5, blockW, 1.5, ruleStrong);
        } else if (op.kind === "colophon") {
          // Mirror double rule (0.5px fine + 2.5px gap + 1.5px strong ink)
          hRule(ctx, x0, oy, innerW, 0.5, ruleMid);
          hRule(ctx, x0, oy + 3.5, innerW, 1.5, ruleStrong);

          const qrSize = COLOPHON_QR_SIZE;
          const qrGap = 14;
          const qrX = x0 + innerW - qrSize;
          const qrY = oy + 19;
          const textRight = qrX - qrGap;
          const emblemSize = 30;
          const cy = qrY + Math.round((qrSize - emblemSize) / 2);

          // Sharp square-framed Calico mascot emblem (0px radius!)
          frameRect(ctx, x0, cy, emblemSize, emblemSize, 1, ruleStrong);
          drawMark(x0 + 4, cy + 4, 22);

          // Sharp square-framed 52px scannable QR code
          drawQrCanvas(ctx, qrX, qrY, qrSize, REPO_URL, pal, layout.scale);

          ctx.textBaseline = "alphabetic";
          ctx.textAlign = "right";
          ctx.font = `500 10px ${pal.monoFont}`;
          ctx.fillStyle = pal.fg2;
          const urlW = measureTextWidth(ctx, REPO_DISPLAY);
          ctx.fillText(REPO_DISPLAY, textRight, cy + 13);
          ctx.font = `400 10px ${pal.bodyFont}`;
          ctx.fillStyle = pal.fg3;
          const hintStr = tr("share.brandUrlHint", "扫码查看开源项目");
          const hintW = measureTextWidth(ctx, hintStr);
          ctx.fillText(hintStr, textRight, cy + 28);

          const leftX = x0 + emblemSize + 12;
          const maxLeftW = Math.max(120, textRight - Math.max(urlW, hintW) - 16 - leftX);
          const brandTitle = tr("share.brandTitle", "Calico · 你的个人 Super Agent");
          let titleFs = 12.5;
          ctx.font = `700 ${titleFs}px ${pal.bodyFont}`;
          while (titleFs > 10 && measureTextWidth(ctx, brandTitle) > maxLeftW) {
            titleFs -= 0.5;
            ctx.font = `700 ${titleFs}px ${pal.bodyFont}`;
          }
          ctx.textAlign = "left";
          ctx.fillStyle = pal.fg;
          ctx.fillText(brandTitle, leftX, cy + 13);
          ctx.font = `400 10.5px ${pal.bodyFont}`;
          ctx.fillStyle = pal.fg3;
          ctx.fillText(tr("share.brandSub", "开源 · 本地优先"), leftX, cy + 28);
        }
      }
    };

    paintOps(ops);

    const ready = pendingSvgTasks.length ? Promise.all(pendingSvgTasks).then(() => undefined) : null;
    return { canvas: cv, width: cv.width, height: cv.height, scale: layout.scale, ready };
  }

  function dataUrlToBlob(dataUrl) {
    const parts = String(dataUrl || "").split(",");
    if (parts.length < 2) return null;
    const bin = atob(parts[1]);
    const buf = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) buf[i] = bin.charCodeAt(i);
    return new Blob([buf], { type: "image/png" });
  }

  function canvasToPngBlob(cv) {
    return new Promise((resolve, reject) => {
      if (!cv) { reject(new Error("no canvas")); return; }
      if (typeof cv.toBlob === "function") {
        cv.toBlob((blob) => {
          if (blob) { resolve(blob); return; }
          try {
            const fb = typeof cv.toDataURL === "function" ? dataUrlToBlob(cv.toDataURL("image/png")) : null;
            if (fb) resolve(fb);
            else reject(new Error("empty png blob"));
          } catch (err) { reject(err); }
        }, "image/png");
      } else if (typeof cv.toDataURL === "function") {
        try {
          const fb = dataUrlToBlob(cv.toDataURL("image/png"));
          if (fb) resolve(fb);
          else reject(new Error("empty png data url"));
        } catch (err) { reject(err); }
      } else {
        reject(new Error("canvas export unsupported"));
      }
    });
  }

  /* ──────────────────────────────────────────────────────────────────────────
     7. Dialog Controller & Safari/Mobile Export Orchestration
     ────────────────────────────────────────────────────────────────────────── */
  const bridge = {
    getContext: null,
    toast: null,
  };

  const state = {
    bundle: null,
    contextMode: "with-q", // with-q | reply-only | multi
    selectionText: "",
    selectionActive: false,
    multiSelectedIds: new Set(),
    showEyebrow: true,
    hideUser: false,
    sanitize: false,
    showStamp: true,
    redactedIds: new Set(),
    pngMode: true,
    pngNotice: "",
    pngNoticeKind: "", // "" | "http" | "copy" | "ios"
    pngRenderSeq: 0,
    lastUrl: "",
    lastCanvasMeta: null,
    wired: false,
  };

  let copyFeedbackTimer = 0;

  function notify(msg, tone = "") {
    if (typeof bridge.toast === "function") bridge.toast(msg, tone);
  }

  function releaseLastUrl() {
    if (state.lastUrl && typeof URL !== "undefined" && typeof URL.revokeObjectURL === "function") {
      try { URL.revokeObjectURL(state.lastUrl); } catch {}
    }
    state.lastUrl = "";
  }

  function isNonSecureContext() {
    if (typeof window !== "undefined" && window.isSecureContext === false) return true;
    if (typeof window !== "undefined" && window.isSecureContext === true) return false;
    if (typeof location !== "undefined" && location.protocol === "http:") {
      const host = String(location.hostname || "").toLowerCase();
      if (host && host !== "localhost" && host !== "127.0.0.1" && host !== "[::1]") return true;
    }
    return false;
  }

  function resolvePngNotice(kind, explicitText = "") {
    if (kind === "http") {
      return tr("share.copyHttpFallback", "当前为 HTTP 链接，浏览器限制写入剪贴板，可右键预览图复制或点下载 PNG");
    }
    if (kind === "copy") {
      return tr("share.copyFallbackToast", "当前环境限制写入剪贴板，可右键预览图复制或点下载 PNG");
    }
    if (kind === "ios") {
      return tr("share.iosSaveHint", "已生成 2× 高清 PNG，可长按图片存储到相册或点击下载");
    }
    return explicitText || "";
  }

  function syncCopyBtnLabel(modal) {
    const btn = modal ? $("#sc-copy-btn", modal) : null;
    if (!btn) return;
    const lbl = $("#sc-copy-btn-label", btn) || btn.querySelector?.("span");
    if (lbl) lbl.textContent = tr("share.copyBtn", "复制图片");
  }

  // Copy success is announced once via the global ok toast; the button only
  // toggles its data-copied visual state and keeps the "复制图片" label.
  function clearCopyFeedback(modal = getModal()) {
    if (copyFeedbackTimer) {
      clearTimeout(copyFeedbackTimer);
      copyFeedbackTimer = 0;
    }
    const btn = modal ? $("#sc-copy-btn", modal) : null;
    if (btn) btn.removeAttribute("data-copied");
  }

  function flashCopySuccess(modal = getModal()) {
    clearCopyFeedback(modal);
    const btn = modal ? $("#sc-copy-btn", modal) : null;
    if (btn) btn.setAttribute("data-copied", "");
    copyFeedbackTimer = setTimeout(() => {
      copyFeedbackTimer = 0;
      clearCopyFeedback();
    }, 1800);
  }

  // Coat IDs keep their legacy wire values; filenames use the cat slugs.
  const COAT_FILE_SLUGS = { "border-calico": "calico", shiba: "ginger", husky: "silver-shaded" };

  function makeFilename() {
    const now = new Date();
    const pad = (n) => String(n).padStart(2, "0");
    const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}`;
    const app = getActiveAppearance();
    return `calico-share-${stamp}-${COAT_FILE_SLUGS[app.coat] || app.coat}-${app.theme}.png`;
  }

  function isIOSStandalone() {
    if (typeof navigator === "undefined") return false;
    const ua = String(navigator.userAgent || "");
    const ios = /iPad|iPhone|iPod/.test(ua) || (navigator.platform === "MacIntel" && Number(navigator.maxTouchPoints || 0) > 1);
    const standalone = !!navigator.standalone || (typeof matchMedia === "function" && !!matchMedia("(display-mode: standalone)")?.matches);
    return ios && standalone;
  }

  const SHARE_CARD_MODAL_HTML = `<dialog id="share-card-modal" class="sc-sheet" closedby="any" aria-labelledby="sc-modal-title">
  <header class="sc-head">
    <div class="sc-head-left">
      <h2 id="sc-modal-title" data-i18n="share.modalTitle">生成对话分享图</h2>
      <span class="sc-theme-pill" id="sc-theme-pill"></span>
    </div>
    <button type="button" class="icon-btn" id="sc-modal-close" autofocus data-i18n-aria="share.modalCloseAria" data-i18n-title="common.closeEsc" aria-label="关闭分享图弹窗" title="关闭 (Esc)">
      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>
    </button>
  </header>
  <div class="sc-body">
    <aside class="sc-controls" data-i18n-aria="share.modalTitle" aria-label="生成对话分享图">
      <div class="sc-group">
        <div class="sc-label"><span data-i18n="share.ctxLabel">上下文范围</span></div>
        <div class="sc-seg" role="group" data-i18n-aria="share.ctxLabel" aria-label="上下文范围">
          <button type="button" class="sc-seg-btn is-active" data-sc-ctx="with-q" aria-pressed="true" data-i18n="share.ctxWithQ">含提问</button>
          <button type="button" class="sc-seg-btn" data-sc-ctx="reply-only" aria-pressed="false" data-i18n="share.ctxReplyOnly">仅回复</button>
          <button type="button" class="sc-seg-btn" data-sc-ctx="multi" aria-pressed="false" data-i18n="share.ctxMulti">连选多条</button>
        </div>
        <div class="sc-sel-strip" id="sc-sel-strip" hidden>
          <span class="sc-sel-strip-txt" id="sc-sel-strip-txt"></span>
          <button type="button" class="sc-link-btn" id="sc-sel-scope-toggle"></button>
        </div>
        <div class="sc-multi-box" id="sc-multi-box" hidden>
          <p class="sc-multi-hint" id="sc-multi-hint"></p>
          <div class="sc-multi-list" id="sc-multi-list"></div>
        </div>
        <label class="sc-toggle">
          <span class="sc-toggle-txt">
            <span class="sc-toggle-title" data-i18n="share.optEyebrow">显示话题眉标</span>
            <span class="sc-toggle-sub" data-i18n="share.optEyebrowSub">便于阅读者快速了解上下文</span>
          </span>
          <span class="sc-switch">
            <input type="checkbox" id="sc-opt-eyebrow" checked>
            <span class="sc-switch-track"></span>
          </span>
        </label>
      </div>
      <div class="sc-group">
        <div class="sc-label"><span data-i18n="share.privacyLabel">隐私保护与打码</span></div>
        <label class="sc-toggle">
          <span class="sc-toggle-txt">
            <span class="sc-toggle-title" data-i18n="share.optHideUser">隐藏提问者与时间</span>
            <span class="sc-toggle-sub" data-i18n="share.optHideUserSub">匿名展示，隐去时间标识</span>
          </span>
          <span class="sc-switch">
            <input type="checkbox" id="sc-opt-hide-user">
            <span class="sc-switch-track"></span>
          </span>
        </label>
        <label class="sc-toggle">
          <span class="sc-toggle-txt">
            <span class="sc-toggle-title" data-i18n="share.optSanitize">自动脱敏路径与敏感词</span>
            <span class="sc-toggle-sub" data-i18n="share.optSanitizeSub">遮蔽本地路径、密钥、IP 与环境变量</span>
          </span>
          <span class="sc-switch">
            <input type="checkbox" id="sc-opt-sanitize">
            <span class="sc-switch-track"></span>
          </span>
        </label>
        <div class="sc-redact-bar">
          <span id="sc-redact-counter" data-i18n="share.redactIdle">点击卡片任意段落可局部打码</span>
          <button type="button" class="sc-link-btn" id="sc-redact-reset" disabled data-i18n="share.redactReset">重置</button>
        </div>
      </div>
      <div class="sc-group">
        <div class="sc-label"><span data-i18n="share.stampLabel">品牌底栏</span></div>
        <label class="sc-toggle">
          <span class="sc-toggle-txt">
            <span class="sc-toggle-title" data-i18n="share.optStamp">展示来源印章与二维码</span>
            <span class="sc-toggle-sub" data-i18n="share.optStampSub">极细分割线 · 开源仓入口</span>
          </span>
          <span class="sc-switch">
            <input type="checkbox" id="sc-opt-stamp" checked>
            <span class="sc-switch-track"></span>
          </span>
        </label>
      </div>
    </aside>
    <div class="sc-stage">
      <div class="sc-stage-bar">
        <span class="sc-stage-tip"><span class="sc-stage-dot" aria-hidden="true"></span><span id="sc-stage-tip-text" data-i18n="share.pngPreviewHint">右键可拷贝图片、长按可保存 · 纯前端本地绘制 2× PNG</span></span>
      </div>
      <div class="sc-png-view" id="sc-png-view">
        <p class="sc-png-notice" id="sc-png-notice" role="status" aria-live="polite" hidden></p>
        <img class="sc-png-img" id="sc-png-img" alt="Calico 对话分享图预览">
        <div class="sc-png-meta"><span id="sc-png-meta">—</span></div>
      </div>
      <article class="sc-card" id="sc-live-card" data-i18n-aria="share.modalTitle" aria-label="生成对话分享图" hidden></article>
    </div>
  </div>
  <footer class="sc-foot">
    <div class="sc-foot-left">
      <button type="button" class="btn ghost small" id="sc-preview-toggle" data-i18n="share.redactModeBtn">局部打码</button>
    </div>
    <div class="sc-foot-acts">
      <button type="button" class="btn small" id="sc-download-btn">
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>
        <span data-i18n="share.downloadBtn">下载 PNG</span>
      </button>
      <button type="button" class="btn primary small" id="sc-copy-btn">
        <svg class="ic-copy" viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>
        <svg class="ic-ok" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>
        <span id="sc-copy-btn-label" data-i18n="share.copyBtn">复制图片</span>
      </button>
    </div>
  </footer>
</dialog>`;

  function applyShareModalI18n(modal) {
    if (!modal) return;
    registerShareI18n();
    const I = typeof window !== "undefined" ? window.CalicoI18n : null;
    if (typeof I?.applyDOM === "function") {
      try { I.applyDOM(modal); return; } catch {}
    }
    $$("[data-i18n]", modal).forEach((el) => {
      const k = el.getAttribute?.("data-i18n");
      if (k) el.textContent = tr(k, el.textContent || "");
    });
    $$("[data-i18n-aria]", modal).forEach((el) => {
      const k = el.getAttribute?.("data-i18n-aria");
      if (k) el.setAttribute?.("aria-label", tr(k, el.getAttribute?.("aria-label") || ""));
    });
    $$("[data-i18n-title]", modal).forEach((el) => {
      const k = el.getAttribute?.("data-i18n-title");
      if (k) el.setAttribute?.("title", tr(k, el.getAttribute?.("title") || ""));
    });
  }

  function ensureModalMounted() {
    let modal = $("#share-card-modal");
    if (modal) return modal;
    if (typeof document === "undefined" || typeof document.createElement !== "function") return null;
    const host = document.body || document.documentElement;
    if (!host || typeof host.appendChild !== "function") return null;
    const wrap = document.createElement("div");
    wrap.innerHTML = SHARE_CARD_MODAL_HTML;
    modal = wrap.firstElementChild || (wrap.children && wrap.children[0]) || null;
    if (!modal) return null;
    host.appendChild(modal);
    applyShareModalI18n(modal);
    return modal;
  }

  function getModal() {
    return $("#share-card-modal");
  }

  function renderMultiChecklist(modal) {
    const box = $("#sc-multi-box", modal);
    const list = $("#sc-multi-list", modal);
    const hint = $("#sc-multi-hint", modal);
    if (!box || !list || !state.bundle) return;
    const show = state.contextMode === "multi";
    box.hidden = !show;
    if (!show) return;
    if (hint) hint.textContent = tr("share.multiHint", "勾选要收入分享图的相邻消息（最多 {max} 条）", { max: MAX_MULTI_SELECT });
    list.innerHTML = state.bundle.candidates.map((e) => {
      const id = entryIdOf(e);
      const checked = state.multiSelectedIds.has(id);
      const isUser = e.role === "user";
      const roleLbl = isUser ? tr("share.userSelf", "我") : state.bundle.assistantName;
      return `<label class="sc-multi-item${checked ? " is-selected" : ""}${isUser ? " is-user" : ""}">
        <input type="checkbox" data-sc-pick="${esc(id)}"${checked ? " checked" : ""}>
        <span class="sc-multi-role">${esc(roleLbl)}</span>
        <span class="sc-multi-snip">${esc(snippetOf(e))}</span>
      </label>`;
    }).join("");
  }

  function syncModalTexts(modal) {
    if (!modal) return;
    const app = getActiveAppearance();
    const themePill = $("#sc-theme-pill", modal);
    if (themePill) themePill.textContent = formatAppearanceBadge(app);

    const singleBtn = $('[data-sc-ctx="reply-only"]', modal);
    if (singleBtn && state.bundle) {
      if (state.selectionText && state.selectionActive) {
        singleBtn.textContent = tr("share.ctxExcerptOnly", "仅摘录");
      } else {
        singleBtn.textContent = state.bundle.target?.role === "user"
          ? tr("share.ctxMsgOnly", "仅此条")
          : tr("share.ctxReplyOnly", "仅回复");
      }
    }

    const selStrip = $("#sc-sel-strip", modal);
    if (selStrip) {
      const hasSel = !!state.selectionText;
      selStrip.hidden = !hasSel;
      if (hasSel) {
        const stripTxt = $("#sc-sel-strip-txt", selStrip);
        const stripBtn = $("#sc-sel-scope-toggle", selStrip);
        const inMulti = state.contextMode === "multi";
        if (stripTxt) {
          stripTxt.textContent = inMulti
            ? tr("share.selStripMulti", "多条模式展示完整消息")
            : (state.selectionActive
              ? tr("share.selStripActive", "当前仅分享所选摘录")
              : tr("share.selStripFull", "当前为完整消息"));
        }
        if (stripBtn) {
          stripBtn.textContent = (state.selectionActive && !inMulti)
            ? tr("share.selUseFull", "切回完整消息")
            : tr("share.selRestoreExcerpt", "恢复所选摘录");
        }
      }
    }

    const previewToggle = $("#sc-preview-toggle", modal);
    if (previewToggle) {
      previewToggle.textContent = state.pngMode
        ? tr("share.redactModeBtn", "局部打码")
        : tr("share.previewPng", "返回成图");
    }

    const n = state.redactedIds.size;
    const counter = $("#sc-redact-counter", modal);
    if (counter) {
      counter.textContent = n > 0
        ? tr("share.redactCount", "已手动局部打码 {n} 处（点击可恢复）", { n })
        : (state.pngMode
          ? tr("share.redactIdlePng", "点左下角「局部打码」可点选遮挡段落")
          : tr("share.redactIdle", "点击卡片任意段落可局部打码"));
    }
    const resetBtn = $("#sc-redact-reset", modal);
    if (resetBtn) resetBtn.disabled = n === 0;

    syncCopyBtnLabel(modal);

    const notice = $("#sc-png-notice", modal);
    if (notice) {
      const txt = resolvePngNotice(state.pngNoticeKind, state.pngNotice);
      state.pngNotice = txt;
      notice.textContent = txt;
      notice.hidden = !txt;
    }
  }

  function refreshPngPreview(renderedOpt = null, blobPromiseOpt = null) {
    const modal = getModal();
    if (!modal || !state.bundle) return null;
    const out = (renderedOpt && blobPromiseOpt)
      ? { rendered: renderedOpt, blobPromise: blobPromiseOpt }
      : renderCurrentPng();
    if (!out) return null;
    const { rendered, blobPromise } = out;
    const seq = ++state.pngRenderSeq;
    state.lastCanvasMeta = { width: rendered.width, height: rendered.height, scale: rendered.scale };

    const img = $("#sc-png-img", modal);
    const meta = $("#sc-png-meta", modal);
    const notice = $("#sc-png-notice", modal);
    if (notice) {
      notice.textContent = state.pngNotice;
      notice.hidden = !state.pngNotice;
    }
    if (img) {
      img.alt = tr("share.pngAlt", "Calico 对话分享图预览");
    }

    blobPromise.then((blob) => {
      if (!blob || seq !== state.pngRenderSeq) return;
      let url = "";
      if (typeof URL !== "undefined" && typeof URL.createObjectURL === "function") {
        url = URL.createObjectURL(blob);
      } else if (typeof rendered.canvas?.toDataURL === "function") {
        try { url = rendered.canvas.toDataURL("image/png"); } catch {}
      }
      const prevUrl = state.lastUrl;
      state.lastUrl = url && url.startsWith("blob:") ? url : "";
      if (img && url) img.src = url;
      if (prevUrl && prevUrl !== url && typeof URL !== "undefined" && typeof URL.revokeObjectURL === "function") {
        try { URL.revokeObjectURL(prevUrl); } catch {}
      }
      if (meta) {
        const kb = Math.max(1, Math.round(blob.size / 1024));
        const scaleTag = rendered.scale === 2 ? "2× Retina" : `${rendered.scale}×`;
        meta.textContent = `${rendered.width} × ${rendered.height} px (${scaleTag}) · ${kb} KB · PNG`;
      }
    }).catch(() => {
      if (seq !== state.pngRenderSeq) return;
      notify(tr("share.renderFailed", "生成分享图失败，请重试"), "attn");
    });
    return out;
  }

  function renderPreview(opts = {}) {
    const modal = getModal();
    if (!modal || !state.bundle) return;

    const hasSelWithQ = state.selectionText && state.selectionActive
      ? (state.bundle.target?.role === "calico" && state.bundle.withQIds.length >= 2)
      : state.bundle.withQIds.length >= 2;
    if (state.contextMode === "with-q" && !hasSelWithQ) {
      state.contextMode = "reply-only";
    }

    $$("[data-sc-ctx]", modal).forEach((b) => {
      const mode = b.dataset.scCtx;
      const disabled = (mode === "with-q" && !hasSelWithQ)
        || (mode === "multi" && state.bundle.candidates.length < 2);
      b.disabled = disabled;
      if (mode === "with-q") {
        if (disabled) {
          const reason = (state.selectionText && state.selectionActive && state.bundle.target?.role === "user")
            ? tr("share.ctxWithQUserSelf", "自己的消息无关联提问")
            : tr("share.ctxWithQEmpty", "当前消息无关联提问");
          b.setAttribute("title", reason);
        } else {
          b.removeAttribute("title");
        }
      }
      const active = mode === state.contextMode;
      b.classList.toggle("is-active", active);
      b.setAttribute("aria-pressed", String(active));
    });

    renderMultiChecklist(modal);
    syncModalTexts(modal);

    const liveCard = $("#sc-live-card", modal);
    const pngView = $("#sc-png-view", modal);
    const stageTip = $("#sc-stage-tip-text", modal);
    if (stageTip) {
      stageTip.textContent = state.pngMode
        ? tr("share.pngPreviewHint", "右键可拷贝图片、长按可保存 · 纯前端本地绘制 2× PNG")
        : tr("share.stageHint", "点击卡片正文任意段可局部打码");
    }

    if (liveCard) {
      liveCard.hidden = state.pngMode;
      if (!state.pngMode) {
        const model = buildRenderModel(state.bundle, state);
        liveCard.innerHTML = model ? buildDomCardHtml(model) : "";
      }
    }
    if (pngView) pngView.hidden = !state.pngMode;
    if (state.pngMode && !opts.skipPngRefresh) {
      refreshPngPreview();
    }
  }

  function showPngPreviewView(rendered, blobPromise, noticeText = "", noticeKind = "") {
    const modal = getModal();
    if (!modal || !rendered) return;
    state.pngMode = true;
    state.pngNoticeKind = noticeKind || "";
    state.pngNotice = resolvePngNotice(state.pngNoticeKind, noticeText);
    renderPreview({ skipPngRefresh: true });
    refreshPngPreview(rendered, blobPromise);
  }

  function renderCurrentPng() {
    const model = buildRenderModel(state.bundle, state);
    if (!model) return null;
    try {
      const rendered = renderShareCanvas(model);
      if (!rendered) return null;
      const blobPromise = rendered.ready
        ? rendered.ready.then(() => canvasToPngBlob(rendered.canvas))
        : canvasToPngBlob(rendered.canvas);
      return { rendered, blobPromise };
    } catch {
      notify(tr("share.renderFailed", "生成分享图失败，请重试"), "attn");
      return null;
    }
  }

  /* Safari-compatible clipboard copy: MUST invoke ClipboardItem SYNCHRONOUSLY
     in the click gesture call stack with an unresolved Promise<Blob>. */
  function copyShareImage() {
    const out = renderCurrentPng();
    if (!out) return false;
    const { rendered, blobPromise } = out;
    const insecure = isNonSecureContext();
    const canWrite = !insecure
      && typeof navigator !== "undefined"
      && !!navigator.clipboard
      && typeof navigator.clipboard.write === "function"
      && typeof ClipboardItem !== "undefined";

    const onSuccess = () => {
      state.pngNoticeKind = "";
      state.pngNotice = "";
      const modal = getModal();
      const notice = modal ? $("#sc-png-notice", modal) : null;
      if (notice) {
        notice.textContent = "";
        notice.hidden = true;
      }
      flashCopySuccess(modal);
      notify(tr("share.copiedToast", "已复制 2× 高清 PNG 到剪贴板"), "ok");
    };

    const onFallback = () => {
      const kind = isNonSecureContext() ? "http" : "copy";
      const fallbackMsg = resolvePngNotice(kind);
      showPngPreviewView(rendered, blobPromise, fallbackMsg, kind);
      notify(fallbackMsg, "attn");
    };

    if (canWrite) {
      try {
        const item = new ClipboardItem({ "image/png": blobPromise });
        const res = navigator.clipboard.write([item]);
        if (res && typeof res.then === "function") {
          res.then(onSuccess, onFallback);
        } else {
          onSuccess();
        }
        return true;
      } catch {
        // Fall through to PNG preview degradation below
      }
    }
    onFallback();
    return false;
  }

  function downloadShareImage() {
    const out = renderCurrentPng();
    if (!out) return false;
    const { rendered, blobPromise } = out;

    if (isIOSStandalone()) {
      const hint = resolvePngNotice("ios");
      showPngPreviewView(rendered, blobPromise, hint, "ios");
      notify(hint);
      return true;
    }

    blobPromise.then((blob) => {
      if (!blob) return;
      const url = typeof URL !== "undefined" && typeof URL.createObjectURL === "function"
        ? URL.createObjectURL(blob)
        : "";
      if (!url) {
        showPngPreviewView(rendered, Promise.resolve(blob), tr("share.pngPreviewHint", "右键可拷贝图片、长按可保存 · 纯前端本地绘制 2× PNG"));
        return;
      }
      const a = document.createElement("a");
      a.href = url;
      a.download = makeFilename();
      a.rel = "noopener";
      a.style.display = "none";
      document.body?.appendChild?.(a);
      a.click();
      a.remove?.();
      setTimeout(() => {
        try { URL.revokeObjectURL(url); } catch {}
      }, 15000);
      notify(tr("share.downloadedToast", "已开始下载 2× 高清 PNG"));
    }).catch(() => {
      notify(tr("share.renderFailed", "生成分享图失败，请重试"), "attn");
    });
    return true;
  }

  function closeModal() {
    const modal = getModal();
    if (!modal || !modal.open) return;
    modal.close();
  }

  function wireModalEvents(modal) {
    if (!modal || state.wired) return;
    state.wired = true;

    // Backdrop light-dismiss fallback when <dialog closedby="any"> is not supported
    if (typeof HTMLDialogElement === "undefined" || !("closedBy" in HTMLDialogElement.prototype)) {
      modal.addEventListener("click", (ev) => {
        if (ev.target !== modal) return;
        const r = modal.getBoundingClientRect();
        const inside = r.top <= ev.clientY && ev.clientY <= r.top + r.height
          && r.left <= ev.clientX && ev.clientX <= r.left + r.width;
        if (!inside) closeModal();
      });
    }

    modal.addEventListener("close", () => {
      state.pngRenderSeq++;
      state.pngMode = true;
      state.pngNotice = "";
      state.pngNoticeKind = "";
      clearCopyFeedback(modal);
      releaseLastUrl();
      const img = $("#sc-png-img", modal);
      if (img) img.removeAttribute("src");
    });

    $("#sc-modal-close", modal)?.addEventListener("click", () => closeModal());

    // Context mode segmented buttons
    modal.addEventListener("click", (ev) => {
      const ctxBtn = ev.target?.closest?.("[data-sc-ctx]");
      if (ctxBtn) {
        if (ctxBtn.disabled) return;
        state.contextMode = ctxBtn.dataset.scCtx || "with-q";
        renderPreview();
        return;
      }
      if (ev.target?.closest?.("#sc-sel-scope-toggle")) {
        if (!state.selectionText) return;
        if (state.contextMode === "multi") {
          state.selectionActive = true;
          state.contextMode = "reply-only";
        } else {
          state.selectionActive = !state.selectionActive;
        }
        state.redactedIds.clear();
        renderPreview();
        return;
      }
      const redactTarget = ev.target?.closest?.("#sc-live-card [data-rid]");
      if (redactTarget) {
        const rid = redactTarget.dataset.rid;
        if (!rid) return;
        if (state.redactedIds.has(rid)) state.redactedIds.delete(rid);
        else state.redactedIds.add(rid);
        renderPreview();
        return;
      }
    });

    // Multi-select checkboxes & option toggles
    modal.addEventListener("change", (ev) => {
      const pick = ev.target?.closest?.("[data-sc-pick]");
      if (pick) {
        const id = pick.dataset.scPick;
        if (pick.checked) {
          if (state.multiSelectedIds.size >= MAX_MULTI_SELECT) {
            pick.checked = false;
            return;
          }
          state.multiSelectedIds.add(id);
        } else {
          if (state.multiSelectedIds.size <= 1) {
            pick.checked = true;
            return;
          }
          state.multiSelectedIds.delete(id);
        }
        renderPreview();
        return;
      }
      const id = ev.target?.id || "";
      if (id === "sc-opt-eyebrow") { state.showEyebrow = !!ev.target.checked; renderPreview(); }
      else if (id === "sc-opt-hide-user") { state.hideUser = !!ev.target.checked; renderPreview(); }
      else if (id === "sc-opt-sanitize") { state.sanitize = !!ev.target.checked; renderPreview(); }
      else if (id === "sc-opt-stamp") { state.showStamp = !!ev.target.checked; renderPreview(); }
    });

    $("#sc-redact-reset", modal)?.addEventListener("click", () => {
      if (!state.redactedIds.size) return;
      state.redactedIds.clear();
      renderPreview();
      notify(tr("share.redactResetToast", "已恢复全部手动打码段落"));
    });

    $("#sc-preview-toggle", modal)?.addEventListener("click", () => {
      state.pngMode = !state.pngMode;
      if (!state.pngMode) {
        state.pngNotice = "";
        state.pngNoticeKind = "";
      }
      renderPreview();
    });

    $("#sc-copy-btn", modal)?.addEventListener("click", () => copyShareImage());
    $("#sc-download-btn", modal)?.addEventListener("click", () => downloadShareImage());

    if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
      window.addEventListener("calico:theme", () => {
        if (modal.open) renderPreview();
      });
    }
  }

  function openShareCard(entryId, opts = null) {
    if (!entryId || typeof bridge.getContext !== "function") return false;
    const rawCtx = bridge.getContext(entryId);
    const bundle = resolveContextBundle(rawCtx);
    if (!bundle) return false;

    const modal = ensureModalMounted();
    if (!modal) return false;
    wireModalEvents(modal);

    let selText = typeof opts?.selectionText === "string" ? opts.selectionText.trim() : "";
    if (!selText && opts?.selectionSnapshot) {
      selText = extractSelectionMarkdown(opts.selectionSnapshot, opts.selectionSnapshot.rawText || "").trim();
    }
    state.bundle = bundle;
    state.selectionText = selText;
    state.selectionActive = !!selText;
    state.contextMode = selText
      ? "reply-only"
      : (bundle.withQIds.length >= 2 ? "with-q" : "reply-only");
    state.multiSelectedIds = new Set(bundle.defaultMultiIds);
    state.redactedIds = new Set();
    state.pngMode = true;
    state.pngNotice = "";
    state.pngNoticeKind = "";
    clearCopyFeedback(modal);

    const setChk = (sel, val) => { const el = $(sel, modal); if (el) el.checked = !!val; };
    setChk("#sc-opt-eyebrow", state.showEyebrow);
    setChk("#sc-opt-hide-user", state.hideUser);
    setChk("#sc-opt-sanitize", state.sanitize);
    setChk("#sc-opt-stamp", state.showStamp);

    renderPreview();
    if (!modal.open && typeof modal.showModal === "function") {
      modal.showModal();
    }
    return true;
  }

  function init(opts = {}) {
    registerShareI18n();
    if (typeof opts.getContext === "function") bridge.getContext = opts.getContext;
    if (typeof opts.toast === "function") bridge.toast = opts.toast;
    const modal = ensureModalMounted();
    if (modal) wireModalEvents(modal);
  }

  function onLangChange() {
    const modal = getModal();
    if (!modal) return;
    applyShareModalI18n(modal);
    if (!modal.open) return;
    renderPreview();
  }

  const api = {
    init,
    open: openShareCard,
    close: closeModal,
    onLangChange,
    copyImage: copyShareImage,
    downloadImage: downloadShareImage,
    _test: {
      REPO_URL,
      REPO_DISPLAY,
      SHARE_I18N,
      SHARE_CARD_MODAL_HTML,
      ensureModalMounted,
      registerShareI18n,
      buildQrMatrix,
      qrToSvg,
      PALETTE_PRESETS,
      resolvePalette,
      getActiveAppearance,
      calicoSvgThemeVars,
      sanitizeAndThemeSvg,
      svgToDataUrl,
      tokenizeInline,
      splitSensitiveSegments,
      extractSelectionMarkdown,
      parseMessageBlocks,
      resolveContextBundle,
      buildRenderModel,
      isShortExcerptModel,
      formatDateDot,
      buildDomCardHtml,
      layoutInlineTokens,
      layoutInlineLines,
      wrapMetricLines,
      computeTableColWidths,
      roundRectPath,
      renderShareCanvas,
      layoutCardCanvas,
      canvasToPngBlob,
      svgImageCache,
      state,
    },
  };

  if (typeof window !== "undefined") window.__calicoShareCard = api;
  if (typeof globalThis !== "undefined") globalThis.__calicoShareCard = api;
})();
