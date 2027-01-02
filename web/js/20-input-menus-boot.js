  // ───────────────────────────── input
  const SEQ = {
    "\r": "enter", "\x7f": "backspace", "\b": "backspace", "\t": "tab", "\x1b": "esc",
    "\x1b[A": "up", "\x1b[B": "down", "\x1b[C": "right", "\x1b[D": "left", "\x1b[Z": "shift+tab",
    "\x1b[H": "home", "\x1b[F": "end", "\x1b[3~": "delete", "\x1b[5~": "pageup", "\x1b[6~": "pagedown",
    "\x1bOA": "up", "\x1bOB": "down", "\x1bOC": "right", "\x1bOD": "left",
  };
  // Typed into pane v's terminal (w: the worker run named, as paneCmd takes it): only one its actions say takes keys.
  function typeIntoSpecificPane(v, data, w) {
    if (!actsOf(v).terminal) return;
    const c = paneCmd(v, w);
    if (SEQ[data]) return sendToTargetPane(c, "keys", { keys: [SEQ[data]] });
    if (data.length === 1 && data.charCodeAt(0) < 27) return sendToTargetPane(c, "keys", { keys: ["ctrl+" + String.fromCharCode(data.charCodeAt(0) + 96)] });
    sendToTargetPane(c, "text", { text: data });
  }
  function typeIntoPane(data) {
    if (!current) return;
    typeIntoSpecificPane(find(current), data);
  }
  // Keystrokes go out one request at a time, in order; text typed while one
  // is on its way rides along in the next, to the very same target only (cmdKey).
  // opId: a composer's own (an Enter sent from it), one operation that nothing rides along in.
  let sendChain = Promise.resolve(), sendTail = null;
  function sendToTargetPane(c, action, input, opId = "") {
    if (!c) return;
    const key = cmdKey(c);
    if (action === "text" && !opId && sendTail && sendTail.key === key && !sendTail.started) {
      sendTail.input.text += input.text;
      return sendTail.done;
    }
    const op = { key, input, started: false };
    op.done = sendChain = sendChain.then(() => {
      op.started = true;
      if (sendTail === op) sendTail = null;
      return sessionCommand(c, action, op.input, opId);
    }).catch((e) => toast(e.message));
    sendTail = action === "text" && !opId ? op : null;
    return op.done;
  }
  function sendToPane(action, input) {
    return sendToTargetPane(paneCmd(find(current)), action, input);
  }
  function hasRenderedAskCard(scope) {
    const box = scope === "wd" ? $("#wd-live") : $("#live");
    if (!box || box.hidden) return false;
    return typeof box.querySelector === "function"
      ? !!box.querySelector(".ask")
      : String(box.innerHTML || "").includes('class="ask"');
  }
  function makeBlockedSendError(scope, paneId) {
    if (hasRenderedAskCard(scope)) {
      return new Error(tx("detail.blockedSendErr", "agent 正在等你确认，先处理上面的确认卡片"));
    }
    const err = new Error(tx("detail.blockedTermErr", "agent 正在终端等待交互，请先在终端处理"));
    const alreadyScreen = scope === "wd" ? curWdMode() === "screen" : curMode() === "screen";
    if (!alreadyScreen) {
      err.toastOpts = {
        key: "blocked-term:" + (paneId || scope),
        paneId: paneId || "",
        action: {
          label: tx("calico.askViewTerm", "查看终端"),
          run: () => {
            if (scope === "wd") {
              if (typeof DrawerShell?.switchWorkerMode === "function") DrawerShell.switchWorkerMode("screen");
            } else if (current && !isShell()) {
              setMode("screen");
            }
          },
        },
      };
    }
    return err;
  }
  // Text already in the agent's own input box (e.g. a suggestion taken into
  // it) would go out glued in front of the message: ask before clearing it.
  // here() false: the sender has moved on to another session, so neither show
  // that text nor ask there; the caller puts the message back in its draft. opId: the send's operation (00b);
  // cleared and sent again on the user's word, it is another one.
  // queues: it waits in the Hub if its round goes on (12j).
  async function promptAgentPane(c, text, here = () => true, opId = "", queues = false) {
    try {
      return await (queues ? sessionCommand(c, "queue", { op: "add", id: opId, text }, opId) : sessionCommand(c, "prompt", { text }, opId));
    } catch (err) {
      if (err.code !== "input_pending") throw err;
      const yes = here() && await askUser({ icon: "term", danger: true, title: tx("detail.inputPendingClear", "清空终端里的文字，再发送这条消息？"),
        text: [err.message], ok: tx("detail.inputPendingOk", "清空并发送"), keep: text });
      if (!here()) throw new Error(tx("detail.inputPendingAway", "原会话的终端输入框里有还没发送的文字，这条消息已退回它的草稿"));
      if (!yes) throw err;
      return await sessionCommand(c, "prompt", { text, clear: true }, opId && newOpId());
    }
  }
  // A message goes where the pane's actions say: an agent's prompt (send "prompt"), else typed into a shell's
  // terminal that takes keys (Enter after it); an agent's never. A pane not listed, or one whose actions say
  // neither, takes nothing: it throws and the draft stays. v: the pane as listed when the user sent (w: the worker
  // run named, as paneCmd takes it), the one it goes to. opId: a composer's delivery (00b), which goes to that pane
  // as listed then or nowhere, never one looked up again; it settles as delivered() says.
  async function sendMessageToPane(paneId, text, here, v = find(paneId), w, opId = "", queues = false) {
    if (!paneId) return;
    if (!v && !opId) {
      try { setLocalState(await api("/api/state")); renderSide(); } catch {}
      v = find(paneId);
    }
    const acts = actsOf(v), prompt = acts.send === "prompt", c = paneCmd(v, w);
    if (!text.trim()) {
      // A launch's stand-in may still be a bare shell in the pane: no Enter for it.
      if (isLaunchStub(v)) throw new Error(tx("launch.notReady", "会话还在启动，就绪后再发送；草稿会保留"));
      if (!acts.terminal) throw new Error(tx("detail.cantSend", "这个会话现在不能从这里发送；草稿会保留"));
      sendToTargetPane(c, "keys", { keys: ["enter"] }, opId);
      return;
    }
    if (!prompt && (v?.is_agent || !acts.terminal)) throw new Error(tx("detail.cantSend", "这个会话现在不能从这里发送；草稿会保留"));
    try {
      const r = prompt ? await promptAgentPane(c, text, here, opId, queues) : await sessionCommand(c, "text", { text, enter: true }, opId);
      if (r?.queued) takeQueue(paneId, r);
      return r;
    } catch (err) {
      if (err.code === "input_pending" || !err.message.includes("blocked")) throw err;
      if (!acts.terminal) throw Object.assign(err, { message: tx("detail.blockedSendErr", "agent 正在等你确认，先处理上面的确认卡片") });
      const scope = (wdDrawer && !wdDrawer.hidden && wdPaneId === paneId) ? "wd" : "detail";
      throw Object.assign(makeBlockedSendError(scope, paneId), { status: err.status, code: err.code, data: err.data, delivery: err.delivery });
    }
  }
  const sendKeys = (keys) => sendToPane("keys", { keys });
  const sendText = (text) => sendToPane("text", { text });

  $("#keys").addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (!b || !current || !actsOf(find(current)).terminal) return;
    if (b.dataset.k) sendKeys([b.dataset.k]); else if (b.dataset.t) sendText(b.dataset.t);
  });
  $("#keys").addEventListener("mousedown", (e) => e.preventDefault());

  let _taMeasureMirror = null;
  function applyNoCollapseTextareaHeight(el, maxH) {
    if (!el) return;
    if (typeof document?.createElement === "function" && typeof getComputedStyle === "function" && el.offsetWidth > 0 && typeof document.body?.appendChild === "function") {
      if (!_taMeasureMirror || !_taMeasureMirror.isConnected) {
        _taMeasureMirror = document.createElement("textarea");
        _taMeasureMirror.setAttribute("aria-hidden", "true");
        _taMeasureMirror.tabIndex = -1;
        _taMeasureMirror.readOnly = true;
        Object.assign(_taMeasureMirror.style, {
          position: "fixed",
          top: "-9999px",
          left: "-9999px",
          visibility: "hidden",
          pointerEvents: "none",
          overflow: "hidden",
          height: "0px",
          minHeight: "0px",
          maxHeight: "none",
          resize: "none",
          contain: "layout style",
        });
        document.body.appendChild(_taMeasureMirror);
      }
      const cs = getComputedStyle(el);
      const ms = _taMeasureMirror.style;
      ms.boxSizing = cs.boxSizing;
      ms.width = el.offsetWidth + "px";
      ms.fontFamily = cs.fontFamily;
      ms.fontSize = cs.fontSize;
      ms.fontWeight = cs.fontWeight;
      ms.fontStyle = cs.fontStyle;
      ms.letterSpacing = cs.letterSpacing;
      ms.paddingTop = cs.paddingTop;
      ms.paddingRight = cs.paddingRight;
      ms.paddingBottom = cs.paddingBottom;
      ms.paddingLeft = cs.paddingLeft;
      ms.borderTopWidth = cs.borderTopWidth;
      ms.borderRightWidth = cs.borderRightWidth;
      ms.borderBottomWidth = cs.borderBottomWidth;
      ms.borderLeftWidth = cs.borderLeftWidth;
      ms.borderStyle = cs.borderStyle;
      ms.lineHeight = cs.lineHeight;
      ms.textIndent = cs.textIndent;
      ms.wordBreak = cs.wordBreak;
      ms.overflowWrap = cs.overflowWrap;
      ms.whiteSpace = cs.whiteSpace;
      _taMeasureMirror.value = el.value;
      const borderExtra = cs.boxSizing === "border-box"
        ? (parseFloat(cs.borderTopWidth) || 0) + (parseFloat(cs.borderBottomWidth) || 0)
        : 0;
      const minH = parseFloat(cs.minHeight) || 0;
      const cssMaxH = parseFloat(cs.maxHeight);
      const effMaxH = (Number.isFinite(cssMaxH) && cssMaxH > 0) ? Math.min(maxH, cssMaxH) : maxH;
      const measured = Math.ceil(_taMeasureMirror.scrollHeight + borderExtra);
      const target = Math.max(minH, Math.min(measured, effMaxH));
      const next = target + "px";
      if (el.style.height !== next) el.style.height = next;
      return;
    }
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, maxH) + "px";
  }
  function grow(el) {
    el = el?.textarea || el; // composerEditor: its textarea (the editor sizes itself)
    if (!el) return;
    if (el.closest?.(".cbox") && typeof CSS !== "undefined" && CSS.supports?.("field-sizing", "content")) {
      if (el.style.height) el.style.height = "";
      return;
    }
    if (!el.value) {
      if (el.style.height) el.style.height = "";
      return;
    }
    const kbOpen = !!$("#app")?.classList?.contains?.("is-kb-open");
    const maxH = kbOpen && typeof innerHeight === "number" && innerHeight > 0
      ? Math.min(120, Math.max(56, Math.round(innerHeight * 0.26)))
      : innerHeight * 0.4;
    applyNoCollapseTextareaHeight(el, maxH);
  }
  // Upload files to target machine; paths travel in the message.
  const fmtSize = (n) => n < 1024 ? n + " B" : n < 1 << 20 ? Math.round(n / 1024) + " KB" : (n / 1048576).toFixed(1) + " MB";
  const MAX_UPLOAD_BYTES = 25 * 1024 * 1024;
  const FILE_SVG = '<svg class="fi-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/></svg>';
  const IMG_SVG = '<svg class="fi-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2.5"/><circle cx="8.5" cy="9.5" r="1.5"/><path d="M21 15l-4.5-4.5L7 20"/></svg>';
  const VIDEO_SVG = '<svg class="fi-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="2.5"/><path d="M10 9.5l5 2.5-5 2.5z"/></svg>';
  const EXT_MIME = {
    png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif",
    webp: "image/webp", bmp: "image/bmp", svg: "image/svg+xml", avif: "image/avif",
    ico: "image/x-icon", heic: "image/heic", heif: "image/heif", tif: "image/tiff", tiff: "image/tiff",
  };
  const MIME_EXT = {
    "image/png": ".png", "image/jpeg": ".jpg", "image/jpg": ".jpg", "image/gif": ".gif",
    "image/webp": ".webp", "image/bmp": ".bmp", "image/svg+xml": ".svg", "image/avif": ".avif",
  };
  const extOf = (name) => {
    const m = String(name || "").match(/\.([a-z0-9]{1,8})$/i);
    return m ? m[1].toLowerCase() : "";
  };
  const stemOf = (name) => String(name || "").replace(/\.[^.]+$/, "").toLowerCase();
  const guessMime = (file) => (file?.type || file?._itemType || "").toLowerCase() || EXT_MIME[extOf(file?.name)] || "";
  const isImageFile = (file) => guessMime(file).startsWith("image/");
  const isUnpreviewableImage = (mime) => /^image\/(heic|heif|tiff|x-adobe-dng|vnd\.adobe\.photoshop)$/i.test(mime || "");
  const isHashCacheName = (name) => /^(?:[0-9a-f]{24,64}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|wx_camera_\d+)(?:_[a-z0-9]+)?\.[a-z0-9]{1,8}$/i.test(String(name || "").trim());
  const shortFileName = (name, max = 24) => {
    const s = String(name || tx("up.file", "文件"));
    if (s.length <= max) return s;
    const dot = s.lastIndexOf(".");
    const ext = dot > 0 && s.length - dot <= 8 ? s.slice(dot) : "";
    const stem = ext ? s.slice(0, dot) : s;
    const keep = Math.max(8, max - ext.length - 1);
    const head = Math.ceil(keep * 0.65), tail = keep - head;
    return stem.slice(0, head) + "…" + (tail > 0 ? stem.slice(-tail) : "") + ext;
  };
  const swapExtForMime = (name, mime) => {
    const ext = MIME_EXT[(mime || "").toLowerCase()];
    const base = String(name || "").trim();
    if (!ext) return base || tx("up.pastedImgPng", "粘贴的图片.png");
    if (!base || /^image\.[a-z0-9]+$/i.test(base) || isHashCacheName(base)) return tx("up.pastedImg", "粘贴的图片") + ext;
    if (/\.[a-z0-9]{1,8}$/i.test(base)) return base.replace(/\.[a-z0-9]{1,8}$/i, ext);
    return base + ext;
  };
  function sniffImageMime(buf) {
    if (!buf || buf.byteLength < 4) return "";
    const b = new Uint8Array(buf, 0, Math.min(buf.byteLength, 32));
    if (b.length >= 8 && b[0] === 0x89 && b[1] === 0x50 && b[2] === 0x4e && b[3] === 0x47 && b[4] === 0x0d && b[5] === 0x0a && b[6] === 0x1a && b[7] === 0x0a) return "image/png";
    if (b[0] === 0xff && b[1] === 0xd8 && b[2] === 0xff) return "image/jpeg";
    if (b[0] === 0x47 && b[1] === 0x49 && b[2] === 0x46 && b[3] === 0x38) return "image/gif";
    if (b.length >= 12 && b[0] === 0x52 && b[1] === 0x49 && b[2] === 0x46 && b[3] === 0x46 && b[8] === 0x57 && b[9] === 0x45 && b[10] === 0x42 && b[11] === 0x50) return "image/webp";
    if (b[0] === 0x42 && b[1] === 0x4d) return "image/bmp";
    if ((b[0] === 0x49 && b[1] === 0x49 && b[2] === 0x2a && b[3] === 0x00) || (b[0] === 0x4d && b[1] === 0x4d && b[2] === 0x00 && b[3] === 0x2a)) return "image/tiff";
    return "";
  }
  async function maybeTranscodeToPng(blob, mime) {
    if (!blob || !/^image\/(tiff|bmp)$/i.test(mime || "")) return null;
    if (typeof document === "undefined" || typeof document.createElement !== "function") return null;
    try {
      const canvas = document.createElement("canvas");
      const ctx = canvas?.getContext?.("2d");
      if (!ctx) return null;
      if (typeof createImageBitmap === "function") {
        const bmp = await createImageBitmap(blob);
        canvas.width = bmp.width;
        canvas.height = bmp.height;
        ctx.drawImage(bmp, 0, 0);
        bmp.close?.();
      } else if (typeof URL?.createObjectURL === "function" && typeof Image === "function") {
        const url = URL.createObjectURL(blob);
        try {
          const img = await new Promise((resolve, reject) => {
            const im = new Image();
            im.onload = () => resolve(im);
            im.onerror = reject;
            im.src = url;
          });
          canvas.width = img.naturalWidth || img.width;
          canvas.height = img.naturalHeight || img.height;
          ctx.drawImage(img, 0, 0);
        } finally {
          URL.revokeObjectURL(url);
        }
      } else {
        return null;
      }
      if (!canvas.width || !canvas.height) return null;
      const pngBlob = await new Promise((resolve) => canvas.toBlob?.(resolve, "image/png"));
      if (!pngBlob || !pngBlob.size) return null;
      return pngBlob;
    } catch {
      return null;
    }
  }
  function decodeDataImageUri(uri) {
    const m = String(uri || "").match(/^data:(image\/[a-z0-9.+-]+)((?:;[^,]*)*),([\s\S]+)$/i);
    if (!m) return null;
    const mime = m[1].toLowerCase();
    const isB64 = /;base64$/i.test(m[2] || "");
    const raw = m[3];
    try {
      let bytes;
      if (isB64) {
        const bin = atob(raw.replace(/\s+/g, ""));
        bytes = new Uint8Array(bin.length);
        for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      } else {
        const str = decodeURIComponent(raw);
        bytes = typeof TextEncoder === "function"
          ? new TextEncoder().encode(str)
          : Uint8Array.from(str, (c) => c.charCodeAt(0) & 0xff);
      }
      if (!bytes.byteLength) return null;
      const sniffed = sniffImageMime(bytes.buffer) || (mime === "image/svg+xml" ? mime : "");
      const finalMime = sniffed || mime;
      const ext = MIME_EXT[finalMime] || ".png";
      const name = tx("up.pastedImg", "粘贴的图片") + ext;
      const blob = typeof Blob === "function" ? new Blob([bytes], { type: finalMime }) : { name, size: bytes.byteLength, type: finalMime, _bytes: bytes };
      return { blob, name, type: finalMime, size: bytes.byteLength, sniffed };
    } catch {
      return null;
    }
  }
  function extractHtmlDataImages(html) {
    if (!html || !/data:image\//i.test(html)) return [];
    const out = [], seen = new Set();
    const re = /<img\b[^>]*?\bsrc\s*=\s*(?:"([^"]+)"|'([^']+)')/gi;
    let m;
    while ((m = re.exec(html))) {
      const src = (m[1] || m[2] || "").replace(/&amp;/g, "&").trim();
      if (!/^data:image\//i.test(src) || seen.has(src)) continue;
      seen.add(src);
      const dec = decodeDataImageUri(src);
      if (dec) out.push(dec);
      if (out.length >= 10) break;
    }
    return out;
  }
  const isSyntheticClipImg = (f) => {
    if (!f || !isImageFile(f)) return false;
    const n = String(f.name || "").trim();
    return !n
      || /^(?:image|picture|clipboard|paste|粘贴的图片)(?:[ _-]?\d+)?\.(?:png|jpe?g|webp|gif|bmp|tiff?)$/i.test(n);
  };
  function collectTransferFiles(dt) {
    if (!dt) return [];
    const out = [], seenObj = new Set(), itemKeys = new Set();
    const keyOf = (f) => `${f.name || ""}\0${f.size ?? ""}\0${f.type || f._itemType || ""}\0${f.lastModified ?? ""}`;
    if (dt.items && dt.items.length) {
      for (const item of [...dt.items]) {
        if (item?.kind !== "file") continue;
        try {
          const f = item.getAsFile?.();
          if (f && !seenObj.has(f)) {
            if (!f.type && item.type) {
              try { f._itemType = item.type; } catch {}
            }
            seenObj.add(f);
            itemKeys.add(keyOf(f));
            out.push(f);
          }
        } catch {}
      }
    }
    for (const f of [...(dt.files || [])]) {
      if (!f || seenObj.has(f)) continue;
      if (itemKeys.size && itemKeys.has(keyOf(f))) continue;
      seenObj.add(f);
      out.push(f);
    }
    return out;
  }
  function buildTransferEntries(rawFiles, htmlImgs, source) {
    const htmlCands = (htmlImgs || []).slice(0, 1).map((h) => ({ prebuilt: { ...h, fromHtml: true } }));
    if (!rawFiles.length) {
      return (htmlImgs || []).map((h) => ({ candidates: [{ prebuilt: { ...h, fromHtml: true } }] }));
    }
    if (rawFiles.length === 1) {
      const f = rawFiles[0];
      const extra = (source === "paste" || source === "drop") && isImageFile(f) ? htmlCands : [];
      return [{ candidates: [{ file: f }, ...extra] }];
    }
    if (source === "paste") {
      const imgFiles = rawFiles.filter(isImageFile);
      const otherFiles = rawFiles.filter((f) => !isImageFile(f));
      if (imgFiles.length >= 2) {
        const nonSynth = imgFiles.filter((f) => !isSyntheticClipImg(f));
        const sameStem = new Set(imgFiles.map((f) => stemOf(f.name)).filter(Boolean)).size <= 1;
        const hasHashCache = imgFiles.some((f) => isHashCacheName(f.name));
        if (nonSynth.length <= 1 || sameStem || (hasHashCache && imgFiles.length <= 3)) {
          return [
            { candidates: [...imgFiles.map((f) => ({ file: f })), ...htmlCands] },
            ...otherFiles.map((f) => ({ candidates: [{ file: f }] })),
          ];
        }
      }
    }
    return rawFiles.map((f) => ({ candidates: [{ file: f }, ...(source === "paste" && isImageFile(f) ? htmlCands : [])] }));
  }
  function startReadCandidate(cand, source) {
    if (cand.prebuilt) {
      return Promise.resolve({ ok: true, ...cand.prebuilt, synthetic: true });
    }
    const file = cand.file;
    const mime = guessMime(file) || String(file?._itemType || "").toLowerCase();
    const img = isImageFile(file) || mime.startsWith("image/");
    if ((file?.size || 0) > MAX_UPLOAD_BYTES) {
      return Promise.resolve({ ok: false, reason: "too-large", file });
    }
    const readViaFileReader = () => (typeof FileReader === "function" && typeof Blob === "function" && file instanceof Blob)
      ? new Promise((resolve, reject) => {
        const fr = new FileReader();
        fr.onload = () => resolve(fr.result);
        fr.onerror = () => reject(fr.error || new Error("read-error"));
        fr.readAsArrayBuffer(file);
      })
      : null;
    let bufPromise = null;
    try {
      if (typeof file?.arrayBuffer === "function") {
        bufPromise = Promise.resolve(file.arrayBuffer()).catch((err) => {
          const frp = readViaFileReader();
          if (frp) return frp;
          throw err;
        });
      } else {
        bufPromise = readViaFileReader();
      }
    } catch (err) {
      return Promise.resolve({ ok: false, reason: "unreadable", err, file });
    }
    if (!bufPromise) {
      if ((file?.size || 0) === 0 && (img || source === "paste")) {
        return Promise.resolve({ ok: false, reason: "unreadable", file });
      }
      return Promise.resolve({
        ok: true,
        blob: file,
        name: file?.name || (img ? tx("up.pastedImgPng", "粘贴的图片.png") : tx("up.file", "文件")),
        type: mime,
        size: file?.size || 0,
        sniffed: img ? mime : "",
        synthetic: isSyntheticClipImg(file),
        file,
      });
    }
    return bufPromise.then(async (buf) => {
      const byteLen = buf?.byteLength || 0;
      if (byteLen > MAX_UPLOAD_BYTES) return { ok: false, reason: "too-large", file };
      if (byteLen === 0 && ((file?.size || 0) > 0 || img || source === "paste")) {
        return { ok: false, reason: "unreadable", file };
      }
      const sniffed = sniffImageMime(buf) || (mime === "image/svg+xml" && byteLen > 0 ? mime : "");
      let finalMime = sniffed || mime || "application/octet-stream";
      let blob = typeof Blob === "function" ? new Blob([buf], { type: finalMime }) : file;
      let finalSize = byteLen;
      let finalName = file?.name || (finalMime.startsWith("image/") ? tx("up.pastedImg", "粘贴的图片") + (MIME_EXT[finalMime] || ".png") : tx("up.file", "文件"));
      if (/^image\/(tiff|bmp)$/i.test(finalMime)) {
        const pngBlob = await maybeTranscodeToPng(blob, finalMime);
        if (pngBlob) {
          blob = pngBlob;
          finalMime = "image/png";
          finalSize = pngBlob.size;
          finalName = swapExtForMime(finalName, "image/png");
        }
      }
      return {
        ok: true,
        blob,
        name: finalName,
        type: finalMime,
        size: finalSize,
        sniffed: sniffed || (finalMime === "image/png" ? "image/png" : ""),
        synthetic: isSyntheticClipImg(file),
        file,
      };
    }, (err) => ({ ok: false, reason: "unreadable", err, file }));
  }
  const CLIP_IMG_TYPES = ["image/png", "image/jpeg", "image/webp", "image/gif"];
  async function readClipboardBitmapFallback(baseName) {
    if (typeof navigator === "undefined" || typeof navigator.clipboard?.read !== "function") return null;
    if (window.isSecureContext === false) return null;
    try {
      const items = await navigator.clipboard.read();
      for (const item of items || []) {
        const types = Array.isArray(item?.types) ? item.types : [];
        const imgTypes = [
          ...CLIP_IMG_TYPES.filter((t) => types.includes(t)),
          ...types.filter((t) => typeof t === "string" && t.startsWith("image/") && !CLIP_IMG_TYPES.includes(t)),
        ];
        if (typeof item?.getType !== "function") continue;
        for (const match of imgTypes) {
          try {
            const raw = await item.getType(match);
            if (!raw) continue;
            const buf = typeof raw.arrayBuffer === "function" ? await raw.arrayBuffer() : null;
            const byteLen = buf ? buf.byteLength : (raw.size || 0);
            if (!byteLen || byteLen > MAX_UPLOAD_BYTES) continue;
            const sniffed = buf ? sniffImageMime(buf) : "";
            let finalMime = sniffed || raw.type || match;
            let blob = buf && typeof Blob === "function" ? new Blob([buf], { type: finalMime }) : raw;
            let finalSize = byteLen;
            if (/^image\/(tiff|bmp)$/i.test(finalMime)) {
              const pngBlob = await maybeTranscodeToPng(blob, finalMime);
              if (pngBlob) {
                blob = pngBlob;
                finalMime = "image/png";
                finalSize = pngBlob.size;
              }
            }
            return {
              ok: true,
              blob,
              name: swapExtForMime(baseName || tx("up.pastedImgPng", "粘贴的图片.png"), finalMime),
              type: finalMime,
              size: finalSize,
              sniffed: sniffed || finalMime,
              synthetic: true,
            };
          } catch {}
        }
        if (types.includes("text/html")) {
          try {
            const htmlBlob = await item.getType("text/html");
            const htmlStr = typeof htmlBlob?.text === "function" ? await htmlBlob.text() : "";
            const htmlImgs = extractHtmlDataImages(htmlStr);
            if (htmlImgs.length) {
              const h = htmlImgs[0];
              return { ok: true, ...h, name: swapExtForMime(baseName || h.name, h.type), synthetic: true };
            }
          } catch {}
        }
      }
    } catch {}
    return null;
  }
  function readFailInfo(source, isImg) {
    if (source === "paste") {
      if (isImg && typeof window !== "undefined" && window.isSecureContext === false) {
        return {
          msg: tx("up.staleHttpImg", "剪贴板里的图片已失效（当前为非加密 HTTP，浏览器禁止读取剪贴板位图；请改用本机地址/HTTPS，或直接拖入/选择文件）"),
        tag: tx("up.staleTag", "已失效"),
        };
      }
      return {
        msg: isImg
          ? tx("up.staleImg", "剪贴板里的图片已失效，请重新复制或直接拖入/选择文件")
          : tx("up.staleFile", "剪贴板里的文件已失效，请重新复制或直接拖入/选择文件"),
        tag: tx("up.staleTag", "已失效"),
      };
    }
    return {
      msg: isImg
          ? tx("up.unreadableImg", "无法读取这张图片，可能已被移动或权限受限，请重新选择")
          : tx("up.unreadableFile", "无法读取这个文件，可能已被移动或权限受限，请重新选择"),
        tag: tx("up.readFailTag", "读取失败"),
    };
  }
  function isMachineOnline(id) {
    const mid = String(id || "").trim();
    if (!mid) return true;
    const ms = state.machines || [];
    if (!ms.length) return true;
    const m = ms.find((x) => x.id === mid);
    if (!m) return false;
    return m.local ? !!state.ok : !!m.online;
  }
  function machineOfflineLabel(id) {
    const mid = String(id || "").trim();
    const m = (state.machines || []).find((x) => x.id === mid);
    return (m ? machineDisplay(m) : mid) || mid;
  }
  function isOfflineMachineUploadResp(res) {
    if (!res || res.status !== 503) return false;
    const d = res.data || {};
    if (d.code === "machine_offline") return true;
    const err = String(d.error || "");
    return /未连上\s*Hub|这台电脑现在不在线|machine.*not connected|node offline/i.test(err);
  }
  function friendlyUploadError(err, status, serverErr, hub, serverData = null) {
    // The Hub away: as the browser puts it, for an upload doesn't go on by itself once it is back.
    const raw = err?.hubLost || serverData?.code === "hub_unreachable" ? "failed to fetch" : String(serverErr || err?.message || "").trim();
    const hasCJK = /[\u4e00-\u9fff]/.test(raw);
    if (status === 413) return { msg: tx("up.tooBig", "文件太大了（最多 25 MB）"), tag: tx("up.tooBigTag", "过大"), retryable: false };
    if (status === 401 || status === 403) {
      return {
        msg: hub ? tx("up.hubAuthLost", "{hub} 登录已失效，请在「设备」里重新连接", { hub: hub.name }) : tx("up.authLost", "登录已失效，请刷新页面后重试"),
        tag: tx("up.failTag", "失败"),
        retryable: false,
      };
    }
    if (status === 503 && (serverData?.code === "machine_offline" || /未连上\s*Hub|这台电脑现在不在线/i.test(raw))) {
      const mName = machineOfflineLabel(serverData?.machine || "");
      if (mName) {
        return {
          msg: tx("up.machineOffline", "所选执行机器 {machine} 未连上 Hub（可切换机器或检查该机 calico node）", { machine: mName }),
          tag: tx("up.failTag", "失败"),
          retryable: true,
        };
      }
    }
    if (hasCJK) return { msg: raw, tag: tx("up.failTag", "失败"), retryable: true };
    if (status === 408 || status === 504) return { msg: tx("up.timeout", "上传超时，请点重试"), tag: tx("up.timeoutTag", "超时"), retryable: true };
    if (status === 502 || status === 503) return { msg: tx("up.unavailable", "服务正在重启或暂时不可用，请稍后重试"), tag: tx("up.failTag", "失败"), retryable: true };
    if (status >= 500) return { msg: tx("up.serverErr", "服务暂时出错了，请稍后重试"), tag: tx("up.failTag", "失败"), retryable: true };
    if (status >= 400) return { msg: tx("up.rejected", "上传请求被拒绝，请重试"), tag: tx("up.failTag", "失败"), retryable: true };
    if (typeof navigator !== "undefined" && navigator.onLine === false) {
      return { msg: tx("up.offline", "网络已断开，连上网络后点重试"), tag: tx("up.offlineTag", "断网"), retryable: true };
    }
    if (err?.name === "AbortError" || /timeout|timed out/i.test(raw)) {
      return { msg: tx("up.timeout", "上传超时，请点重试"), tag: tx("up.timeoutTag", "超时"), retryable: true };
    }
    if (/failed to fetch|load failed|networkerror|network request failed|fetch failed|err_|net::/i.test(raw)) {
      return { msg: tx("up.netInterrupted", "网络中断或服务正在重启，请点重试"), tag: tx("up.failTag", "失败"), retryable: true };
    }
    return { msg: tx("up.failed", "上传失败，请稍后重试"), tag: tx("up.failTag", "失败"), retryable: true };
  }
  const fileErrHint = (files) => files.some((f) => f.err && f.retryable && f.blob)
    ? tx("up.pendingRetry", "有附件没传上去，点重试或移除后再发")
    : tx("up.pendingRemove", "有附件没传上去，移除后再发");

  const hasDragFiles = (dt) => {
    const t = dt?.types;
    if (!t) return false;
    return typeof t.includes === "function" ? t.includes("Files") : Array.from(t).includes("Files");
  };
  function seedUploadedThumbs(files) {
    for (const f of files || []) {
      if (f?.path && f.isImage && f.blob && !f.thumbFailed && !isUnpreviewableImage(f.mime) && !thumbs.has(f.path)) {
        try {
          const u = URL.createObjectURL(f.blob);
          thumbs.set(f.path, u);
          thumbMeta.set(f.path, { size: f.size || 0, machine: f.machine || "", path: f.path });
          invalidateMdCacheForImage(f.path);
          for (const el of document.querySelectorAll(".thumb[data-img] img:not([src])")) {
            if (el.parentElement?.dataset?.img === f.path) {
              applyThumbSrc(el, u, f.path);
              el.parentElement.classList.remove("broken");
            }
          }
        } catch {}
      }
    }
  }

  let fileChipSeq = 0;
  function xhrUploadOnce(url, blob, { hub = null, onProgress = null, onUploadLoad = null, setAbort = null } = {}) {
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      let done = false;
      const finish = (fn, val) => {
        if (done) return;
        done = true;
        setAbort?.(null);
        fn(val);
      };
      setAbort?.({
        abort() {
          if (done) return;
          try { xhr.abort(); } catch {}
          const err = new Error("aborted");
          err.name = "AbortError";
          err.aborted = true;
          finish(reject, err);
        },
      });
      xhr.open("POST", url, true);
      xhr.withCredentials = !hub;
      if (hub) xhr.setRequestHeader("Authorization", "Bearer " + hub.token);
      if (xhr.upload) {
        xhr.upload.onprogress = (ev) => {
          if (done || !onProgress) return;
          onProgress(ev);
        };
        xhr.upload.onload = () => {
          if (done || !onUploadLoad) return;
          onUploadLoad();
        };
      }
      xhr.onload = () => {
        const status = xhr.status || 0;
        if (status === 0) {
          finish(reject, new TypeError("NetworkError"));
          return;
        }
        let data = {};
        if (xhr.responseText) {
          try { data = JSON.parse(xhr.responseText); } catch {}
        }
        finish(resolve, {
          ok: status >= 200 && status < 300,
          status,
          statusText: xhr.statusText || "",
          headers: { get: (k) => (typeof xhr.getResponseHeader === "function" ? xhr.getResponseHeader(k) : null) },
          data,
        });
      };
      xhr.onerror = () => finish(reject, new TypeError("NetworkError"));
      xhr.ontimeout = () => {
        const err = new Error("timeout");
        err.name = "AbortError";
        finish(reject, err);
      };
      xhr.onabort = () => {
        const err = new Error("aborted");
        err.name = "AbortError";
        err.aborted = true;
        finish(reject, err);
      };
      try {
        xhr.send(blob);
      } catch (err) {
        finish(reject, err);
      }
    });
  }
  async function authUpload(up, blob, opts = {}) {
    if (typeof XMLHttpRequest !== "function") {
      const ctrl = typeof AbortController === "function" ? new AbortController() : null;
      opts.setAbort?.(ctrl);
      const init = {
        method: "POST",
        body: blob,
        credentials: up.hub ? "omit" : "same-origin",
        headers: up.hub ? { Authorization: "Bearer " + up.hub.token } : {},
      };
      if (ctrl) init.signal = ctrl.signal;
      try {
        const res = await authFetch(up.url, init, !!up.hub);
        const data = await res.json().catch(() => ({}));
        return { ok: !!res.ok, status: res.status || 0, statusText: res.statusText || "", data };
      } finally {
        opts.setAbort?.(null);
      }
    }
    let res = await xhrUploadOnce(up.url, blob, { ...opts, hub: up.hub });
    if (!up.hub && res.status === 401 && !opts.isAborted?.()) {
      if (!isLocalAuth401(res, res.data)) throw gatewayAuthError(res);
      const st = await restoreSessionState();
      if (st === "ok") {
        opts.onReset?.();
        res = await xhrUploadOnce(up.url, blob, { ...opts, hub: up.hub });
        if (res.status === 401 && !isLocalAuth401(res, res.data)) throw gatewayAuthError(res);
      } else if (st === "transient") throw signInLost();
    }
    if (!up.hub && ((res.status === 401 && isLocalAuth401(res, res.data)) || (res.status === 403 && isLocalAuth403(res, res.data)))) {
      clearSnapCache();
    }
    return res;
  }

  function parseSafePastedHttpUrl(rawHref) {
    const cleaned = String(rawHref || "").replace(/[\u0000-\u001f\u007f]+/g, "").trim();
    if (!/^https?:\/\/[^\/\s]/i.test(cleaned)) return null;
    let parsed;
    try {
      parsed = new URL(cleaned);
    } catch {
      return null;
    }
    if ((parsed.protocol !== "http:" && parsed.protocol !== "https:") || !parsed.hostname) return null;
    return { raw: cleaned, parsed };
  }
  function encodeMarkdownUrl(url) {
    const s = String(url || "").replace(/[\s<>"]/g, (ch) => (ch === " " ? "%20" : encodeURIComponent(ch)));
    const openStack = [];
    const bad = new Set();
    for (let i = 0; i < s.length; i++) {
      const ch = s[i];
      if (ch === "(") openStack.push(i);
      else if (ch === ")") {
        if (openStack.length) openStack.pop();
        else bad.add(i);
      }
    }
    for (let i = 0; i < openStack.length; i++) bad.add(openStack[i]);
    if (!bad.size) return s;
    let out = "";
    for (let i = 0; i < s.length; i++) {
      out += bad.has(i) ? (s[i] === "(" ? "%28" : "%29") : s[i];
    }
    return out;
  }
  function stripPastedZeroWidth(s) {
    let out = String(s || "").replace(/[\u200B\u200C\u2060\uFEFF]/g, "");
    if (!out.includes("\u200D")) return out;
    const cps = [...out];
    const kept = [];
    const isEmojiCp = (cp) => {
      const v = cp ? cp.codePointAt(0) : 0;
      return v >= 0x2600 && (v <= 0x27BF || v >= 0x1F000 || v === 0xFE0F);
    };
    for (let i = 0; i < cps.length; i++) {
      if (cps[i] === "\u200D" && !(isEmojiCp(cps[i - 1]) && isEmojiCp(cps[i + 1]))) continue;
      kept.push(cps[i]);
    }
    return kept.join("");
  }
  function isLabelEquivalentToUrl(label, rawHref, parsedUrl) {
    const l = String(label || "").trim();
    const h = String(rawHref || "").trim();
    if (!l || !h) return false;
    if (l === h) return true;
    const stripSlash = (x) => x.replace(/\/+$/, "");
    if (stripSlash(l) === stripSlash(h)) return true;
    if (parsedUrl) {
      try {
        const lu = new URL(l);
        if (lu.href === parsedUrl.href || stripSlash(lu.href) === stripSlash(parsedUrl.href)) return true;
      } catch {}
    }
    return false;
  }
  function extractPastedRichLinks(html, plain) {
    const rawHtml = String(html || "");
    if (!rawHtml || !/<a\b/i.test(rawHtml) || typeof DOMParser !== "function") return null;
    let doc;
    try {
      doc = new DOMParser().parseFromString(rawHtml, "text/html");
    } catch {
      return null;
    }
    if (!doc || !doc.body) return null;

    const skipTags = new Set(["IMG", "SVG", "SCRIPT", "STYLE", "NOSCRIPT", "TEMPLATE", "HEAD", "META", "LINK", "TITLE", "IFRAME", "OBJECT", "EMBED"]);
    const blockTags = new Set(["BODY", "P", "DIV", "LI", "UL", "OL", "BLOCKQUOTE", "H1", "H2", "H3", "H4", "H5", "H6", "TR", "TABLE", "THEAD", "TBODY", "TFOOT", "SECTION", "ARTICLE", "HEADER", "FOOTER", "MAIN", "NAV", "ASIDE", "PRE", "HR", "DT", "DD", "DL", "FIGURE", "FIGCAPTION"]);
    const cellTags = new Set(["TD", "TH"]);

    const nextNonCommentSibling = (node) => {
      const parent = node?.parentNode;
      const kids = parent?.childNodes;
      if (!kids || !kids.length) return null;
      let found = false;
      for (let i = 0; i < kids.length; i++) {
        if (!found) {
          if (kids[i] === node) found = true;
          continue;
        }
        if (kids[i]?.nodeType !== 8) return kids[i];
      }
      return null;
    };

    const extractAnchorRawText = (anchorEl) => {
      let buf = "";
      const walkInner = (node) => {
        if (!node) return;
        if (node.nodeType === 3) {
          buf += node.nodeValue || "";
          return;
        }
        if (node.nodeType !== 1) return;
        const tag = String(node.tagName || "").toUpperCase();
        if (skipTags.has(tag)) return;
        if (tag === "BR") {
          buf += " ";
          return;
        }
        const isBlk = blockTags.has(tag);
        if (isBlk && buf && !/[\s\u00A0]$/.test(buf)) buf += " ";
        const kids = node.childNodes || [];
        for (let i = 0; i < kids.length; i++) walkInner(kids[i]);
        if (isBlk && buf && !/[\s\u00A0]$/.test(buf)) buf += " ";
      };
      const kids = anchorEl.childNodes || [];
      for (let i = 0; i < kids.length; i++) walkInner(kids[i]);
      return buf;
    };

    let out = "";
    let pendingBreak = false;
    let pendingCellTab = false;
    let afterLinkTrailSpace = false;
    const validLinks = [];

    const flushSeparators = () => {
      if (pendingBreak && out) {
        out += "\n";
        pendingBreak = false;
        pendingCellTab = false;
        afterLinkTrailSpace = false;
      } else if (pendingCellTab && out && !out.endsWith("\n")) {
        out += "\t";
        pendingCellTab = false;
        afterLinkTrailSpace = false;
      }
    };

    const walk = (node, inPre) => {
      if (!node) return;
      if (node.nodeType === 3) {
        let text = String(node.nodeValue || "").replace(/\r\n?/g, "\n");
        if (!text) return;
        if (inPre) {
          flushSeparators();
          out += text;
          afterLinkTrailSpace = false;
          return;
        }
        text = text.replace(/\u00A0/g, " ").replace(/[\u200B\uFEFF]/g, "");
        if (!text) return;
        const parentTag = String(node.parentNode?.tagName || "").toUpperCase();
        const nextSib = nextNonCommentSibling(node);
        const nextTag = nextSib?.nodeType === 1 ? String(nextSib.tagName || "").toUpperCase() : "";
        const atBlockStart = !out || out.endsWith("\n") || pendingBreak;
        const atBlockEnd = blockTags.has(nextTag) || (!nextSib && blockTags.has(parentTag));
        if (/^[\t\n ]+$/.test(text) && text.includes("\n")) {
          if (atBlockStart || atBlockEnd) return;
          text = " ";
        } else if (text.includes("\n")) {
          if (atBlockStart) text = text.replace(/^\n[\t ]*/, "");
          if (atBlockEnd) text = text.replace(/\n[\t ]*$/, "");
          if (!text) return;
        }
        if (afterLinkTrailSpace && text.startsWith(" ")) {
          text = text.slice(1);
          afterLinkTrailSpace = false;
          if (!text) return;
        }
        flushSeparators();
        out += text;
        afterLinkTrailSpace = false;
        return;
      }
      if (node.nodeType !== 1) return;
      const tag = String(node.tagName || "").toUpperCase();
      if (skipTags.has(tag)) return;
      if (tag === "BR") {
        flushSeparators();
        out += "\n";
        pendingBreak = false;
        afterLinkTrailSpace = false;
        return;
      }
      if (tag === "A" && !inPre) {
        const cleanedText = stripPastedZeroWidth(extractAnchorRawText(node)).replace(/[\u00A0\r\n\t ]+/g, " ");
        const label = cleanedText.trim();
        if (!label) return;
        const lead = cleanedText.startsWith(" ") ? " " : "";
        const trail = cleanedText.endsWith(" ") && cleanedText.length > 1 ? " " : "";
        const urlInfo = parseSafePastedHttpUrl(node.getAttribute?.("href") || "");
        flushSeparators();
        if (lead && !out.endsWith(" ") && !out.endsWith("\n")) out += lead;
        if (!urlInfo) {
          out += label;
        } else {
          const encodedHref = encodeMarkdownUrl(urlInfo.raw);
          validLinks.push({ raw: urlInfo.raw, encoded: encodedHref, parsedHref: urlInfo.parsed.href, parsed: urlInfo.parsed });
          if (isLabelEquivalentToUrl(label, urlInfo.raw, urlInfo.parsed)) {
            out += encodedHref;
          } else {
            const escapedLabel = label.replace(/([\[\]])/g, "\\$1");
            out += `[${escapedLabel}](${encodedHref})`;
          }
        }
        if (trail) {
          out += trail;
          afterLinkTrailSpace = true;
        } else {
          afterLinkTrailSpace = false;
        }
        return;
      }
      const isPre = inPre || tag === "PRE";
      const isBlock = blockTags.has(tag) && node !== doc.body;
      const isCell = cellTags.has(tag);
      if (isBlock && out && !out.endsWith("\n")) pendingBreak = true;
      const kids = node.childNodes || [];
      for (let i = 0; i < kids.length; i++) walk(kids[i], isPre);
      if (isBlock && out && !out.endsWith("\n")) pendingBreak = true;
      else if (isCell && out && !out.endsWith("\n")) pendingCellTab = true;
    };

    const rootKids = doc.body.childNodes || [];
    for (let i = 0; i < rootKids.length; i++) walk(rootKids[i], false);

    if (!validLinks.length || !out) return null;
    const plainStr = String(plain || "");
    if (plainStr) {
      const urlCharRe = /[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=-]/;
      const isInPlain = (item) => {
        if (plainStr.includes(item.raw) || plainStr.includes(item.encoded) || (item.parsedHref && plainStr.includes(item.parsedHref))) return true;
        if (item.raw.endsWith("/") && item.parsed.pathname === "/" && !item.parsed.search && !item.parsed.hash) {
          const noTrail = item.raw.slice(0, -1);
          let idx = plainStr.indexOf(noTrail);
          while (idx >= 0) {
            const nextCh = plainStr[idx + noTrail.length] || "";
            if (!nextCh || !urlCharRe.test(nextCh)) return true;
            idx = plainStr.indexOf(noTrail, idx + 1);
          }
        }
        return false;
      };
      if (validLinks.every(isInPlain)) return null;
    }
    return out;
  }
  function insertPastedText(ta, text) {
    if (ta?.insertText) return ta.insertText(String(text ?? "")); // composerEditor
    if (!ta || ta.readOnly || ta.disabled) return false;
    const converted = String(text ?? "");
    const before = String(ta.value ?? "");
    const start = typeof ta.selectionStart === "number" ? ta.selectionStart : before.length;
    const end = typeof ta.selectionEnd === "number" ? ta.selectionEnd : start;
    const expected = before.slice(0, start) + converted + before.slice(end);
    if (typeof document !== "undefined" && typeof document.execCommand === "function") {
      try {
        if (document.activeElement !== ta && typeof ta.focus === "function") {
          ta.focus({ preventScroll: true });
        }
        if (!document.activeElement || document.activeElement === ta) {
          const ok = document.execCommand("insertText", false, converted);
          if (ok && String(ta.value ?? "") === expected) return true;
        }
      } catch {}
    }
    if (typeof ta.setRangeText === "function") {
      ta.setRangeText(converted, start, end, "end");
    } else {
      ta.value = expected;
      const caret = start + converted.length;
      try { ta.setSelectionRange?.(caret, caret); } catch {}
    }
    try {
      ta.dispatchEvent?.(new Event("input", { bubbles: true }));
    } catch {}
    return true;
  }
  function replaceUserMarkdownLinks(escaped, keep) {
    if (!escaped || !escaped.includes("](")) return escaped;
    let out = "";
    const n = escaped.length;
    for (let i = 0; i < n; ) {
      if (escaped[i] === "[") {
        let j = i + 1;
        let closeBracket = -1;
        while (j < n) {
          const ch = escaped[j];
          if (ch === "\n" || ch === "\r" || ch === "\u0001") break;
          if (ch === "\\" && j + 1 < n && (escaped[j + 1] === "[" || escaped[j + 1] === "]")) {
            j += 2;
            continue;
          }
          if (ch === "[") break;
          if (ch === "]") {
            closeBracket = j;
            break;
          }
          j++;
        }
        if (closeBracket > i + 1 && closeBracket + 1 < n && escaped[closeBracket + 1] === "(") {
          let k = closeBracket + 2;
          let depth = 1;
          let closeParen = -1;
          while (k < n) {
            const ch = escaped[k];
            if (ch === "\n" || ch === "\r" || ch === " " || ch === "\t" || ch === "\u0001") break;
            if (ch === "(") depth++;
            else if (ch === ")") {
              depth--;
              if (depth === 0) {
                closeParen = k;
                break;
              }
            }
            k++;
          }
          if (closeParen > closeBracket + 2) {
            const rawUrlEsc = escaped.slice(closeBracket + 2, closeParen);
            const rawUrl = unesc(rawUrlEsc).replace(/[\u0000-\u001f\u007f]+/g, "").trim();
            if (/^#(e\d+)$/.test(rawUrl) && !(i > 0 && escaped[i - 1] === "!")) {
              const rawLabelEsc = escaped.slice(i + 1, closeBracket);
              const labelRaw = unesc(rawLabelEsc).replace(/\\([\[\]])/g, "$1").trim();
              if (labelRaw && labelRaw.length <= 40) {
                out += keep(renderInlineCitePill(labelRaw, rawUrl.slice(1)));
                i = closeParen + 1;
                continue;
              }
            }
            if (isRefTarget(rawUrl) && !(i > 0 && escaped[i - 1] === "!")) {
              const labelRaw = unesc(escaped.slice(i + 1, closeBracket)).replace(/\\([\[\]])/g, "$1").trim();
              if (labelRaw && labelRaw.length <= 80) {
                out += keep(renderRefPill(labelRaw, rawUrl));
                i = closeParen + 1;
                continue;
              }
            }
            const urlInfo = (!/[\s<>"]/.test(rawUrl) ? parseSafePastedHttpUrl(rawUrl) : null);
            if (urlInfo && !isNonUrlLocalHost(urlInfo.parsed.hostname)) {
              const rawLabelEsc = escaped.slice(i + 1, closeBracket);
              const labelRaw = unesc(rawLabelEsc).replace(/\\([\[\]])/g, "$1");
              if (labelRaw.trim()) {
                if (isLabelEquivalentToUrl(labelRaw, urlInfo.raw, urlInfo.parsed)) {
                  const ent = parseGitEntityUrl(urlInfo.raw);
                  if (ent) {
                    out += keep(renderGitEntityPill(urlInfo.raw, ent));
                    i = closeParen + 1;
                    continue;
                  }
                }
                const eu = esc(urlInfo.raw);
                out += keep(`<a class="url" href="${eu}" target="_blank" rel="noopener noreferrer" title="${eu}">${esc(labelRaw)}</a>`);
                i = closeParen + 1;
                continue;
              }
            }
          }
        }
      }
      out += escaped[i];
      i++;
    }
    return out;
  }

  // Upload URL for bindFiles: only the chosen machine's trailing "!hub" (exact key) picks a linked Hub; a "!x" in the
  // file name is left alone. A machine tagged for a Hub no longer linked fails instead of going to this Hub.
  function uploadReq(name, mach) {
    const bang = mach ? mach.lastIndexOf("!") : -1;
    const hub = bang >= 0 ? hubs.find((h) => h.key === mach.slice(bang + 1)) || null : null;
    if (bang >= 0 && !hub) throw new Error(tx("up.machineOffline", "所选执行机器 {machine} 未连上 Hub（可切换机器或检查该机 calico node）", { machine: mach }));
    const path = `/api/uploads?name=${encodeURIComponent(name)}${mach ? "&machine=" + encodeURIComponent(hub ? mach.slice(0, bang) : mach) : ""}`;
    return { url: (hub ? hub.url : "") + path, hub };
  }

  function bindFiles(form, machine, opts = {}) {
    const box = $(".files", form), picker = $('input[type="file"]', form);
    if (!box || !picker) return;
    form._files = [];
    // The window that started an upload must stay alive even after the draft moves to another editor.
    const uploads = form._uploads = new Map();
    const trackUpload = (f, job, original) => new Promise((resolve, reject) => {
      // Sign-out takes the frame away even while reading a file. Release existing waiters and
      // leave a retryable chip wherever the draft now lives, including in the other window.
      uploads.set(f, () => {
        if (f.removed || !f.uploading || f.path) return;
        try { f.abort?.abort(); } catch {}
        if (!f.blob && original?.size <= MAX_UPLOAD_BYTES) f.blob = original;
        Object.assign(f, { abort: null, done: null, uploading: false, phase: "error",
          retryable: !!f.blob, err: tx("up.failed", "上传失败，请稍后重试") });
        resolve();
      });
      job.then(resolve, reject);
    }).finally(() => uploads.delete(f));
    const iconFor = (f) => (f.isImage ? IMG_SVG : VIDEO_EXT.test(f.name || "") || (f.mime || "").startsWith("video/") ? VIDEO_SVG : FILE_SVG);
    const uploadLabelOf = (f) => {
      if (f.err) return f.errTag || tx("up.failTag", "失败");
      if (f.path) return f.size == null ? "" : fmtSize(f.size);
      if (f.phase === "processing") return tx("up.processing", "处理中…");
      if (f.determinate) return `${f.pct}%`;
      return tx("up.uploading", "上传中");
    };
    const uploadTipOf = (f) => {
      if (f.err) return f.err;
      if (f.path) return f.path;
      if (f.phase === "processing") return tx("up.processingTip", "已传完，正在等待服务端保存…");
      if (f.determinate) return tx("up.uploadingPct", "上传中 {pct}%", { pct: f.pct });
      return tx("up.uploadingEllipsis", "上传中…");
    };
    const progressScaleOf = (f) => {
      if (f.phase === "processing") return 1;
      if (!f.determinate) return 0;
      return Math.max(0, Math.min(1, Math.round((f.progress || 0) * 1000) / 1000));
    };
    const draw = () => {
      box.hidden = !form._files.length;
      box.innerHTML = form._files.map((f, i) => {
        const busy = !f.err && !f.path;
        const isProc = busy && f.phase === "processing";
        const cls = f.err ? "err" : busy ? (isProc ? "busy is-proc" : "busy") : "";
        const tip = uploadTipOf(f);
        const status = uploadLabelOf(f);
        const media = (f.thumb && !f.thumbFailed)
          ? draftImgButton(f, `<img class="fi-thumb" src="${f.thumb}" alt="" data-fi="${i}">`)
          : iconFor(f);
        const retryBtn = (f.err && f.retryable && f.blob)
          ? `<button type="button" class="retry" data-retry="${i}" title="${esc(tx("up.retryTitle", "重新上传"))}" aria-label="${esc(tx("up.retryAria", "重新上传 {name}", { name: f.name }))}">${esc(tx("common.retry", "重试"))}</button>`
          : "";
        const rmTitle = busy ? tx("up.cancelTitle", "取消上传") : tx("common.remove", "移除");
        const rmAria = busy
          ? tx("up.cancelAria", "取消上传 {name}", { name: f.name })
          : tx("up.removeAria", "移除 {name}", { name: f.name });
        let progHtml = "";
        if (busy) {
          const det = !!f.determinate;
          const scale = progressScaleOf(f);
          const pCls = isProc ? "fi-prog is-proc" : det ? "fi-prog" : "fi-prog is-indet";
          const ariaNow = (det || isProc) ? ` aria-valuenow="${isProc ? 100 : f.pct}"` : "";
          const fillStyle = (det || isProc) ? ` style="transform:scaleX(${scale})"` : "";
          progHtml = `<span class="${pCls}" role="progressbar" aria-valuemin="0" aria-valuemax="100"${ariaNow} aria-label="${esc(tip)}"><span class="fi-prog-fill"${fillStyle}></span></span>`;
          f._paintKey = `${f.phase}|${det ? 1 : 0}|${scale}|${status}`;
        } else {
          f._paintKey = "";
        }
        return `<span class="file${cls ? " " + cls : ""}" data-fid="${esc(f.id)}" title="${esc(tip)}">${media}<span class="fn">${esc(f.name)}</span><span class="fs">${esc(status)}</span>${retryBtn}<button type="button" class="rm" data-rm="${i}" title="${esc(rmTitle)}" aria-label="${esc(rmAria)}">×</button>${progHtml}</span>`;
      }).join("");
      opts.onChange?.(form._files);
    };
    const patchProgress = (f) => {
      if (f.removed || !f.uploading) return;
      const label = uploadLabelOf(f);
      const scale = progressScaleOf(f);
      const phase = f.phase;
      const det = !!f.determinate;
      const paintKey = `${phase}|${det ? 1 : 0}|${scale}|${label}`;
      if (f._paintKey === paintKey) return;
      f._paintKey = paintKey;
      const chip = box.querySelector?.(`.file[data-fid="${f.id}"]`);
      if (chip && chip.dataset?.fid === f.id) {
        const tip = uploadTipOf(f);
        chip.title = tip;
        chip.classList?.toggle?.("is-proc", phase === "processing");
        const fsEl = chip.querySelector?.(".fs");
        if (fsEl && fsEl.textContent !== label) fsEl.textContent = label;
        const progEl = chip.querySelector?.(".fi-prog");
        if (progEl) {
          progEl.classList?.toggle?.("is-indet", !det && phase !== "processing");
          progEl.classList?.toggle?.("is-proc", phase === "processing");
          progEl.setAttribute?.("aria-label", tip);
          if (det || phase === "processing") {
            progEl.setAttribute?.("aria-valuenow", String(phase === "processing" ? 100 : f.pct));
          } else {
            progEl.removeAttribute?.("aria-valuenow");
          }
        }
        const fillEl = chip.querySelector?.(".fi-prog-fill");
        if (fillEl?.style) {
          if (det || phase === "processing") fillEl.style.transform = `scaleX(${scale})`;
          else fillEl.style.transform = "";
        }
        return;
      }
      // A file off screen (sending, or another session's draft) must not redraw the shown chips every tick.
      if (form._files.includes(f)) draw();
    };
    let lastOfflineFallbackToastAt = 0;
    const notifyOfflineFallback = (offlineId) => {
      const now = Date.now();
      if (now - lastOfflineFallbackToastAt < 1800) return;
      lastOfflineFallbackToastAt = now;
      toast(tx("up.offlineFallbackHub", "{machine} 当前离线，附件已暂存到 Hub 本机", { machine: machineOfflineLabel(offlineId) }));
    };
    const uploadEntry = async (f, target = machine()) => {
      if (f.removed || !f.blob) return;
      f.uploading = true;
      f.phase = "uploading";
      f.progress = 0;
      f.pct = 0;
      f.determinate = false;
      f._paintKey = "";
      f.err = "";
      f.errTag = "";
      f.retryable = false;
      draw();
      let m = target || "";
      let fellBackFrom = "";
      if (opts.fallbackToHubOnOffline && m && !isMachineOnline(m)) {
        fellBackFrom = m;
        m = "";
      }
      let activeAbort = null;
      const setAbort = (handle) => {
        activeAbort = handle;
        f.abort = handle;
      };
      const sendTo = async (targetMach) => {
        f.machine = targetMach || "";
        const up = uploadReq(f.name, targetMach);
        const res = await authUpload(up, f.blob, {
          setAbort,
          isAborted: () => !!f.removed,
          onReset: () => {
            if (f.removed) return;
            f.phase = "uploading";
            f.progress = 0;
            f.pct = 0;
            f.determinate = false;
            patchProgress(f);
          },
          onProgress: (ev) => {
            if (f.removed) return;
            const loaded = Number(ev?.loaded) || 0;
            const total = (ev?.lengthComputable && ev.total > 0)
              ? Number(ev.total)
              : (f.size > 0 && loaded <= f.size * 1.1 ? f.size : 0);
            if (total > 0) {
              const raw = Math.max(0, Math.min(1, loaded / total));
              f.determinate = true;
              if (raw >= 1) {
                f.progress = 1;
                f.pct = 99;
                f.phase = "processing";
              } else {
                f.progress = raw;
                f.pct = Math.min(99, Math.max(0, Math.round(raw * 100)));
                f.phase = "uploading";
              }
            } else {
              f.determinate = false;
              f.phase = "uploading";
            }
            patchProgress(f);
          },
          onUploadLoad: () => {
            if (f.removed || f.path || f.err) return;
            f.determinate = true;
            f.progress = 1;
            f.pct = 99;
            f.phase = "processing";
            patchProgress(f);
          },
        });
        return { up, res };
      };
      try {
        let { up, res } = await sendTo(m);
        if (f.removed) return;
        if (opts.fallbackToHubOnOffline && m && !res.ok && isOfflineMachineUploadResp(res)) {
          fellBackFrom = m;
          m = "";
          ({ up, res } = await sendTo(""));
          if (f.removed) return;
        }
        if (res.status === 401 && !up.hub) {
          const info = friendlyUploadError(null, 401, res.data?.error || res.statusText, up.hub, res.data);
          f.err = info.msg;
          f.errTag = info.tag;
          f.retryable = false;
          f.phase = "error";
          showLogin();
          return;
        }
        const d = res.data || {};
        if (!res.ok) {
          const info = friendlyUploadError(null, res.status, d.error || res.statusText, up.hub, d);
          if (!f.removed) {
            f.err = info.msg;
            f.errTag = info.tag;
            f.retryable = info.retryable && !!f.blob;
            f.phase = "error";
            toast(`${shortFileName(f.name)}：${f.err}`, "attn");
          }
          return;
        }
        if (!f.removed) {
          f.path = d.path;
          f.progress = 1;
          f.pct = 100;
          f.phase = "done";
          if (typeof d.size === "number" && d.size > 0) f.size = d.size;
          if (f.path && Number(d.w) > 0 && Number(d.h) > 0 && !thumbDims.has(f.path)) {
            thumbDims.set(f.path, { w: Number(d.w), h: Number(d.h) });
          }
          if (f.isImage && f.path && f.blob && !thumbs.get(f.path)) {
            try {
              thumbs.set(f.path, URL.createObjectURL(f.blob));
            } catch {}
          }
          if (fellBackFrom) notifyOfflineFallback(fellBackFrom);
        }
      } catch (err) {
        if (f.removed || err?.aborted) return;
        const info = friendlyUploadError(err, 0, "", false);
        f.err = info.msg;
        f.errTag = info.tag;
        f.retryable = info.retryable && !!f.blob;
        f.phase = "error";
        toast(`${shortFileName(f.name)}：${f.err}`, "attn");
      } finally {
        if (f.abort === activeAbort) f.abort = null;
        f.uploading = false;
        if (!f.removed) draw();
      }
    };
    // pinMachine: the upload goes to the machine chosen when the file was added, not when reading it finishes.
    const pinned = () => (opts.pinMachine ? machine() : undefined);
    // list: the draft the files were added to, which stays theirs even if the composer has switched drafts since.
    const addEntries = (entries, source = "pick", list = form._files, target = pinned()) => {
      let pasteClipReadUsed = false;
      for (const entry of entries) {
        const cands = entry.candidates || [];
        if (!cands.length) continue;
        // Read transient clipboard/drop file handles synchronously.
        const attempts = cands.map((c) => startReadCandidate(c, source));
        const primary = cands.find((c) => c.file && !isSyntheticClipImg(c.file))?.file
          || cands[0].file
          || cands[0].prebuilt;
        const primaryMime = guessMime(primary) || String(primary?._itemType || "").toLowerCase();
        const f = {
          id: "fi" + (++fileChipSeq),
          name: primary?.name || (isImageFile(primary) || primaryMime.startsWith("image/") ? tx("up.pastedImgPng", "粘贴的图片.png") : tx("up.file", "文件")),
          size: primary?.size || 0,
          isImage: isImageFile(primary) || primaryMime.startsWith("image/"),
          thumb: "",
          thumbFailed: false,
          blob: null,
          mime: primaryMime,
          machine: "",
          target,
          path: "",
          err: "",
          errTag: "",
          retryable: false,
          uploading: true,
          phase: "preparing",
          progress: 0,
          pct: 0,
          determinate: false,
          _paintKey: "",
          removed: false,
          abort: null,
        };
        f.done = trackUpload(f, (async () => {
          const results = await Promise.all(attempts);
          if (f.removed || !uploads.has(f)) return;
          // 1) Prefer readable clipboardData file items first.
          const goodFile = results.filter((r) => r.ok && !r.fromHtml);
          let winner = goodFile.find((r) => !r.synthetic && r.sniffed)
            || goodFile.find((r) => r.sniffed)
            || goodFile.find((r) => !r.synthetic && !isUnpreviewableImage(r.type))
            || goodFile[0];
          const tooBig = !winner && results.some((r) => r.reason === "too-large");
          // 2) Fallback to navigator.clipboard.read() bitmap.
          if (!winner && !tooBig && source === "paste" && f.isImage && !pasteClipReadUsed) {
            pasteClipReadUsed = true;
            winner = await readClipboardBitmapFallback(f.name);
            if (f.removed || !uploads.has(f)) return;
          }
          // 3) Final fallback: text/html data:image/ embedded bitmap.
          if (!winner && !tooBig) {
            winner = results.find((r) => r.ok && r.fromHtml) || null;
          }
          if (!winner) {
            const info = tooBig
              ? { msg: tx("up.tooBig", "文件太大了（最多 25 MB）"), tag: tx("up.tooBigTag", "过大") }
              : readFailInfo(source, f.isImage);
            f.err = info.msg;
            f.errTag = info.tag;
            f.retryable = false;
            f.uploading = false;
            toast(`${shortFileName(f.name)}：${f.err}`, "attn");
            draw();
            return;
          }
          f.blob = winner.blob;
          f.size = winner.size;
          f.mime = winner.type;
          f.isImage = (winner.type || "").startsWith("image/") || f.isImage;
          if (winner.synthetic && results.length > 1) {
            f.name = swapExtForMime(f.name, winner.type);
          } else if (winner.name) {
            f.name = winner.name;
          }
          if (f.isImage && !f.thumbFailed && !isUnpreviewableImage(f.mime)) {
            try { f.thumb = URL.createObjectURL(f.blob); } catch { f.thumb = ""; }
          }
          draw();
          await uploadEntry(f, f.target);
        })(), primary?.blob || primary);
        list.push(f);
      }
      draw();
    };
    const add = (list, source = "pick") => addEntries(list.map((file) => ({ candidates: [{ file }] })), source);
    $(".attach", form)?.addEventListener("click", (ev) => {
      ev?.preventDefault?.();
      try { picker.value = ""; } catch {}
      if (typeof picker.showPicker === "function") {
        try { picker.showPicker(); return; } catch {}
      }
      picker.click();
    });
    picker.addEventListener("change", () => {
      add([...picker.files], "pick");
      picker.value = "";
      if (document.activeElement === picker) picker.blur?.();
      reconcileMobileViewportAfterReturn({ afterExternalReturn: true });
    });
    picker.addEventListener("cancel", () => {
      if (document.activeElement === picker) picker.blur?.();
      reconcileMobileViewportAfterReturn({ afterExternalReturn: true });
    });
    box.addEventListener("error", (e) => {
      const img = e.target;
      if (!img || img.tagName !== "IMG") return;
      const idx = +(img.dataset?.fi ?? -1);
      const f = form._files[idx];
      if (f) {
        if (f.thumb) { try { URL.revokeObjectURL(f.thumb); } catch {} f.thumb = ""; }
        f.thumbFailed = true;
        draw();
      } else {
        const wrap = document.createElement("span");
        wrap.innerHTML = IMG_SVG;
        if (wrap.firstElementChild) img.replaceWith(wrap.firstElementChild);
      }
    }, true);
    box.addEventListener("click", (e) => {
      const viewBtn = e.target.closest?.("[data-draft-img]");
      if (viewBtn) {
        openDraftImages(form._files, viewBtn);
        return;
      }
      const retryBtn = e.target.closest?.("[data-retry]");
      if (retryBtn) {
        const f = form._files[+retryBtn.dataset.retry];
        if (!f || !f.blob || f.uploading) return;
        f.done = trackUpload(f, uploadEntry(f));
        return;
      }
      const rmBtn = e.target.closest?.("[data-rm]");
      if (!rmBtn) return;
      const [f] = form._files.splice(+rmBtn.dataset.rm, 1);
      if (f) {
        f.removed = true;
        try { f.abort?.abort(); } catch {}
        if (f.thumb) { try { URL.revokeObjectURL(f.thumb); } catch {} f.thumb = ""; }
        f.blob = null;
      }
      draw();
    });
    const ta = opts.input || $("textarea", form);
    const handlePaste = (e) => {
      const dt = e.clipboardData;
      const rawFiles = collectTransferFiles(dt);
      const html = dt?.getData?.("text/html") || "";
      const plain = dt?.getData?.("text/plain") || "";
      const htmlImgs = extractHtmlDataImages(html);
      if (rawFiles.length) {
        e.preventDefault();
        addEntries(buildTransferEntries(rawFiles, htmlImgs, "paste"), "paste");
        return;
      }
      if (!plain.trim() && htmlImgs.length) {
        e.preventDefault();
        addEntries(buildTransferEntries([], htmlImgs, "paste"), "paste");
        return;
      }
      if (!plain.trim() && /<img\b[^>]*\bsrc\s*=/i.test(html)) {
        e.preventDefault();
        const list = form._files, target = pinned();
        readClipboardBitmapFallback(tx("up.pastedImgPng", "粘贴的图片.png")).then((rec) => {
          if (rec?.ok) addEntries([{ candidates: [{ prebuilt: rec }] }], "paste", list, target);
          else toast(tx("up.pasteStaleToast", "剪贴板里的图片已失效或受限，请重新复制或直接拖入/选择文件"), "attn");
        });
        return;
      }
      const richText = extractPastedRichLinks(html, plain);
      if (richText !== null && insertPastedText(ta, richText)) {
        e.preventDefault();
        form._syncComposerUI?.();
        return;
      }
      if (plain.trim()) {
        Promise.resolve().then(() => { if (ta && ta.isConnected !== false) form._syncComposerUI?.(); });
      }
    };
    form._handlePaste = handlePaste;
    ta?.addEventListener("paste", handlePaste);
    form.addEventListener("dragover", (e) => { if (hasDragFiles(e.dataTransfer)) { e.preventDefault(); form.classList.add("drop"); } });
    form.addEventListener("dragleave", (e) => { if (!e.relatedTarget || !form.contains?.(e.relatedTarget)) form.classList.remove("drop"); });
    form.addEventListener("drop", (e) => {
      form.classList.remove("drop");
      const dt = e.dataTransfer;
      const rawFiles = collectTransferFiles(dt);
      const html = dt?.getData?.("text/html") || "";
      const htmlImgs = extractHtmlDataImages(html);
      if (!rawFiles.length && !htmlImgs.length) return;
      e.preventDefault();
      addEntries(buildTransferEntries(rawFiles, htmlImgs, "drop"), "drop");
    });
    // The draft goes to another computer now: its files go up again there. One known by its path alone (sent before) is on
    // the computer it went to, from; it can't, and says so until the draft is back.
    form._rehome = (from = machine()) => {
      const to = machine(), n = form._files.length;
      let moved = false;
      for (let i = 0; i < n; i++) {
        const f = form._files[i];
        if ((f.target ??= from) === to ? !f.away : f.away) continue;
        moved = true;
        if (!f.blob && !f.path) { f.target = to; continue; } // still being read: it goes there once it is
        if (!f.blob) {
          f.away = f.target !== to;
          f.err = f.away ? tx("up.otherMachine", "这个文件在另一台电脑上，请移除后重新添加") : "";
          continue;
        }
        const next = form._files[i] = { ...f, id: "fi" + (++fileChipSeq), target: to, machine: "", path: "", err: "", errTag: "", retryable: false, abort: null };
        f.removed = true;
        try { f.abort?.abort(); } catch {}
        next.done = trackUpload(next, uploadEntry(next, to));
      }
      if (moved) draw();
    };
    // Edit the list in place: a pending paste holds on to it.
    form._takeFiles = () => { const taken = form._files.splice(0); draw(); return taken; };
    form._restoreFiles = (files) => { if (!files?.length) return; form._files.unshift(...files); draw(); };
    form._showFiles = (list) => { form._files = list; draw(); };
    form._revokeFiles = (files) => {
      (files || []).forEach((f) => {
        if (f.thumb) { try { URL.revokeObjectURL(f.thumb); } catch {} f.thumb = ""; }
        f.blob = null;
      });
    };
    form._clearFiles = () => {
      form._files.forEach((f) => { f.removed = true; try { f.abort?.abort(); } catch {} });
      form._revokeFiles(form._files);
      form._files.length = 0;
      draw();
    };
  }
  // A file already up, sent by its path, as a composer's chip again.
  function sentFile(path) {
    return { id: "fi" + (++fileChipSeq), name: path.split(/[/\\]/).pop(), path, isImage: IMG_EXT.test(path) };
  }
  function formatWithFiles(files, text) {
    if (!files?.length) return text;
    return (text.trim() ? text.trim() + "\n\n" : "") + "附件：\n" + files.map((f) => f.path).join("\n");
  }
  async function withFiles(files, text) {
    if (!files?.length) return text;
    await Promise.all(files.map((f) => f.done));
    if (files.some((f) => f.err)) throw new Error(fileErrHint(files));
    const ready = files.filter((f) => f.path);
    if (ready.length !== files.length) throw new Error(tx("up.failed", "上传失败，请稍后重试"));
    return formatWithFiles(ready, text);
  }
  // Images a Calico message points at (a screenshot a worker took) show
  // under it, so you need not open each one.
  const IMG_PATH = /(?:^|[\s(（`"'：:，、,;；>])((?:~|\/)[^\s`"'()（）<>，、,;；]*\.(?:png|jpe?g|gif|webp|svg))(?=$|[\s)）`"'，。、,;；!?！？])/gim;
  function isLocalDiskPathToken(p) {
    const s = String(p || "").trim();
    if (!s) return false;
    if (s.charAt(0) === "~") return true;
    if (s.charAt(0) === "/") return !s.startsWith("//") && s.slice(1).includes("/");
    return false;
  }
  function extractImagePaths(t) {
    const clean = stripFencedBlocks(String(t || ""), " ")
      .replace(/!\[[^\]\n]*\]\([^)\n]+\)/g, " ")
      .replace(/https?:\/\/[^\s<>()]+/gi, " ");
    return [...new Set([...clean.matchAll(IMG_PATH)].map((m) => m[1]))]
      .filter(isLocalDiskPathToken)
      .slice(0, 24);
  }
  function imagesIn(t) {
    const ps = extractImagePaths(t);
    return ps.length ? renderMdGallery(ps.map((p) => ({ path: p, alt: "" }))) : "";
  }
  function explicitImagePathSet(files) {
    if (!Array.isArray(files) || !files.length) return null;
    let set = null;
    for (const raw of files) {
      const p = String(raw || "").trim();
      if (!p || /^https?:\/\//i.test(p) || new RegExp(String.raw`\/\.(?:calico|${globalThis.__calicoPreviousApp || "calico"})\/router\/(?:memory|dreams)\/`, "i").test(p)) continue;
      const name = p.split("/").pop() || p;
      if (!IMG_EXT.test(name)) continue;
      if (!set) set = new Set();
      set.add(p.toLowerCase());
    }
    return set;
  }
  function renderCalicoBody(t, files = null, peerNote = false) {
    if (peerNote) {
      const clean = String(t ?? "").replace(
        /^(\*\*[^\n]+\*\*\s*发来(?:协查|协助|交接|知会|回信|回执))（#[^）\n]+）\s*·\s*(\*仅留便签)/,
        "$1 · $2"
      );
      return md(clean);
    }
    const excludePathImages = explicitImagePathSet(files);
    return md(t, excludePathImages ? { includePathImages: true, excludePathImages } : { includePathImages: true });
  }
  // Markdown as one plain line, for quotes: no marks, list dashes or breaks.
  const plainLine = (t) => (t || "").split("\n").map((l) => l.replace(/^\s*(?:[-*+]|\d+\.|#+|>)\s+/, "").replace(/^\[!(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*/i, "").replace(/<\/?(?:details(?:\s+open(?:\s*=\s*(?:"(?:open)?"|'(?:open)?'|open))?)?|summary)>/gi, " ").replace(/(?<!\\)<br[ \t]*(?:\/[ \t]*)?>/gi, " ").replace(/^\[[ xX~*!]\]\s+/, "").trim()).filter(Boolean).join(" ")
    .replace(/\\([!"#$%&'()*+,\-.\/:;<=>?@\[\\\]^_`{|}~])/g, "$1")
    .replace(/<kbd>([^<\n]{1,64})<\/kbd>/gi, "$1")
    .replace(/(?<!!)\[!(?:ok|warn|danger|info):([^\[\]\n]{1,48})\]/gi, (_, lbl) => lbl.trim())
    .replace(MD_MARK_RE, "$1")
    .replace(/\*\*|__|~~|`/g, "").replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[ \t]{2,}/g, " ");
  // A user message's attachments: images as thumbnails, other files by name
  // (not server paths).
  const linkUserFiles = (escaped) => {
    const stash = [];
    const keep = (h) => `\u0001${stash.push(h) - 1}\u0001`;
    let out = replaceUserMarkdownLinks(String(escaped || "").replace(/[\u0000\u0001]/g, ""), keep)
      .replace(URL_RE, (m) => {
        const hit = linkifyUrlMatch(m);
        return hit ? keep(hit.anchor) + hit.suffix : m;
      })
      .replace(FILE_LINE_RE, (m) => {
        const fref = parseFileLineRef(unesc(m));
        return fref ? keep(renderFileLinePill(fref)) : m;
      })
      .replace(FILE_RE, (full, pre, p) => {
        const rawP = unesc(p);
        if (isNonLinkLocalPath(rawP)) return full;
        return `${pre}${keep(renderInlineFilePathLink(rawP, p, false))}`;
      });
    while (out.includes("\u0001")) out = out.replace(/\u0001(\d+)\u0001/g, (_, n) => stash[+n]);
    return out;
  };
  function splitUserAttachmentBlock(raw) {
    let t = String(raw || "");
    let suffix = "";
    const pickCut = t.indexOf("\n\n[The human picked");
    if (pickCut >= 0) {
      suffix = t.slice(pickCut);
      t = t.slice(0, pickCut);
    }
    const looksLikePath = (line) => /^(?:\/|~\/|\.\.?\/|[A-Za-z]:\\)/.test(line);
    let body = t;
    let paths = [];
    const mlIdx = t.lastIndexOf("附件：\n");
    const mlAltIdx = t.lastIndexOf("附件:\n");
    const blockIdx = Math.max(mlIdx, mlAltIdx);
    if (blockIdx >= 0 && (blockIdx === 0 || t[blockIdx - 1] === "\n")) {
      const after = t.slice(blockIdx + 4);
      // Claude Code takes an attached image in as an image block, which its transcript shows as [image:PATH].
      const cand = after.split("\n").map((p) => p.trim().replace(IMG_TOKEN, "$1")).filter(Boolean);
      if (cand.length > 0 && cand.every((line) => !line.startsWith("[The human picked"))) {
        body = t.slice(0, blockIdx).trimEnd();
        paths = cand;
      }
    } else {
      const m = t.match(/(?:^|\n)附件[：:][ \t]*((?:\/|~\/)[^\n]*(?:\n(?:\/|~\/)[^\n]*)*)\s*$/);
      if (m && m[1]) {
        const cand = m[1].split("\n").map((p) => p.trim()).filter((line) => line && looksLikePath(line));
        if (cand.length > 0) {
          body = t.slice(0, m.index).trimEnd();
          paths = cand;
        }
      }
    }
    return { body, paths, suffix };
  }
  // Match only references in prose. Keep the offsets of code samples and the agent's
  // exact read hint (including its session id), so UI and delivery can share this scan.
  function sessionLinks(text) {
    if (!text.includes("](#s") && !text.includes("](#/s/")) return [];
    const prose = /```|~~~/.test(text) ? stripFencedBlocks(text.replace(/\r\n/g, " \n"), null) : text;
    const links = [];
    for (const m of prose.matchAll(/(`+)[^\n]*?\1|(?<!!)(\[([^[\]\n]+)\]\(#(s\d{1,15}|\/s\/[^()\s]+)\))(（可用 `calico session show \4` 读取）| \(read it with `calico session show \4`\))?/g)) {
      const [, code, ref, label, target, hint] = m;
      if (code || !label.trim() || label.length > 80 || !isRefTarget("#" + target)) continue;
      links.push({ ref, label, target, hint, index: m.index });
    }
    return links;
  }
  function parseUserParts(raw) {
    const split = splitUserAttachmentBlock(raw);
    let bodyRaw = split.body;
    if (bodyRaw.includes("calico session show ")) {
      for (const { ref, hint, index } of sessionLinks(bodyRaw).reverse()) {
        if (hint) bodyRaw = bodyRaw.slice(0, index + ref.length) + bodyRaw.slice(index + ref.length + hint.length);
      }
    }
    const imgs = [];
    const videos = [];
    const files = [];
    const seen = new Set();
    const pushUnique = (rawPath) => {
      const p = String(rawPath || "").trim();
      if (!p) return;
      const k = p.toLowerCase();
      if (seen.has(k)) return;
      seen.add(k);
      if (IMG_EXT.test(p)) imgs.push(p);
      else if (VIDEO_EXT.test(p)) videos.push(p);
      else files.push(p);
    };
    if (bodyRaw.includes("[image:")) {
      bodyRaw = bodyRaw.replace(IMG_TOKEN, (_, p) => {
        if (p) pushUnique(p);
        return "";
      }).replace(/^\n+|\n+$/g, "");
    }
    for (const p of split.paths) pushUnique(p);
    const textHtml = bodyRaw ? linkUserFiles(esc(bodyRaw)) : "";
    const attHtml = files.length
      ? `<div class="att">${files.map((p) => renderUserFileChipHtml(p)).join("")}</div>`
      : "";
    const videoHtml = videos.length
      ? renderVideoGroupHtml(videos, "mine-videos")
      : "";
    return {
      imgs,
      videos,
      files,
      bodyRaw,
      textHtml,
      attHtml,
      videoHtml,
      hasBubbleContent: !!textHtml,
      hasAttachments: !!(imgs.length || videos.length || files.length),
    };
  }
  function renderUserMedia(imgs) {
    if (!imgs.length) return "";
    const isSingle = imgs.length === 1;
    const gridCls = isSingle ? "is-single"
      : (imgs.length === 2 || imgs.length === 4) ? "is-grid-2"
      : "is-grid-3";
    if (isSingle) {
      return `<div class="mine-media ${gridCls}" data-count="1"><span class="thumbs">${thumbBtn(imgs[0], { single: true })}</span></div>`;
    }
    const items = imgs.map((p) => ({ path: p }));
    const { html, layoutSig, width } = buildJustifiedRowsHtml(items, (it, _idx, aspect) => {
      const p = it.path;
      const clampedCls = aspect?.clamped ? " is-clamped" : "";
      const pendAttr = aspect && !aspect.known ? ' data-ar-pending="1"' : "";
      const tileStyle = aspect ? ` style="--tile-ar:${Number(aspect.ar.toFixed(6))}"` : "";
      return `<button type="button" class="thumb${clampedCls}" data-img="${esc(p)}" aria-label="${esc(tx("file.viewImgTip", "查看大图 {name}", { name: p.split("/").pop() || tx("lb.image", "图片") }))}"${pendAttr}${tileStyle}><img alt="" decoding="async" draggable="false"${thumbImgAttrs(p)}></button>`;
    }, "mine", "span");
    return `<div class="mine-media ${gridCls}" data-count="${imgs.length}" data-justified="1" data-gal-kind="mine" data-gal-w="${width}" data-gal-layout="${esc(layoutSig)}"><span class="thumbs">${html}</span></div>`;
  }
  function renderUserAttachments(parts) {
    if (!parts) return "";
    return renderUserMedia(parts.imgs) + (parts.videoHtml || "") + (parts.attHtml || "");
  }

  function noteIMECompositionStart(el) {
    const tracker = trackIME(el);
    if (tracker) tracker.composing = true;
    return tracker;
  }
  function noteIMECompositionUpdate(el) {
    const tracker = trackIME(el);
    if (tracker) tracker.composing = true;
    return tracker;
  }
  function noteIMECompositionEnd(el, ev) {
    const tracker = trackIME(el);
    if (!tracker) return null;
    tracker.composing = false;
    tracker.lastCompositionEndAt = Date.now();
    tracker.lastCompositionEndTs = (typeof ev?.timeStamp === "number" && ev.timeStamp > 0) ? ev.timeStamp : null;
    return tracker;
  }
  function trackIME(el) {
    if (!el) return null;
    if (el._imeTracker) return el._imeTracker;
    const tracker = { composing: false, lastCompositionEndAt: 0, lastCompositionEndTs: null };
    el._imeTracker = tracker;
    el.addEventListener("compositionstart", () => { tracker.composing = true; });
    el.addEventListener("compositionupdate", () => { tracker.composing = true; });
    el.addEventListener("compositionend", (ev) => {
      tracker.composing = false;
      tracker.lastCompositionEndAt = Date.now();
      tracker.lastCompositionEndTs = (typeof ev?.timeStamp === "number" && ev.timeStamp > 0) ? ev.timeStamp : null;
    });
    el.addEventListener("blur", () => { tracker.composing = false; });
    return tracker;
  }
  function isIMEComposing(e, tracker) {
    return !!(e?.isComposing || e?.key === "Process" || e?.keyCode === 229 || e?.which === 229 || tracker?.composing);
  }
  function isPostCompositionSafariEnter(e, tracker) {
    if (!tracker) return false;
    if (e?.key !== "Enter" || e.shiftKey || e.metaKey || e.ctrlKey || e.altKey) return false;
    const windowMs = 80;
    if (tracker.lastCompositionEndTs !== null && typeof e?.timeStamp === "number" && e.timeStamp > 0) {
      return Math.abs(e.timeStamp - tracker.lastCompositionEndTs) < windowMs;
    }
    if (tracker.lastCompositionEndAt > 0) {
      const delta = Date.now() - tracker.lastCompositionEndAt;
      return delta >= -10 && delta < windowMs;
    }
    return false;
  }

  // Newline edit for a Markdown-ish textarea: continue list items, keep indentation,
  // end the list on an empty item; no list continuation inside ``` / ~~~ fences.
  function markdownNewlineEdit(value, start, end) {
    const lineStart = value.lastIndexOf("\n", start - 1) + 1;
    const head = value.slice(lineStart, start);
    let fence = "";
    for (const line of value.slice(0, lineStart).split("\n")) {
      const f = /^\s*(`{3,}|~{3,})/.exec(line);
      if (!f) continue;
      if (!fence) fence = f[1];
      else if (f[1][0] === fence[0] && f[1].length >= fence.length && !line.slice(f[0].length).trim()) fence = "";
    }
    const m = fence ? null : /^([ \t]*)(?:([-*+])|(\d{1,9})([.)]))([ \t]+)/.exec(head);
    if (!m) {
      const indent = /^[ \t]*/.exec(head)[0];
      return indent ? { start, end, text: "\n" + indent } : null;
    }
    const lineEnd = value.indexOf("\n", end);
    const rest = value.slice(end, lineEnd < 0 ? value.length : lineEnd);
    if (!head.slice(m[0].length).trim() && !rest.trim()) return { start: lineStart, end: end + rest.length, text: "" };
    return { start, end, text: "\n" + m[1] + (m[2] || (Number(m[3]) + 1) + m[4]) + m[5] };
  }

  function bindComposer(form, input, send, machine, opts = {}) {
    if (!form || !input) return null;
    const growFn = opts.grow || grow;
    const btn = opts.sendBtn || $(".send", form);
    // opts.scope() names whose draft the shared input shows (#composer: the open pane's conversation). Each scope
    // keeps its own unsent text, selection and files in page memory, and sends on its own. opts.drafts: a store
    // other composers share (01's sessionDrafts), so a conversation's draft is the same whichever one shows it.
    // Keys go through canonSid: an ID its Hub merged into another conversation's is that one.
    const scopeOf = () => canonSid(opts.scope ? opts.scope() : "");
    const store = opts.drafts || { map: new Map(), live: new Map() }, drafts = store.map, busy = new Set(); // sends out: { key, ctx }
    let shown = "", parked = false, settling = 0, notes = [];
    form._notes = () => notes;
    // Notes belong to the draft, outside its editable text. Only the submitted snapshot becomes Markdown.
    const editingNote = () => notes.some(n => n.edit != null);
    function setNotes(next = [], focusIndex) {
      if (!notes.length && !next.length) return;
      notes = Array.from(next, n => ({ ...n })); // own the records even when they came from the other column
      renderReplyNotes(form, notes, setNotes, focusIndex);
      input._suggSync?.();
      if (opts.routerTyping) syncComposerSuggest({ ui: 1 });
      syncBtn();
    }
    // A send still out from the shown draft: under its key, or under one the Hub has since merged into it; not one
    // whose draft is gone (opts.gone), which a new draft on its key never waits for.
    const isBusy = () => [...busy].some((b) => canonSid(b.key) === canonSid(shown) && !opts.gone?.(b.ctx));
    const inputFocused = () => (input.hasFocus ? input.hasFocus() : document.activeElement === input);
    const hasUploading = () => !!(form._files || []).some((f) => f.uploading || (!f.path && !f.err));
    const syncBtn = () => {
      const sending = isBusy(), typed = String(input.value || "").trim(), hasText = !!(typed || notes.length || form._files?.length);
      if (opts.syncSendBtn) opts.syncSendBtn(sending);
      else if (btn) btn.disabled = sending || editingNote() || btn.dataset?.onbGated === "1" || input.dataset?.onbGated === "1"
        || (!!opts.allowEmpty && !hasText && !opts.allowEmpty());
      form.classList?.toggle?.("has-text", hasText);
      if (btn) btn.classList?.toggle?.("is-wait-upload", !sending && !typed && hasUploading());
      if (btn?.dataset?.i18nTitle === "common.sendEnter") btn.title = opts.sendTitle?.() || sendTitle();
      if (hasText && form.dataset?.feed) playFeed(form); // the next message's fish
    };
    const syncAfterTextChange = () => {
      growFn(input);
      syncBtn();
      feedTyped(form);
      opts.onDraftChange?.(input.value);
      if (opts.routerTyping) pulseSuperTyping({ hasDraft: !!String(input.value || "").trim(), uploading: hasUploading() });
    };
    form._syncComposerUI = syncAfterTextChange;
    // Unsent and not in the box: another scope's, or on its way (it comes back if refused).
    // stored: a scope whose text is in storage as well, up to 32768 characters, and doesn't count.
    form._hasParkedDraft = (stored) => busy.size > 0 || settling > 0 || !!notes.length || [...drafts].some(([k, d]) => k !== shown && ((d.text || "").length > (k === stored ? 32768 : 0) || d.files.length || d.notes?.length));
    // Sends text as if typed and sent (an ask card's option), the shown draft kept as it was: text, selection, an
    // editor's own state, files. One that can't go now (still sending, not ready) waits in front of the draft.
    form._sendText = (text) => {
      const d = input.park ? input.park() : { text: input.value, start: input.selectionStart, end: input.selectionEnd };
      const files = form._takeFiles?.() || [];
      d.notes = notes;
      notes = []; // a card's answer never takes the notes with it
      input.value = text;
      form.requestSubmit();
      const sent = !input.value; // the submit empties the box once it sends
      showDraft(d);
      form._restoreFiles?.(files);
      if (!sent) putLive(text);
      syncAfterTextChange();
    };
    if (machine) {
      bindFiles(form, machine, {
        input,
        fallbackToHubOnOffline: !!opts.fallbackToHubOnOffline,
        pinMachine: !!opts.scope,
        onChange: (files) => {
          syncBtn();
          opts.onFilesChange?.(files);
          if (opts.routerTyping) pulseSuperTyping({ hasDraft: !!String(input.value || "").trim(), uploading: hasUploading() });
        },
      });
    }
    const ime = trackIME(input);
    // Sends the draft into the round under way rather than behind it (12j); false where it can't go now.
    function submitInsert() {
      if (isBusy() || btn?.disabled || !form.classList?.contains?.("has-text")) return false;
      form._insert = true;
      try { form.requestSubmit(); } finally { form._insert = false; }
      return true;
    }
    if (btn) {
      mountFeed(form, btn, opts.feedAfter);
      btn.addEventListener("pointerenter", syncBtn); // its tooltip, after the send key changed
      // Keep textarea focused & soft keyboard open on Send tap.
      btn.addEventListener("mousedown", (e) => {
        if (inputFocused()) e.preventDefault();
      });
      // Held, it inserts (opts.canInsert), and the release sends nothing more.
      let sendTouch = null, holdTimer = 0, holdAt = [], held = false;
      if (opts.canInsert) {
        btn.addEventListener("pointerdown", (e) => {
          held = false;
          clearTimeout(holdTimer);
          holdAt = [e.clientX, e.clientY];
          if (!e.button && opts.canInsert()) holdTimer = setTimeout(() => { held = submitInsert(); if (held) navigator.vibrate?.(10); }, 500);
        });
        btn.addEventListener("pointermove", (e) => { if (Math.hypot(e.clientX - holdAt[0], e.clientY - holdAt[1]) > 14) clearTimeout(holdTimer); });
        for (const n of ["pointerup", "pointercancel", "pointerleave"]) btn.addEventListener(n, () => clearTimeout(holdTimer));
        btn.addEventListener("contextmenu", (e) => { if (e.pointerType === "touch") e.preventDefault(); });
        btn.addEventListener("click", (e) => { if (held) e.preventDefault(); held = false; });
      }
      btn.addEventListener("touchstart", (e) => {
        if (!inputFocused() || e.touches?.length !== 1) {
          sendTouch = null;
          return;
        }
        const t = e.touches[0];
        sendTouch = { id: t.identifier, x: t.clientX, y: t.clientY, moved: false };
      }, { passive: true });
      btn.addEventListener("touchmove", (e) => {
        if (!sendTouch || sendTouch.moved) return;
        const t = [...(e.touches || [])].find((x) => x.identifier === sendTouch.id);
        if (!t || Math.hypot(t.clientX - sendTouch.x, t.clientY - sendTouch.y) > 14) {
          sendTouch.moved = true;
        }
      }, { passive: true });
      btn.addEventListener("touchcancel", () => { sendTouch = null; }, { passive: true });
      btn.addEventListener("touchend", (e) => {
        const st = sendTouch;
        sendTouch = null;
        if (!st || st.moved || e.defaultPrevented || !inputFocused()) return;
        const t = [...(e.changedTouches || [])].find((x) => x.identifier === st.id);
        if (t && typeof btn.getBoundingClientRect === "function") {
          const r = btn.getBoundingClientRect();
          if (r.width > 0 && r.height > 0
            && (t.clientX < r.left - 12 || t.clientX > r.right + 12 || t.clientY < r.top - 12 || t.clientY > r.bottom + 12)) {
            return;
          }
        }
        // Prevent touchend default to keep iOS keyboard open.
        e.preventDefault();
        if (held || isBusy() || btn.disabled) { held = false; return; }
        if (typeof form.requestSubmit === "function") form.requestSubmit();
        else form.dispatchEvent(new Event("submit", { cancelable: true }));
      }, { passive: false });
    }
    input.addEventListener("input", syncAfterTextChange);
    input.addEventListener("compositionend", syncAfterTextChange);
    if (opts.routerTyping) {
      input.addEventListener("blur", () => {
        if (!String(input.value || "").trim() && !hasUploading()) pulseSuperTyping({ hasDraft: false, uploading: false });
      });
    }
    input.addEventListener("keydown", (e) => {
      if (e.defaultPrevented) return;
      if (typeof handleSuperCiteSuggestKeydown === "function" && handleSuperCiteSuggestKeydown(e, ime, input)) return;
      if (input.id === "super-input" && typeof handleSuperSuggestKeydown === "function" && handleSuperSuggestKeydown(e, ime)) return;
      if (e.key !== "Enter") return;
      if (isIMEComposing(e, ime)) return;
      if (isPostCompositionSafariEnter(e, ime)) {
        e.preventDefault();
        return;
      }
      const mod = e.metaKey || e.ctrlKey;
      if (mod && e.shiftKey === (prefs.sendKey() === "mod") && opts.canInsert?.()) {
        e.preventDefault();
        if (!e.repeat) submitInsert();
        return;
      }
      // "mod": Enter makes a new line and ⌘/Ctrl+Enter sends.
      if (!e.shiftKey && (prefs.sendKey() === "mod" ? mod : !mod)) {
        e.preventDefault();
        if (e.repeat || isBusy() || btn?.disabled) return;
        form.requestSubmit();
        return;
      }
      if (e.altKey || input.readOnly || input.disabled) return;
      if (input.newline?.()) { // composerEditor in CodeMirror: its own Markdown-aware newline
        e.preventDefault();
        return;
      }
      // Browsers insert nothing for ⌘/Ctrl+Enter, so that newline is always inserted here.
      const edit = markdownNewlineEdit(String(input.value || ""), input.selectionStart, input.selectionEnd);
      if (!edit && !mod) return;
      e.preventDefault();
      if (edit) input.setSelectionRange(edit.start, edit.end);
      insertPastedText(input, edit ? edit.text : "\n");
    });
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      const key = shown;
      if (isBusy() || editingNote()) return;
      const curFiles = form._files || [];
      if (curFiles.some((f) => f.err)) {
        toast(fileErrHint(curFiles), "attn");
        return;
      }
      const draft = input.value, batch = notes;
      if (!batch.length && !draft.trim() && curFiles.some((f) => f.uploading || (!f.path && !f.err))) {
        toast(tx("up.waitUploading", "附件还在上传中，请稍候完成再发送"), "attn");
        return;
      }
      if (!batch.length && !draft.trim() && !curFiles.length && !opts.allowEmpty?.()) return;
      const keepFocusOnSend = !!opts.keepFocusOnSend && (inputFocused() || (!!btn && document.activeElement === btn));
      let ctx;
      if (opts.beforeSend) {
        ctx = opts.beforeSend();
        if (ctx === false) return;
      }
      if (keepFocusOnSend && !inputFocused()) {
        input.focus?.({ preventScroll: true });
      }
      const lock = { key, ctx };
      busy.add(lock);
      syncBtn();
      const files = form._takeFiles ? form._takeFiles() : [];
      ime.composing = false;
      if (input.id === "super-input" || input.id === "wd-input") resetCompositionGuard();
      input.value = "";
      setNotes();
      growFn(input);
      opts.onDraftChange?.("");
      input.dispatchEvent?.(new Event("calico:sent")); // what was offered for the draft goes with it (cite list, 12b's suggestion)
      if (batch.length || draft.trim() || files.length) {
        syncBtn();
        playFeed(form, "send");
      }
      if (keepFocusOnSend && !inputFocused()) {
        input.focus?.({ preventScroll: true });
      }
      try {
        opts.onSubmit?.(ctx, draft, files);
        const body = batch.length ? replyNotesMessage(batch, draft) : draft;
        const text = !files.length
          ? (opts.trim ? body.trim() : body)
          : files.every((f) => f.path && !f.uploading && !f.err)
            ? formatWithFiles(files, body)
            : await withFiles(files, body);
        if (opts.gone?.(ctx)) return form._revokeFiles?.(files); // its draft gone while the files went up: nothing is sent
        seedUploadedThumbs(files);
        const r = await send(text, ctx);
        // An answer whose message settles later (a reopened session's, its pane first): told then, as here.
        if (typeof r?.later?.then === "function") {
          settling++; // Keep the page alive for the answer without locking the new pane's input.
          r.later.then(() => form._revokeFiles?.(files), (err) => failed(err, r.key || lock.key, draft, files, ctx, batch))
            .finally(() => { settling--; });
        } else form._revokeFiles?.(files);
      } catch (err) {
        failed(err, lock.key, draft, files, ctx, batch);
      } finally {
        busy.delete(lock);
        syncBtn();
      }
    });
    // A send that failed. A message that never went in (an error saying nothing more, or a delivery the Hub refused:
    // 00b's delivered) goes back as written, draft and files, to the scope it was written for (err.restoreKey: the
    // conversation the answer named). One nobody can vouch for (unknown) stays out, so it never shows twice: the user
    // checks the session, and may put it back. One that went in (written, held…), or whose draft is gone (opts.gone(ctx):
    // 07g's, signed out meanwhile), keeps its files gone and says why.
    function failed(err, key, draft, files, ctx, batch) {
      key = err?.restoreKey || key;
      const d = opts.gone?.(ctx) ? "gone" : err?.delivery;
      if (d === "unknown") {
        toast(tx("detail.sendUnknown", "没法确定这条消息是否已经送到；请先在会话里核对，再决定是否重发"), "attn",
          { action: { label: tx("detail.putBackDraft", "放回草稿"), run: () => { putBack(key, draft, files, batch); syncBtn(); }, unused: () => form._revokeFiles?.(files) } });
        return;
      }
      if (!d || d === "rejected") {
        putBack(key, draft, files, batch);
        if (opts.onError?.(ctx, key, err) === true) return;
      } else form._revokeFiles?.(files);
      toast(err?.message, "attn", err?.toastOpts || null);
    }
    // A message that did not go out goes back in front of its scope's draft, live in whichever composer shows it.
    function putBack(key, draft, files = [], batch) {
      key = canonSid(key);
      const live = store.live.get(key);
      if (live) return live(draft, files, batch);
      // Its scope is off screen now: ahead of what was typed there since, if anything.
      const d = drafts.get(key) || { text: "", start: 0, end: 0, files: [] }, pre = draft && d.text ? draft + "\n" : draft;
      drafts.set(key, d);
      d.text = pre + d.text;
      d.start += pre.length;
      d.end += pre.length;
      if (input.prependDraft) input.prependDraft(pre, d);
      else delete d.state; // an editor's parked state another composer can't edit: rebuilt from the text
      d.files.unshift(...files);
      if (batch?.length) d.notes = batch.concat(d.notes || []);
      opts.onParkedDraft?.(key, d.text);
    }
    function putLive(draft, files = [], batch) {
      if (batch?.length) setNotes(batch.concat(notes));
      if (draft) {
        if (input.prependDraft) input.prependDraft(input.value ? draft + "\n" : draft);
        else input.value = input.value ? draft + "\n" + input.value : draft;
        growFn(input);
        opts.onDraftChange?.(input.value);
      }
      form._restoreFiles?.(files);
      syncBtn();
    }
    // In a store of its own the unscoped draft ("") is live like any other; in a shared one it is nobody's.
    function show(key) {
      if (store.live.get(shown) === putLive) store.live.delete(shown);
      shown = key;
      if (key || !opts.drafts) store.live.set(key, putLive);
    }
    // Brings draft d back as it was left: text, selection and an editor's own state.
    function showDraft(d) {
      ime.composing = false;
      if (input.unpark) input.unpark(d);
      else {
        input.value = d.text;
        input.setSelectionRange?.(Math.min(d.start, d.end), Math.max(d.start, d.end));
      }
      setNotes(d.notes);
      input.dispatchEvent?.(new Event("calico:draft")); // another draft: what was offered for the last one goes (the cite list)
    }
    // Parks the shown draft once its scope moved on. route parks every composer before any shows its next scope, so
    // a conversation going from one composer to the other arrives whole.
    function park(force = false) {
      if (parked || (!force && scopeOf() === canonSid(shown))) return;
      const page = $("#hn"); // 07n writes into the draft it was opened over
      if (page?.composer === ctrl) page.close();
      if (shown) {
        const p = input.park ? input.park() : { text: input.value, start: input.selectionStart, end: input.selectionEnd };
        drafts.set(canonSid(shown), { ...p, files: form._files || [], notes });
        if (store.live.get(shown) === putLive) store.live.delete(shown);
      }
      parked = true;
    }
    // Drafts parked under an ID the Hub has since merged into the shown conversation's sid join it (the shown one's
    // own is live, so one parked under it came back while the page still knew it by the earlier ID). Over an empty one
    // it comes back as it was left; with text on both sides its text goes in front, and an empty one changes nothing.
    function absorb() {
      if (!shown) return;
      for (const [k, d] of drafts) {
        if (canonSid(k) !== shown) continue;
        drafts.delete(k);
        if (d.text && !input.value) {
          showDraft({ ...d, notes });
          growFn(input);
          putLive("", d.files, d.notes);
        } else putLive(d.text, d.files, d.notes);
      }
    }
    show(scopeOf());
    syncBtn();
    const ctrl = {
      putBack: (key, text, files, batch) => { putBack(key, text, files, batch); syncBtn(); },
      notes: form._notes,
      scope: () => canonSid(shown),
      hasNotes: () => !!notes.length || [...drafts.values()].some((d) => d.notes?.length),
      rehome: (from) => form._rehome?.(from),
      // A new note, or one of notes() to edit: updated is null to remove it. after(sendNow) runs before it is sent.
      comment(note, selection, after) {
        const key = shown;
        editReplyNote(note, selection, (updated, sendNow) => {
          if (canonSid(key) !== scopeOf() || canonSid(shown) !== scopeOf()) return;
          // By what it says: the records are new ones whenever the list is set.
          const i = note.body ? notes.findIndex((n) => n.start === note.start && n.where === note.where && n.body === note.body) : -1;
          setNotes((i < 0 ? [...notes, updated] : notes.map((n, j) => j === i ? updated : n)).filter(Boolean));
          after?.(sendNow);
          if (sendNow) form.requestSubmit();
        });
      },
      // Hands over key's unsent text and files, leaving it empty.
      take(key) {
        key = canonSid(key);
        if (key !== shown) { const d = drafts.get(key); drafts.delete(key); return { text: d?.text || "", files: d?.files || [] }; }
        const d = { text: input.value, files: form._takeFiles?.() || [] };
        input.value = "";
        growFn(input);
        syncBtn();
        return d;
      },
      isSending: isBusy,
      hasPending: () => !!busy.size || !!settling || !!form._uploads?.size || hasUploading(),
      syncBtn,
      park,
      // Call after the scope may have changed: park the shown draft, show the new scope's.
      syncScope() {
        const next = scopeOf();
        park();
        if (!parked) {
          // The same conversation, known by the sid an earlier ID went into: it stays on screen as it is.
          if (next !== shown) show(next);
          absorb();
          return;
        }
        const d = drafts.get(next) || { text: "", start: 0, end: 0, files: [] };
        drafts.delete(next);
        parked = false;
        show(next);
        form._feedRun = ""; // a run seen in another conversation, or before I left, ends unseen
        playFeed(form);
        showDraft(d);
        form._showFiles?.(d.files);
        absorb();
        growFn(input);
        syncBtn();
      },
      // A scope goes by another key from now on (a topic renamed): its draft goes with it, shown or parked.
      rekey(from, to) {
        for (const l of busy) if (l.key === from) l.key = to;
        if (shown === from) {
          show(to);
          absorb();
          syncBtn();
          return;
        }
        const d = drafts.get(from);
        drafts.delete(from);
        if (d) putBack(to, d.text, d.files, d.notes);
      },
      hasParkedDraft: form._hasParkedDraft,
      textOf(key) { key = canonSid(key); return key === shown ? String(input.value || "") : drafts.get(key)?.text || ""; },
      // The same, null for a draft with files or notes besides.
      onlyText(key) {
        key = canonSid(key);
        const d = key === shown ? { text: String(input.value || ""), files: form._files || [], notes } : drafts.get(key);
        return d?.files.length || d?.notes?.length ? null : d?.text || "";
      },
      // Whether key's draft has unsent text or files, shown or parked.
      hasDraft(key) {
        key = canonSid(key);
        const d = key === shown ? { text: String(input.value || ""), files: form._files || [], notes } : drafts.get(key);
        return !!(d && (d.text.trim() || d.files.length || d.notes?.length));
      },
    };
    return ctrl;
  }

  // Composers edit in CodeMirror (web/vendor/cm-composer.js): Markdown-aware newline, long pastes
  // folded, cite tokens shown as pills, and one EditorState per draft. The editor stands in for the textarea
  // with the members bindComposer, bindFiles, trackIME, the cite list and paneSuggester use. Shells keep their
  // textarea, and so does every composer till CalicoCM is here (loadComposerEditors).
  function composerEditor(ta, { want = () => true } = {}) {
    const real = typeof HTMLTextAreaElement === "function" && ta instanceof HTMLTextAreaElement;
    if (!ta || (typeof CalicoCM === "undefined" && !real)) return ta;
    const host = document.createElement("div");
    host.className = "cm-input";
    host.hidden = true;
    ta.after(host);
    // A draft's EditorState can move between the pane and its history. Its extensions
    // must follow the view displaying it, including the placeholder and input events.
    const ph = host._placeholder = document.createElement("span");
    const editorHost = (view) => view.dom?.parentElement || host;
    let cm = null;
    const mount = () => {
      cm = CalicoCM.mount(host, {
        placeholder: (view) => editorHost(view)._placeholder,
        pasteLabel: ({ lines, chars }) => (lines >= 10
          ? tx("detail.pastedLines", "[粘贴了 {n} 行]", { n: lines })
          : tx("detail.pastedChars", "[粘贴了 {n} 字]", { n: chars })),
        citePill: composerCitePill,
        onChange: (view) => editorHost(view).dispatchEvent(new Event("input", { bubbles: true })),
      });
      syncPh();
      const desc = ta.getAttribute("aria-description");
      if (desc) cm.view.contentDOM.setAttribute("aria-description", desc);
    };
    // The textarea's placeholder (i18n, onboarding, a suggestion) is the editor's, and its accessible name as it was the
    // textarea's (CodeMirror's own placeholder is hidden from assistive tech).
    const syncPh = () => {
      ph.textContent = ta.placeholder;
      cm?.view.contentDOM.setAttribute("aria-label", ta.placeholder);
    };
    syncPh();
    new MutationObserver(syncPh).observe(ta, { attributeFilter: ["placeholder"] });
    // Dropped files become attachments (bindFiles on the form), not their text inlined by CodeMirror.
    host.addEventListener("drop", (e) => { if (hasDragFiles(e.dataTransfer)) e.preventDefault(); }, true);
    let on = false;
    const wants = () => !!cm && want();
    const park = () => {
      if (!on) return { text: ta.value, start: ta.selectionStart, end: ta.selectionEnd };
      const s = cm.view.state, { anchor, head } = s.selection.main;
      return { text: s.doc.toString(), start: anchor, end: head, state: s };
    };
    const load = (d, useCM) => {
      const hadFocus = ed.hasFocus();
      on = useCM;
      if (on) {
        // EditorState extensions belong to one window. A draft crossing columns takes its text and selection.
        cm.swap(d.state?.constructor === cm.view.state.constructor ? d.state : cm.createState(d.text, d.start, d.end));
        cm.view.dispatch({ scrollIntoView: true }); // setState keeps scrollTop at 0: bring the cursor back into view
      } else {
        ta.value = d.text;
        ta.setSelectionRange?.(Math.min(d.start, d.end), Math.max(d.start, d.end));
      }
      // Hiding the one in focus blurs it there and then: the other has the text by now, and shows. With neither there,
      // the chat above would be laid out taller and lose its bottom.
      (on ? host : ta).hidden = false;
      (on ? ta : host).hidden = true;
      if (on) ta.value = "";
      if (hadFocus) ed.focus({ preventScroll: true });
    };
    const ed = {
      id: ta.id,
      form: ta.form,
      textarea: ta,
      get editor() { return on; },
      get wanted() { return want(); }, // an agent's composer, no shell's: also while CodeMirror is on its way
      get value() { return on ? cm.getText() : ta.value; },
      // Like a textarea's: a programmatic value starts fresh, without undo history.
      set value(v) { if (on) cm.swap(cm.createState(String(v ?? ""))); else ta.value = v; },
      get selectionStart() { return on ? cm.view.state.selection.main.from : ta.selectionStart; },
      get selectionEnd() { return on ? cm.view.state.selection.main.to : ta.selectionEnd; },
      setSelectionRange(a, b) { if (on) cm.view.dispatch({ selection: { anchor: a, head: b }, scrollIntoView: true }); else ta.setSelectionRange(a, b); },
      // An edit of [from, to), unlike setting value: undo, folds, pills and the selection go along.
      replaceRange(from, to, text) {
        if (on) cm.view.dispatch({ changes: { from, to, insert: text } });
        else ta.value = ta.value.slice(0, from) + text + ta.value.slice(to);
      },
      get placeholder() { return ta.placeholder; },
      set placeholder(v) { ta.placeholder = v; syncPh(); },
      get readOnly() { return ta.readOnly; },
      get disabled() { return ta.disabled; },
      set disabled(v) { ta.disabled = v; host.inert = !!v; },
      get dataset() { return ta.dataset; },
      setAttribute(k, v) { ta.setAttribute(k, v); cm?.view.contentDOM.setAttribute(k, v); },
      removeAttribute(k) { ta.removeAttribute(k); cm?.view.contentDOM.removeAttribute(k); },
      contains: (n) => ta.contains(n) || host.contains(n),
      hasFocus: () => (on ? cm.view.hasFocus : document.activeElement === ta),
      focus: (o) => (on ? cm.focus() : ta.focus(o)),
      // Capture on the host: the composer's keys, paste and suggestion → run before CodeMirror's
      // own handlers, which skip events already defaultPrevented. Only the editor's synthetic
      // "input" (any doc change) counts, not the contenteditable's native one.
      addEventListener(type, fn) {
        ta.addEventListener(type, fn);
        host.addEventListener(type, type === "input" ? (e) => { if (e.target === host) fn(e); } : fn, true);
      },
      dispatchEvent: (e) => (on ? host : ta).dispatchEvent(e),
      // Rich-link paste: a long one folds like any other paste.
      insertText(text) {
        if (!on) return insertPastedText(ta, text);
        // replaceSelection: the caret lands after the text as the doc has it (CRLF made LF).
        cm.view.dispatch({ ...cm.view.state.replaceSelection(text), userEvent: "input.paste", scrollIntoView: true });
        return true;
      },
      newline: () => on && CalicoCM.insertNewline(cm.view),
      // A failed send goes back in front of the live doc, or of a parked draft `d`.
      prependDraft(text, d) {
        if (d) { if (d.state) d.state = d.state.update(CalicoCM.prepend(text)).state; }
        else if (on) cm.view.dispatch(CalicoCM.prepend(text));
        else ta.value = text + ta.value;
      },
      park,
      unpark: (d) => load(d, wants()),
      // The pane can turn out to be a shell (or an agent) once state arrives: carry the draft over.
      syncMode() { if (wants() !== on) load(park(), !on); },
    };
    if (ta.disabled) ed.disabled = true;
    const ime = trackIME(ta);
    const upgrade = () => {
      // Never from under an input method, nor from under the phone's keyboard, which would go down.
      const until = isCoarsePrimary() ? (document.activeElement === ta && "blur") : (ime.composing && "compositionend");
      if (until) { ta.addEventListener(until, () => setTimeout(upgrade, 120), { once: true }); return; }
      mount();
      ed.syncMode();
      if (ed.hasFocus()) syncSuperCiteSuggest({ force: true }, ed); // the @ or # list open meanwhile closed as the textarea lost focus
    };
    if (typeof CalicoCM === "undefined") lateComposers.push(upgrade);
    else upgrade();
    return ed;
  }
  // A phone opens on the session list. Wait for an actual composer before
  // downloading CodeMirror, and let the textarea paint before upgrading it.
  var composerEditorsAsked = false;
  function hasComposerView() {
    return view === "calico" || view === "pane" || view === "ext" || view === "new";
  }
  function warmComposerEditors() {
    if (!composerEditorsAsked && hasComposerView() && typeof requestAnimationFrame === "function") {
      requestAnimationFrame(() => setTimeout(loadComposerEditors));
    }
  }
  function loadComposerEditors() {
    if (composerEditorsAsked || !hasComposerView() || typeof CalicoCM !== "undefined") return;
    composerEditorsAsked = true;
    loadLazyScriptBundle("vendor/cm-composer.js", () => typeof CalicoCM !== "undefined" && CalicoCM).then(
      () => { for (const upgrade of lateComposers.splice(0)) upgrade(); },
      () => { composerEditorsAsked = false; setTimeout(loadComposerEditors, 10000); });
  }
  // Use the message's chips, without any navigation while editing.
  function composerCitePill(label, target) {
    label = label.trim();
    if (!label) return "";
    const html = /^#e\d+$/.test(target) ? (label.length <= 40 ? renderInlineCitePill(label, target.slice(1)) : "")
      : label.length <= 80 && isRefTarget(target) ? renderRefPill(label, target) : "";
    return html.replace(/ (?:href|data-ref|data-goto|data-timer-ref|title|aria-label)="[^"]*"/g, "");
  }
  // Whether a composer's input has focus: the textarea, or inside its editor (composerEditor).
  function inputHasFocus(el) {
    return !!el && (el.hasFocus ? el.hasFocus() : document.activeElement === el);
  }
  paneInput = composerEditor($("#input"), { want: () => {
    const v = view === "pane" && find(current);
    return !!v && !isShell() && !isCalicoOwned(v);
  } });

  // The open pane shows its conversation's draft (paneSid: the same on any pane that runs it, and on its outside or
  // ended page), else one of its own; route() and renderHead call syncScope. A send still goes to the pane it left,
  // as listed when sent (beforeSend).
  paneComposer = bindComposer($("#composer"), paneInput,
    (text, sent) => withSessionIDs(text, (t) => sendFromPane(t, sent), sent.v),
    // Files go to the pane's machine: tagged "m!hub" / "!hub" for a peer hub (routeReq follows the tag), else read off the id.
    () => {
      const s = current || "", at = s.lastIndexOf("@"), bang = s.lastIndexOf("!");
      return find(s)?.machine ?? (at >= 0 ? s.slice(at + 1) : bang >= 0 ? s.slice(bang) : "");
    },
    // grow() sizes the textarea; the editor sizes itself (max-height in CSS).
    { allowEmpty: () => curMode() !== "chat", drafts: sessionDrafts, canInsert: canInsertNow,
      sendTitle: () => (view === "pane" && curMode() === "chat" && queuesSends(find(current)) && sendWaits(find(current)) ? queueSendTitle() : ""),
      feedAfter: () => curMode() !== "chat" || !find(current)?.is_agent ? "done" : $("#d-stop").hidden ? "wait" : "",
      scope: () => (view === "pane" && current ? paneSid(current) || "p:" + current : ""), grow: () => grow($("#input")),
      beforeSend: () => {
        if (!launchingPanes.has(current)) { const v = find(current); return { id: current, v: asSent(v), w: asSent(liveWorkerOf(v)), op: newOpId(), queues: curMode() === "chat" && queuesSends(v) && !$("#composer")._insert }; }
        toast(tx("launch.notReady", "会话还在启动，就绪后再发送；草稿会保留"), "attn", { key: "launch-not-ready" });
        return false;
      } });

  // A stop that comes up under a resting pointer shows the cat looking out; only a moving one asks for the stop.
  $("#d-stop").addEventListener("pointermove", (e) => { if (e.pointerType === "mouse") e.currentTarget.classList.add("is-hot"); });
  $("#d-stop").addEventListener("pointerleave", (e) => e.currentTarget.classList.remove("is-hot"));

  // The side panel's first question (12e): a draft per source session, sent to its pane as listed now.
  sideInput = composerEditor($("#sdc-input"));
  sideComposer = bindComposer($("#sdc-form"), sideInput, startSideChat, null, { scope: () => sideChat.src && "side:" + sideChat.src,
    beforeSend: () => { const v = find(current); return sideChat.src && !sideChat.busy.has(sideChat.src) ? { key: sideChat.src, target: paneCmd(v).target, src: v } : false; } });
  // ───────────────────────────── menus
  document.addEventListener("click", (e) => {
    const opener = e.target.closest("[data-menu]");
    const clickedMoreInterrupt = !!e.target.closest?.('#more-menu [data-act="interrupt"]');
    const clickedStop = !!e.target.closest?.('#d-stop');
    const armingMoreInterrupt = !!(clickedMoreInterrupt && current && !isInterruptArmed("detail", cmdKey(paneCmd(find(current)))));
    const prevCalicoMenuOpen = calicoMenuOpen;
    $$(".menu").forEach((m) => {
      if ((!opener || m.id !== opener.dataset.menu) && !(armingMoreInterrupt && m.id === "more-menu")) {
        if (!m.hidden) m.hidden = true;
      }
    });
    if (!clickedMoreInterrupt && !clickedStop && $("#more-menu")?.hidden) disarmInterrupt("detail");
    if (opener) {
      const m = $("#" + opener.dataset.menu);
      const willOpen = opener.dataset.menu === "calico-menu" ? !calicoMenuOpen : !!m?.hidden;
      if (opener.dataset.menu === "calico-menu" && willOpen && superSearchOpen) {
        closeSuperSearchFn?.(false);
      }
      if (m && m.hidden !== !willOpen) m.hidden = !willOpen;
      if (m?.id === "more-menu" && m.hidden) disarmInterrupt("detail");
      calicoMenuOpen = opener.dataset.menu === "calico-menu" ? willOpen : false;
    } else {
      calicoMenuOpen = false;
    }
    if (prevCalicoMenuOpen !== calicoMenuOpen) syncNotebookVisibility();
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      cancelPendingLazyLightbox();
      if (calicoMenuOpen) {
        closeCalicoMenus();
        syncNotebookVisibility();
      }
      const moreMenu = $("#more-menu");
      if (moreMenu) moreMenu.hidden = true;
      disarmInterrupt("detail");
    }
  });

  const closingSessionKeys = new Set();
  function removeClosedFromStateSlice(s, matchFn) {
    if (!s) return s;
    const agents = Array.isArray(s.agents) ? s.agents.filter((a) => !matchFn(a)) : [];
    const shells = Array.isArray(s.shells) ? s.shells.filter((a) => !matchFn(a)) : [];
    if (agents.length === (s.agents || []).length && shells.length === (s.shells || []).length) return s;
    return { ...s, agents, shells };
  }
  // archive: a personal session of this Hub is archived as its pane closes (11a's archiveSession), in one command.
  async function closeLiveSession(opts = {}) {
    const paneHint = String(opts.paneId || opts.pane?.pane_id || "").trim();
    const v = opts.pane || (paneHint ? find(paneHint) : null) || null;
    const workerHint = String(opts.worker || "").trim();
    const byName = getWorkerLookup().byName;
    const supW = opts.supW
      || (v && !v.hub ? findWorkerForAgent(v) : null)
      || (workerHint ? byName.get(workerHint) : null)
      || null;
    const managedWorker = !!(supW && !supW.ended && (!v || !v.hub));
    const workerName = managedWorker ? (supW.name || workerHint) : "";
    const wsId = String(v?.workspace_id || opts.workspaceId || (managedWorker ? (supW?.workspace_id || "") : "")).trim();
    if (!managedWorker && !(v && (wsId || (v.backend && v.id)))) return false;
    const key = managedWorker ? ("w:" + workerName) : wsId ? ("ws:" + wsId) : ("run:" + v.pane_id);
    const cmd = managedWorker ? stopCmd(supW) : paneCmd(v);
    if (closingSessionKeys.has(key)) return false;
    const stopBackground = () => toast(tx("detail.closeRunBackground", "请先在当前会话里让 Codex 停止后台任务，再关闭会话。"), "attn");
    if (v?.backend && v.background) {
      stopBackground();
      return false;
    }

    const displayName = v
      ? (v.is_agent ? title(v) : (v.workspace_label || wsId || base(tilde(v.cwd))))
      : (workerDisplayName(supW) || workerName || wsId);
    const away = opts.archive && !managedWorker && v?.session && !v.hub ? { kind: v.kind, machine: v.machine || "", session: v.session } : null;
    const waiting = v?.queue?.items.length || 0;
    const note = (v?.backend ? "" : tx("detail.closeWsNote", "里面的后台进程会被结束。"))
      + (waiting ? tx("queue.closeNote", "还有 {n} 条排队的消息没发出，重新打开这个会话后可以继续。", { n: waiting }) : "");
    if (!await askUser({ icon: "close", danger: true, text: [note + (away ? tx("detail.archiveKeeps", "对话会保留，可以在「按项目」的会话筛选里找到「已归档」来恢复。") : "")].filter(Boolean), ...(managedWorker
      ? { title: tx("worker.stopSessionConfirm", "停止任务「{name}」并关闭会话？", { name: displayName }), ok: tx("worker.stopSessionOk", "停止并关闭") }
      : away ? { title: tx("detail.archiveWsConfirm", "关闭并归档会话「{name}」？", { name: displayName }), ok: tx("detail.archiveWsOk", "关闭并归档") }
      : { title: tx("detail.closeWsConfirm", "关闭会话「{name}」？", { name: displayName }), ok: tx("detail.closeWsOk", "关闭会话") }) })) return false;

    closingSessionKeys.add(key);
    try {
      await sessionCommand(cmd, managedWorker ? "stop" : "close", away ? { archive: true } : {});
      const targetPaneId = v?.pane_id || paneHint || supW?.pane_id || "";
      const matchClosed = (a) => {
        if (!a) return false;
        if (v?.backend) return a.pane_id === targetPaneId && a.binding === v.binding;
        if (wsId && a.workspace_id && a.workspace_id === wsId) return true;
        if (targetPaneId && a.pane_id && a.pane_id === targetPaneId) return true;
        if (managedWorker && workerName && !a.hub && a.name === workerName) return true;
        return false;
      };
      if (v?.hub && remote.has(v.hub)) {
        const r = remote.get(v.hub);
        if (r?.state) r.state = removeClosedFromStateSlice(r.state, matchClosed);
        state = mergedState();
      } else {
        const nextLocal = removeClosedFromStateSlice(localState, matchClosed);
        if (nextLocal !== localState) setLocalState(nextLocal);
        state = removeClosedFromStateSlice(state, matchClosed);
      }
      if (managedWorker && workerName && Array.isArray(sup?.workers)) {
        let changedSup = false;
        const nextWorkers = sup.workers.map((x) => {
          if (x && x.name === workerName && !x.ended) {
            changedSup = true;
            const stX = workerStatus(x);
            const aborted = !x.report_at || isBlockedReportText(x.last_report)
              || ["starting", "blocked", "waiting", "retrying", "error", "failed"].includes(stX);
            return { ...x, ended: true, stopped: true, ...(aborted ? { aborted: true } : {}), status: "gone", display_status: "gone", pane_id: "", workspace_id: "" };
          }
          return x;
        });
        if (changedSup) {
          sup = { ...sup, workers: nextWorkers };
        }
      }
      renderSide();
      if (managedWorker && view === "calico") renderSuper();
      const drawerMatches = DrawerShell.matchesWorker({ worker: workerName, paneId: targetPaneId, wsId });
      if (drawerMatches) {
        closeWdMoreMenu({ immediate: true });
        closeWdTopicMenu({ immediate: true });
        closeWorkerDrawer();
      }
      const detailMatches = view === "pane" && current && (
        (targetPaneId && current === targetPaneId && (!v?.backend || !find(current))) ||
        (wsId && !find(current))
      );
      if (detailMatches) {
        if (store.get("last") === location.hash) store.set("last", "#/calico");
        goBack(true);
      }
      if (away) sessionArchived(away, true, displayName);
      else toast(managedWorker
        ? tx("worker.stoppedToast", "已停止任务「{name}」", { name: displayName })
        : tx("detail.closedToast", "已关闭会话「{name}」", { name: displayName }));
      return true;
    } catch (err) {
      if (err.code === "background_running") stopBackground();
      else toast(err.message, "attn");
      return false;
    } finally {
      closingSessionKeys.delete(key);
    }
  }

  document.addEventListener("click", async (e) => {
    const btn = e.target.closest("[data-act]");
    const act = btn?.dataset.act;
    if (!act) return;
    const v = find(current);
    try {
      if (act === "interrupt") {
        if (!actsOf(v).interrupt) return; // Ctrl-C only into a pane whose actions say interrupt
        const c = paneCmd(v); // the second click confirms this very run's
        const sent = triggerArmedInterrupt("detail", btn, cmdKey(c), () => {
          const restore = returnUnsentTo(v.pane_id);
          $("#composer")._feedCut = true;
          sendToTargetPane(c, "interrupt", {}).then(restore);
        }, { replaceText: btn.id !== "d-stop" });
        if (!sent) {
          const m = btn.closest?.(".menu");
          if (m) m.hidden = false;
        }
      }
      if (act === "copy" && v) { await copy(v.pane_id); toast(tx("common.copiedText", "已复制 {text}", { text: v.pane_id }), "ok"); }
      if (act === "shell-here" && v) {
        const c = launchCmd(v, v.machine);
        const r = await sessionCommand(c, "launch", { kind: "shell", cwd: v.cwd, machine: c.target.machine });
        location.hash = "#/p/" + encodeURIComponent(r.pane_id);
      }
      if ((act === "close" || act === "archive") && v) {
        await closeLiveSession({ pane: v, archive: act === "archive" });
      }
      if (act === "router-open") {
        const p = paneOf(ROUTER);
        if (p) location.hash = "#/p/" + encodeURIComponent(p); else toast(tx("calico.asleepHint", "Calico 还在休眠；发一条消息就会唤醒它"));
      }
      if (act === "router-restart") await restartCalico();
      if (act === "router-restart-apply") {
        if (btn.disabled || sup.router?.handover || chpOptimisticHandover) return;
        btn.disabled = true;
        btn.setAttribute("aria-busy", "true");
        let handedOver = false;
        try {
          const res = await api("/api/super/router/restart", { method: "POST", body: { handover: true } });
          if (res && res.mode === "handover") {
            handedOver = true;
            if (typeof res.pct === "number" && sup.router) sup.router.context = res.pct;
            chpStartOptimisticHandover();
            chpSig = "";
            chpPopSig = "";
            renderCalicoHead();
            renderRouterPendingBars();
          } else {
            toast(tx("calico.restartingApply", "Calico 正在重启应用新设置"));
          }
          api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
        } catch (err) {
          toast(pendingApplyHandoverErrText(err && err.code, err), "attn");
          api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
        } finally {
          if (!handedOver) {
            btn.disabled = false;
            btn.removeAttribute("aria-busy");
          }
        }
      }
      if (act === "login-retry") {
        if (btn.dataset.busy === "1") return;
        btn.dataset.busy = "1";
        btn.disabled = true;
        const retryLabel = btn.querySelector(".ask-login-retry-label");
        const retryIdleLabel = retryLabel ? retryLabel.textContent : "";
        if (retryLabel) retryLabel.textContent = tx("calico.askLoginRetryBusy", "正在重启，重连中…");
        try {
          await api("/api/super/router/restart", { method: "POST", body: { resume: true } });
          toast(tx("calico.askLoginRetryDone", "已触发重启：卡住的登录进程将被结束并重拉，新进程读取最新登录态"));
          api("/api/super").then((d) => {
            sup = normSup(d);
            renderSide();
            renderRouterPendingBars();
            if (view === "calico") renderSuper();
          }).catch(() => {});
          const retryCard = btn.closest(".ask, .ask-card, .router-auth-note");
          if (retryCard) retryCard.dataset.loginRetried = "1";
        } catch (err) {
          toast(err.message, "attn");
          if (retryLabel) retryLabel.textContent = retryIdleLabel;
          btn.dataset.busy = "";
          btn.disabled = false;
        }
        return;
      }
      if (act === "region-retry") {
        if (btn.dataset.busy === "1") return;
        btn.dataset.busy = "1";
        btn.disabled = true;
        const retryLabel = btn.querySelector(".ask-login-retry-label");
        const retryIdleLabel = retryLabel ? retryLabel.textContent : "";
        if (retryLabel) retryLabel.textContent = tx("calico.regionNotice.retryBusy", "正在重试…");
        try {
          await api("/api/super/router/restart", { method: "POST", body: {} });
          toast(tx("calico.regionNotice.retryDone", "已触发重试，排队中的消息将重新投递"));
          api("/api/super").then((d) => {
            sup = normSup(d);
            renderSide();
            renderRouterPendingBars();
            if (view === "calico") renderSuper();
          }).catch(() => {});
          const retryCard = btn.closest(".ask, .ask-card, .router-auth-note");
          if (retryCard) retryCard.dataset.loginRetried = "1";
        } catch (err) {
          toast(err.message, "attn");
          if (retryLabel) retryLabel.textContent = retryIdleLabel;
          btn.dataset.busy = "";
          btn.disabled = false;
        }
        return;
      }
      if (act === "open-engine-pop") {
        onbOpenHeadPop();
        return;
      }
      if (act === "copy-cli-cmd") {
        const cmd = btn.dataset.cmd || "";
        if (!cmd) return;
        const ok = await copyText(cmd);
        reportCopy(btn, ok);
        return;
      }
      if (act === "logout") {
        await doLogout();
      }
      if (act === "test-notify") {
        sendTestNotification();
      }
      if (act === "pause") {
        const cur = ((await fetchSettingsCached()) || {}).settings || {};
        const res = await api("/api/super/settings", { body: { settings: { ...cur, paused: !cur.paused } } });
        cacheSettingsData(res, true);
        toast(cur.paused ? tx("calico.resumedToast", "已恢复投递") : tx("calico.pausedToast", "已暂停投递"));
      }
      if (act === "auto") location.hash = "#/prefs";
      if (act === "open-prefs") location.hash = "#/prefs";
      if (act === "open-mobile-connect") openMobileConnectSheet?.();
      if (act === "quota") openQuota();
    } catch (err) { toast(err.message, "attn"); }
  });

  // ───────────────────────────── launching an agent (the new-session picker: 07g)
  // A launch's model choices from an agent's catalog: "" is its own default (named when known).
  function launchModelChoices(info) {
    const def = defaultModelName(info);
    return [{ id: "", name: def ? tx("calico.defaultWithVal", "默认（{val}）", { val: def }) : tx("common.default", "默认"),
      short: def ? tx("calico.defaultModelShort", "默认 · {name}", { name: def }) : tx("common.defaultModel", "默认模型"),
      sub: def ? tx("calico.nowModel", "现在是 {name}", { name: def }) : tx("calico.agentOwnSettingShort", "agent 自己的设置") },
    ...(info.models || []).map((m) => {
      const name = catalogModelName(m);
      return { id: m.id, name, sub: name !== m.id ? m.id : "" };
    })];
  }
  function launchModelOptions(info) {
    return launchModelChoices(info).map((m) =>
      `<option value="${esc(m.id)}"${m.short ? ` data-short="${esc(m.short)}"` : ""} data-sub="${esc(m.sub)}">${esc(m.name)}</option>`).join("");
  }
  // And its efforts for model ("" the default): none when it takes no effort of its own.
  function launchEffortOptions(info, kind, model) {
    const effs = effortsFor(info, kind, model);
    const defE = effs.includes(info.default_effort) ? info.default_effort : "";
    const html = `<option value="" data-short="${esc(defE || tx("effort.defaultShort", "默认强度"))}">${esc(tx("calico.defaultWithVal", "默认（{val}）", { val: defE || tx("effort.agentOwn", "agent 自己定") }))}</option>` +
        effs.map((e) => `<option value="${esc(e)}">${esc(e)}</option>`).join("");
    return { effs, html };
  }
  // Whether built-in agent k (canonical) can start on machine: it is listed there, or an installed
  // engine override runs it. Windows Codex only where the computer says it has it.
  function builtinAgentOn(k, machine) {
    const have = (state.machines || []).find((m) => m.id === machine)?.agents;
    if (k === "windows-codex" && !Array.isArray(have)) return false;
    if (!Array.isArray(have) || !(k in AGENT_LABEL) || have.includes(k)) return true;
    const ov = latestSettingsBase?.engine_overrides?.[k];
    return !!(builtinFileOverrideFor(k, machine)?.installed || ov?.command);
  }
  // A local Codex / Claude Code session opens as soon as its pane exists: asked {early: true},
  // the hub answers with the pane, then with how the launch went (earlyLaunchReply), as NDJSON
  // lines. This returns the first; the launch settles on its own after. Until then the pane
  // sends nothing (launchingPanes) and its first task shows as sending. A task that did not go
  // out comes back as the pane's draft; a launch gone wrong says so wherever the user is, and
  // never takes them back. Refused before the pane existed, it throws like api(). A final line that
  // says the task went in (sent) only adds its warning. opts.local: url is this hub's own (api()).
  // The first line names the conversation (sid): its page and draft are that from then on, on the
  // pane the launch ends up in too. opts.onLast(last, pane, key) sees the final line (null if the
  // answer broke off) once the pane may send, key its conversation's draft scope; returning true
  // says it told the user itself. opts.echo: the caller's actions say its messages show at once
  // (a launch's echo, an ended session's early), the first one too. The stand-in takes what the agent
  // being launched will: prompts, its terminal's keys and Ctrl-C (a local Codex / Claude Code's pane).
  // opts.target: a session command's (00b: url /api/session/{action}), body its input; opts.stub: the kind and cwd
  // the stand-in shows, when body has none. opts.op: a delivery's operation (00b; resume-send's first message):
  // each ask carries it, the same once signed in again; what the lines say of it settles first.later (as
  // echoPaneSend has it) for its composer to tell (bindComposer), never put back here; an error says its delivery.
  async function launchEarly(body, url, opts = {}) {
    const wrap = (input) => (opts.target ? { target: opts.target, input } : input), op = opts.op || "";
    const lost = (cause) => Object.assign(new Error(hubLostText(), { cause }), op ? { delivery: "unknown" } : {});
    let res;
    try {
      res = await fetch(url, { method: "POST", headers: { "Content-Type": "application/json", ...opHeaders(op) }, body: JSON.stringify(wrap({ ...body, early: true })), credentials: "same-origin", redirect: "manual", signal: opts.signal });
    } catch (err) {
      throw lost(err);
    }
    if (!/ndjson/.test(res.headers.get("Content-Type") || "")) {
      const plain = async () => {
        // Nothing ran: a delivery asks the same once more once signed in, and never past that (it never ran: rejected);
        // else api() signs in again first.
        if (isLocalAuth401(res)) {
          if (!op) return opts.current?.() === false ? null : api(url, { body: wrap(body), local: !!opts.local }); // null: no longer wanted
          if (opts.signedIn || (await restoreSessionState()) !== "ok") throw Object.assign(new Error("unauthorized"), { status: 401 });
          if (opts.current?.() === false) return null;
          return launchEarly(body, url, { ...opts, signedIn: true });
        }
        const data = liveSessionView(await res.json().catch(() => ({})));
        if (isGatewayAuth(res, data)) throw gatewayAuthError(res);
        if (isHubLost(res, data)) throw hubLostAnswer(res, data);
        if (!res.ok) throw Object.assign(new Error(data.error || `HTTP ${res.status}`), { status: res.status, code: data.code, data });
        return data;
      };
      return op ? delivered(plain()) : plain();
    }
    const reader = res.body.getReader(), dec = new TextDecoder();
    let buf = "";
    const next = async () => {
      let i;
      while ((i = buf.indexOf("\n")) < 0) {
        const { value, done } = await reader.read();
        if (done) return null;
        buf += dec.decode(value, { stream: true });
      }
      const line = buf.slice(0, i);
      buf = buf.slice(i + 1);
      return liveSessionView(JSON.parse(line));
    };
    // A delivery's answer broken off before its pane was named: it may be starting all the same (unknown).
    const first = op ? await next().catch(() => null) : await next();
    if (!first?.pane_id) throw lost();
    if (opts.onFirst && opts.current?.() === false) return null;
    const pane = first.pane_id, task = String(body.prompt || "").trim(), key = noteLaunch(first), as = opts.stub || body;
    const echo = !!opts.echo;
    const stub = { pane_id: pane, workspace_id: first.workspace_id, id: first.id, backend: first.backend, sid: first.sid || "", binding: first.binding, kind: as.kind, name: body.name || "", cwd: first.cwd || as.cwd || "", machine: "",
      is_agent: true, status: "starting", actions: { read: true, terminal: !first.backend, interrupt: true, approve: true, send: "prompt", echo } };
    let settle = null;
    launchingPanes.add(pane);
    launchStubs.set(pane, stub);
    // A brand new chat already has this turn in its thread, before the pane existed.
    if (opts.onFirst) opts.onFirst(first, key);
    else if (task) {
      // A delivery's echo is of the run the launch named: another run on the pane never shows or takes it.
      const sent = echoPaneSend(pane, task, () => new Promise((ok, fail) => { settle = { ok, fail }; }), echo, op ? first.binding : undefined);
      if (op) { first.later = sent; sent.catch(() => {}); }
      else sent.catch(() => { if (opts.current?.() !== false) paneComposer?.putBack(key, String(opts.draft ?? task).trim()); }); // opts.draft: as written
    }
    next().catch(() => null).then((last) => {
      if (opts.onFirst && opts.current?.() === false) return;
      launchingPanes.delete(pane);
      if (last?.error) {
        stub.status = "failed";
        if (stub.launch) stub.actions = { read: true, terminal: !first.backend };
        if (view === "pane" && current === pane) renderHead();
      }
      if (last?.pane_id && last.pane_id !== pane) {
        launchStubs.set(last.pane_id, { ...stub, pane_id: last.pane_id, workspace_id: last.workspace_id, binding: last.binding });
        if (stub.launch) launchStubs.delete(pane);
        launchSids.delete(pane); // the conversation left that pane: its page and draft go along
        noteLaunch({ ...last, sid: first.sid });
      }
      const told = opts.onLast?.(last, pane, key) === true;
      const why = last?.error ? tx("launch.failed", "启动失败：{err}", { err: last.error }) : last?.warning;
      // A delivery's first message as the final line says (an older Hub's: by sent), unknown with none: one that
      // never went in, or unknown, settles first.later failed, its composer telling the user (why, if refused).
      const d = op && (last ? last.delivery || (why && last.sent !== true ? "rejected" : "written") : "unknown");
      if (why && !told && d !== "rejected") toast(why, "attn");
      // No last line (the answer broke off): whether the task went out is unknown, so the echo
      // waits for the transcript and then says to check the terminal before resending.
      if (d === "rejected" || d === "unknown") settle?.fail(Object.assign(new Error(why || ""), { delivery: d }));
      else if (!op && why && last.sent !== true) settle?.fail(new Error(why));
      else settle?.ok();
      if (last?.pane_id && last.pane_id !== pane && view === "pane" && current === pane) location.hash = "#/p/" + encodeURIComponent(last.pane_id);
    });
    return first;
  }

  // Fork the open pane's session at message m (forkPane on the hub), opening the new pane as a
  // launch does: a final reply keeps its turn and leaves the composer empty; a question keeps
  // what came before it and comes back as the new pane's draft, never sent, once the hub has seen
  // the new pane run the fork and able to write it. One at a time per pane. session is the one m
  // was drawn from: the hub refuses if the pane holds another by now. A branch made but not opened
  // waits in history (history_id) with its draft: the toast leads there, and so does a page still
  // on the pane it was closed in. Left for elsewhere while it ran, the user stays there. Only from a pane
  // whose actions say fork; the branch, the same agent here, shows its messages at once as the pane did (echo).
  const forkingPanes = new Set();
  // A session whose launch failed waits in history (d.history_id): the toast says why and leads there, and so does a
  // page still on pane, the one it was closed in.
  function launchAside(d, pane = "", label = tx("common.view", "查看")) {
    const hid = d?.history_id ? String(d.history_id) : "";
    const open = () => { location.hash = "#/h/" + encodeURIComponent(hid); };
    if (hid) loadHistory({ force: true }).catch(() => {});
    toast(d?.error || tx("launch.failed", "启动失败：{err}", { err: "" }), "attn", hid ? { action: { label, run: open } } : null);
    if (hid && pane && view === "pane" && current === pane) open();
    return true;
  }
  async function forkPaneMsg(btn, m, session) {
    const past = view === "ext", v = past ? currentHistory() : view === "pane" ? find(current) : null;
    if (!session || !actsOf(v).fork || v.session !== session || v.hub) return;
    const cmd = past ? histCmd(v) : paneCmd(v), src = cmdKey(cmd);
    if (forkingPanes.has(src)) return;
    forkingPanes.add(src);
    btn.disabled = true;
    const draft = m.kind === "user" ? parseUserParts(m.text).bodyRaw : "";
    let failed = false;
    const aside = (d, pane) => launchAside({ ...d, error: d?.error || tx("fork.failed", "分叉没有成功") }, pane, tx("fork.viewBranch", "查看分支"));
    // key: the branch's own conversation, whichever pane it opened in.
    const settled = (last, pane, key) => {
      if (last?.error) {
        failed = true;
        aside(last, pane);
        return true;
      }
      if (draft.trim()) paneComposer?.putBack(key, draft);
    };
    try {
      const r = await launchEarly({ turn_id: m.turn_id || "", msg: m.kind, text: m.text || "", session, kind: v.kind, cwd: v.cwd || "", name: "" },
        past ? "/api/session/fork-history" : "/api/session/fork", { onLast: settled, echo: past || !!actsOf(v).echo, target: cmd.target, local: true });
      if (!r.starting) { // a plain answer (asked again after signing in): the launch is over
        if (r.warning) toast(r.warning, "attn");
        settled(r, r.pane_id, noteLaunch(r, v.hub));
      }
      if (!failed && (past ? view === "ext" && currentHistory()?.id === v.id : view === "pane" && current === v.pane_id)) location.hash = "#/p/" + encodeURIComponent(r.pane_id);
    } catch (err) {
      if (err.data?.history_id) aside(err.data);
      else toast(err.message, "attn");
    } finally {
      forkingPanes.delete(src);
      btn.disabled = false;
    }
  }

  const KB_FLIP_MIN_DELTA = 100;
  const KB_FLIP_MAX_DELTA = 360;
  const KB_FLIP_MS = 240;
  const KB_FLIP_TRANSITION = `transform ${KB_FLIP_MS}ms cubic-bezier(0.32, 0.72, 0, 1)`;
  // Cubic-bezier(0.32, 0.72, 0, 1) evaluator for iOS keyboard glide.
  function easeKbFlip(x) {
    if (x <= 0) return 0;
    if (x >= 1) return 1;
    let t = x;
    for (let i = 0; i < 5; i++) {
      const mt = 1 - t;
      const cx = 3 * mt * mt * t * 0.32 + 3 * mt * t * t * 0 + t * t * t;
      const dx = 3 * mt * mt * 0.32 + 6 * mt * t * (0 - 0.32) + 3 * t * t * (1 - 0);
      if (Math.abs(dx) < 1e-6) break;
      t = Math.min(1, Math.max(0, t - (cx - x) / dx));
    }
    const mt = 1 - t;
    return 3 * mt * mt * t * 0.72 + 3 * mt * t * t * 1 + t * t * t;
  }
  var lastVH = "";
  let lastVWNum = 0, lastVTop = "", setVHRAF = 0, setVHPinRAF = 0;
  let lastNarrow = null, lastBaseH = 0, lastSideLockH = "";
  var lastVHNum = 0, lastFH = 0, narrowBaseH = 0;
  var lastKI = -1, lastKT = -1, lastKbBottom = "", lastIsKbOpen = false;
  var lastBlurAt = 0, kbBlurCheckTimer = 0, kbBlurResetTimer = 0, kbBlurFollowupTimer = 0;
  var kbUnfocusedHealTimer = 0, mobileReturnHealTimer1 = 0, mobileReturnHealTimer2 = 0;
  var staleVVUntilNextFocus = false;
  let rootVHSyncTimer = 0, rootVHStale = false, vvLastHeightTickAt = 0, vvLastShrankAt = 0, vvSettleTimer = 0, vvCapTimer = 0;
  function clearKbFlip(opts = {}) {
    if (kbFlipRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(kbFlipRAF);
    }
    kbFlipRAF = 0;
    if (kbFlipTimer) {
      clearTimeout(kbFlipTimer);
      kbFlipTimer = 0;
    }
    if (kbFlipPrimary && kbFlipOnEnd) {
      kbFlipPrimary.removeEventListener?.("transitionend", kbFlipOnEnd);
      kbFlipPrimary.removeEventListener?.("transitioncancel", kbFlipOnEnd);
    }
    const sc = kbFlipScroller;
    const hadMargin = kbFlipScrollerMargin;
    const pinTop = kbFlipScrollerPinTop;
    const prevEls = kbFlipEls;
    kbFlipPrimary = null;
    kbFlipOnEnd = null;
    kbFlipDir = 0;
    kbFlipFocusedEl = null;
    kbFlipScroller = null;
    kbFlipScrollerStartY = 0;
    kbFlipScrollerTargetY = 0;
    kbFlipScrollerCurY = 0;
    kbFlipScrollerPinTop = -1;
    kbFlipScrollerMargin = false;
    kbFlipBars = [];
    kbFlipBarStartY = 0;
    kbFlipBarCurY = 0;
    kbFlipEls = [];
    for (const el of prevEls) {
      if (!el?.style) continue;
      el.style.transition = "";
      el.style.transform = "";
      el.style.willChange = "";
    }
    if (sc?.style && hadMargin) {
      sc.style.marginBottom = "";
      if (!opts.deferPin && pinTop >= 0 && sc.isConnected) {
        markProgrammaticScroll(140);
        sc.scrollTop = pinTop;
        if (view === "calico" && sc === viewScroller("calico")) syncCalicoResizeBaseline();
      }
    }
    $("#app")?.classList?.remove("kb-flip-open");
    if (opts.flushVH) {
      if (rootVHSyncPending) syncRootVHNow(true);
      if (deferredViewportMask && !vvTransitioning) {
        const pending = deferredViewportMask;
        deferredViewportMask = 0;
        scheduleLiveUpdates(pending);
      }
      ensureInlineVisibleAfterViewportSettle();
    }
  }
  function startKbFlipTransition(rafNow) {
    kbFlipRAF = 0;
    if (!kbFlipEls.length) {
      clearKbFlip({ flushVH: true });
      return;
    }
    if (kbFlipScroller) {
      let t0 = 0;
      const step = (now) => {
        kbFlipRAF = 0;
        if (!kbFlipEls.length) return;
        const ts = typeof now === "number" && now > 0 ? now : performance.now();
        if (!t0) t0 = ts - 16.67;
        const p = Math.min(1, Math.max(0, (ts - t0) / KB_FLIP_MS));
        if (p >= 1) {
          clearKbFlip({ flushVH: true });
          return;
        }
        const e = easeKbFlip(p);
        kbFlipBarCurY = kbFlipBarStartY * (1 - e);
        const barTr = `translate3d(0, ${kbFlipBarCurY.toFixed(2)}px, 0)`;
        for (const el of kbFlipBars) {
          if (el?.style && el.isConnected) el.style.transform = barTr;
        }
        if (kbFlipScroller?.style && kbFlipScroller.isConnected) {
          kbFlipScrollerCurY = kbFlipScrollerStartY + (kbFlipScrollerTargetY - kbFlipScrollerStartY) * e;
          kbFlipScroller.style.transform = `translate3d(0, ${kbFlipScrollerCurY.toFixed(2)}px, 0)`;
        }
        kbFlipRAF = requestAnimationFrame(step);
      };
      step(typeof rafNow === "number" && rafNow > 0 ? rafNow : performance.now());
      return;
    }
    for (const el of kbFlipEls) {
      if (!el?.style || !el.isConnected) continue;
      el.style.transition = KB_FLIP_TRANSITION;
      el.style.transform = "translate3d(0, 0, 0)";
    }
    kbFlipPrimary = kbFlipEls.find((e) => e?.isConnected) || null;
    if (kbFlipPrimary) {
      kbFlipOnEnd = (ev) => {
        if (ev && ev.target !== kbFlipPrimary) return;
        if (ev && ev.propertyName && ev.propertyName !== "transform") return;
        clearKbFlip({ flushVH: true });
      };
      kbFlipPrimary.addEventListener?.("transitionend", kbFlipOnEnd);
      kbFlipPrimary.addEventListener?.("transitioncancel", kbFlipOnEnd);
    }
    if (kbFlipTimer) clearTimeout(kbFlipTimer);
    kbFlipTimer = setTimeout(() => clearKbFlip({ flushVH: true }), KB_FLIP_MS + 70);
  }
  function readKbFlipPlan(deltaH, pinInfo) {
    if (document.activeElement?.id === "recent-find-input") return null;
    const deltaPx = Math.min(Math.abs(deltaH), KB_FLIP_MAX_DELTA);
    const dir = deltaH > 0 ? 1 : -1;
    const bars = [];
    let scroller = null;
    const pushVis = (arr, el) => {
      if (el && el.style && !el.hidden && el.offsetParent) arr.push(el);
    };
    if (activeWorkerKey) {
      if (wdDrawer?.classList?.contains("is-sheet-opening")) return null;
      const wdComp = $("#wd-composer");
      if (wdComp && !wdComp.hidden) pushVis(bars, wdComp);
      else pushVis(bars, $("#wd-peek-foot"));
    } else if (view === "calico") {
      pushVis(bars, $("#super-composer"));
      scroller = $("#super-thread")?.parentElement || null;
    } else if (view === "ext") {
      pushVis(bars, $("#x-composer"));
      pushVis(bars, $("#v-ext")?.querySelector?.(".ext-bar"));
      scroller = $("#x-thread")?.parentElement || null;
    } else if (view === "pane") {
      pushVis(bars, $("#composer"));
      const keysEl = $("#keys");
      if (keysEl && curMode() === "screen") pushVis(bars, keysEl);
    }
    let contentShiftPx = 0;
    let pinScrollTop = -1;
    let barStartY = dir > 0 ? -deltaPx : deltaPx;
    const midOpenReversal = dir > 0 && kbFlipDir < 0 && kbFlipScrollerMargin && scroller && scroller === kbFlipScroller;
    if (scroller && scroller.style && scroller.offsetParent) {
      if (midOpenReversal) {
        // Mid-open dismiss: reverse smoothly from current visual Y.
        contentShiftPx = Math.min(Math.abs(kbFlipScrollerCurY), deltaPx);
        barStartY = Math.min(0, -deltaPx + kbFlipBarCurY);
      } else if (dir > 0) {
        // Keyboard dismiss: compute scrollTop clamp delta without mutating it.
        const oldSH = scroller.scrollHeight;
        const oldCH = scroller.clientHeight;
        const oldST = scroller.scrollTop;
        const newMaxST = Math.max(0, oldSH - (oldCH + deltaH));
        const clampedST = Math.min(oldST, newMaxST);
        contentShiftPx = Math.min(Math.max(0, oldST - clampedST), deltaPx);
      } else if (pinInfo.has(scroller)) {
        // Hold pre-shrink height, GPU-glide up, then commit scrollTop.
        const { sh: oldSH, ch: oldCH, st: oldST } = pinInfo.get(scroller);
        let contentH = oldSH;
        if (oldSH <= oldCH + 1) {
          let childBottom = 0;
          for (const ch of scroller.children || []) {
            if (!ch || ch.hidden || !ch.offsetHeight) continue;
            childBottom = Math.max(childBottom, (ch.offsetTop || 0) + ch.offsetHeight);
          }
          if (childBottom > 0) contentH = childBottom;
        }
        const newCH = Math.max(0, oldCH - Math.abs(deltaH));
        const newMaxST = Math.max(0, contentH - newCH);
        contentShiftPx = Math.min(Math.max(0, newMaxST - oldST), deltaPx);
        pinScrollTop = newMaxST;
      }
    }
    if (contentShiftPx < 2) {
      scroller = null;
      contentShiftPx = 0;
      pinScrollTop = -1;
    }
    if (!bars.length && !scroller) return null;
    return { dir, deltaPx, barStartY, bars, scroller, contentShiftPx, pinScrollTop };
  }
  function beginKbFlip(plan) {
    clearKbFlip({ deferPin: true });
    if (!plan) return;
    const { dir, deltaPx, barStartY, bars, scroller, contentShiftPx, pinScrollTop } = plan;
    kbFlipDir = dir;
    kbFlipFocusedEl = document.activeElement || null;
    const startY = typeof barStartY === "number" ? barStartY : (dir > 0 ? -deltaPx : deltaPx);
    kbFlipBarStartY = startY;
    kbFlipBarCurY = startY;
    kbFlipBars = bars.slice();
    if (dir < 0) $("#app")?.classList?.add("kb-flip-open");
    for (const el of bars) {
      el.style.willChange = "transform";
      el.style.transition = "none";
      el.style.transform = `translate3d(0, ${startY}px, 0)`;
      kbFlipEls.push(el);
    }
    if (scroller && contentShiftPx >= 2) {
      kbFlipScroller = scroller;
      scroller.style.transition = "none";
      if (dir > 0) {
        kbFlipScrollerStartY = -contentShiftPx;
        kbFlipScrollerTargetY = 0;
        kbFlipScrollerCurY = -contentShiftPx;
        scroller.style.transform = `translate3d(0, ${-contentShiftPx}px, 0)`;
        kbFlipScrollerMargin = false;
        kbFlipScrollerPinTop = -1;
      } else {
        kbFlipScrollerStartY = 0;
        kbFlipScrollerTargetY = -contentShiftPx;
        kbFlipScrollerCurY = 0;
        scroller.style.marginBottom = `${-contentShiftPx}px`;
        scroller.style.transform = "translate3d(0, 0px, 0)";
        kbFlipScrollerMargin = true;
        kbFlipScrollerPinTop = pinScrollTop;
      }
      kbFlipEls.push(scroller);
    }
    kbFlipTimer = setTimeout(() => clearKbFlip({ flushVH: true }), KB_FLIP_MS + 110);
    if (typeof requestAnimationFrame === "function") {
      kbFlipRAF = requestAnimationFrame(startKbFlipTransition);
    } else {
      clearKbFlip({ flushVH: true });
    }
  }
  function hasViewportOverlayOpen() {
    return !!(
      activeThreadRoot || activeWorkerKey || notesOpen || superSearchOpen
      || pickOpen || dirCtx
      || ($("#file-view") && !$("#file-view").hidden)
      || ($("#lightbox") && $("#lightbox").open)
      || document.querySelector("dialog[open]")
    );
  }
  function hasWideRootVHOverlayOpen() {
    return !!(superSearchOpen || pickOpen || dirCtx || $("#lightbox")?.open || document.querySelector("dialog[open]"));
  }
  const isIPadTouchDevice = () => {
    const plat = typeof navigator !== "undefined" ? String(navigator.platform || "") : "";
    const ua = typeof navigator !== "undefined" ? String(navigator.userAgent || "") : "";
    const mtp = typeof navigator !== "undefined" ? Number(navigator.maxTouchPoints || 0) : 0;
    if (/iPad|iPhone|iPod/i.test(plat) || /iPad|iPhone|iPod/i.test(ua)) return true;
    return /Mac/i.test(plat) && mtp > 1;
  };
  // Resolve real drawable viewport height in narrow mode.
  // Never inflate from screen.height or a stale baseline: when iOS PWA WebKit
  // leaves both innerHeight and visualViewport.height shrunk after keyboard
  // dismiss, stretching #app beyond the real viewport clips content and hides
  // the bottom composer past the viewport edge.
  function resolveNarrowFullHeight(winH, vvH, zoomed = false) {
    return Math.max(winH > 0 ? winH : 0, (!zoomed && vvH > 0) ? vvH : 0);
  }
  const isTabletTouchLockEligible = () => isCoarsePrimary() || isIPadTouchDevice();
  function isKeyboardEditableEl(el) {
    if (!el) return false;
    const tag = String(el.tagName || "").toUpperCase();
    const nonKbType = /^(file|checkbox|radio|button|submit|reset|image|range|color|hidden)$/i;
    if (tag === "TEXTAREA") return !el.disabled && !el.readOnly;
    if (tag === "INPUT") {
      const type = String(el.type || el.getAttribute?.("type") || "text").trim();
      return !nonKbType.test(type) && !el.disabled && !el.readOnly;
    }
    if (el.isContentEditable) return true;
    if (typeof el.matches === "function") {
      if (el.matches("textarea, [contenteditable]")) return !el.disabled && !el.readOnly;
      if (el.matches("input")) {
        const type = String(el.type || el.getAttribute?.("type") || "text").trim();
        return !nonKbType.test(type) && !el.disabled && !el.readOnly;
      }
    }
    return false;
  }
  function isEditableFocused() {
    return isKeyboardEditableEl(document.activeElement);
  }
  function applyWideKeyboardInsets(kbTop, kbInset) {
    for (const sel of [".main", "#v-calico", "#file-view", "#worker-drawer", "#notes-pane", "#super-search"]) {
      const st = $(sel)?.style;
      if (typeof st?.setProperty !== "function") continue;
      if (st.getPropertyValue?.("--kb-top") !== kbTop) st.setProperty("--kb-top", kbTop);
      if (st.getPropertyValue?.("--kb-inset") !== kbInset) st.setProperty("--kb-inset", kbInset);
    }
  }
  function cancelUnfocusedViewportHeal() {
    if (kbUnfocusedHealTimer) { clearTimeout(kbUnfocusedHealTimer); kbUnfocusedHealTimer = 0; }
  }
  function cancelMobileReturnHealTimers() {
    if (mobileReturnHealTimer1) { clearTimeout(mobileReturnHealTimer1); mobileReturnHealTimer1 = 0; }
    if (mobileReturnHealTimer2) { clearTimeout(mobileReturnHealTimer2); mobileReturnHealTimer2 = 0; }
  }
  function forceResetStuckViewport(opts = {}) {
    if (isEditableFocused()) return false;
    const appEl = $("#app");
    const isN = narrow();
    const v = window.visualViewport;
    const vvH = (v && typeof v.height === "number" && v.height > 0) ? Math.round(v.height) : 0;
    const vvTop = v ? Math.max(0, Math.round(v.offsetTop || 0)) : 0;
    const zoomed = !!(v && typeof v.scale === "number" && v.scale > 1.02);
    if (zoomed) return false;
    const curScrollY = window.scrollY || 0;
    const curScrollX = window.scrollX || 0;
    const scheduleJumpSync = () => {
      if (view !== "calico" || opts.skipJump) return;
      if (typeof requestAnimationFrame === "function") {
        requestAnimationFrame(() => { if (view === "calico") updateSuperJump(); });
      } else {
        updateSuperJump();
      }
    };
    if (isN) {
      const winH = (typeof innerHeight === "number" && innerHeight > 0) ? Math.round(innerHeight) : 0;
      const fhNow = resolveNarrowFullHeight(winH, vvH, zoomed) || lastVHNum;
      const appHeightNum = appEl?.style?.height ? parseFloat(appEl.style.height) : 0;
      const vvGap = (vvH > 0 && fhNow > 0) ? (fhNow - vvH) : 0;
      // Narrow iOS form accessory bar / bottom toolbar (24px < gap <= 100px):
      // respect real visualViewport.height instead of pulling #app back to fh.
      const narrowAccessoryBar = vvGap > 24 && vvGap <= 100;
      const targetH = narrowAccessoryBar ? vvH : fhNow;
      const targetKbBottom = narrowAccessoryBar ? (vvGap + "px") : "0px";
      const vvStuck = vvGap > 100;
      const appStuck = targetH > 0 && (
        (lastVHNum > 0 && (narrowAccessoryBar ? Math.abs(lastVHNum - targetH) > 2 : Math.abs(lastVHNum - targetH) > 24))
        || (appHeightNum > 0 && (narrowAccessoryBar ? Math.abs(appHeightNum - targetH) > 2 : Math.abs(appHeightNum - targetH) > 24))
      );
      const vtopStuck = !!(lastVTop && lastVTop !== "0px");
      const wideInsetStuck = (lastKI > 0) || (lastKT > 0);
      const kbBottomStuck = !!(lastKbBottom && lastKbBottom !== targetKbBottom);
      const needsReset = !!(vvStuck || appStuck || vtopStuck || wideInsetStuck || kbBottomStuck || lastIsKbOpen || vvTop > 2);
      if (!needsReset) return false;
      if (isKbFlipActive()) clearKbFlip();
      if (vvStuck || vvTop > 2) staleVVUntilNextFocus = true;
      if (wideInsetStuck) {
        lastKI = 0;
        lastKT = 0;
        applyWideKeyboardInsets("0px", "0px");
      }
      if (targetH > 0) {
        if (appEl?.style) {
          appEl.style.height = targetH + "px";
          appEl.style.setProperty("--vtop", "0px");
        }
        lastVH = targetH + "px";
        lastVHNum = targetH;
        lastFH = fhNow;
        narrowBaseH = fhNow;
        lastVTop = "0px";
        lastKbBottom = targetKbBottom;
        rootVHStale = false;
        syncMobileOverlayInsets("0px", targetKbBottom);
        setRootVH(lastVH);
      }
      if (lastIsKbOpen) {
        lastIsKbOpen = false;
        appEl?.classList?.remove?.("is-kb-open");
      }
      try { window.scrollTo?.(0, 0); } catch {}
      scheduleJumpSync();
      activeJump?.scheduleRecheck?.();
      return true;
    }
    const winH = (typeof innerHeight === "number" && innerHeight > 0) ? Math.round(innerHeight) : 0;
    const mightBeStuck = (lastKI > 0) || (lastKT > 0) || lastIsKbOpen || (vvH > 0 && winH > 0 && vvH < winH - 40);
    if (!mightBeStuck) return false;
    const rawAppH = (appEl && !appEl.hidden && !appEl.style?.height && typeof appEl.clientHeight === "number" && appEl.clientHeight > 0)
      ? Math.round(appEl.clientHeight) : 0;
    const appHNow = rawAppH > 0 ? rawAppH : winH;
    const vvStuck = vvH > 0 && appHNow > 0 && vvH < appHNow - 40;
    if ((lastKI > 0) || (lastKT > 0) || vvStuck || lastIsKbOpen) {
      if (vvStuck || vvTop > 2) staleVVUntilNextFocus = true;
      lastKI = 0;
      lastKT = 0;
      applyWideKeyboardInsets("0px", "0px");
      if (lastIsKbOpen) {
        lastIsKbOpen = false;
        appEl?.classList?.remove?.("is-kb-open");
      }
      if (curScrollY > 0) {
        try { window.scrollTo?.(0, 0); } catch {}
      }
      scheduleJumpSync();
      activeJump?.scheduleRecheck?.();
      return true;
    }
    return false;
  }
  function scheduleUnfocusedViewportHeal(delayMs = 450) {
    cancelUnfocusedViewportHeal();
    kbUnfocusedHealTimer = setTimeout(() => {
      kbUnfocusedHealTimer = 0;
      if (!isEditableFocused()) forceResetStuckViewport();
    }, delayMs);
  }
  function resetWideKeyboardInsetsOnRoute() {
    if (isEditableFocused()) {
      const ae = document.activeElement;
      const aeView = ae?.closest?.(".view");
      const aeInHiddenSide = narrow() && !!document.body?.classList?.contains?.("show-main") && !!ae?.closest?.(".side");
      if ((aeView && (aeView.hidden || aeView.classList?.contains?.("is-parked"))) || aeInHiddenSide) {
        ae.blur?.();
      } else {
        return;
      }
    }
    if (narrow()) {
      forceResetStuckViewport({ skipJump: true });
      return;
    }
    if ((lastKI > 0) || (lastKT > 0)) {
      staleVVUntilNextFocus = true;
      lastKI = 0;
      lastKT = 0;
      applyWideKeyboardInsets("0px", "0px");
      const appEl = $("#app");
      if (lastIsKbOpen) {
        lastIsKbOpen = false;
        appEl?.classList?.remove?.("is-kb-open");
      }
      if ((window.scrollY || 0) > 0) {
        try { window.scrollTo?.(0, 0); } catch {}
      }
    }
  }
  function syncMobileOverlayInsets(vtop, kbBottom) {
    for (const sel of ["#login", "#super-search", "#toasts"]) {
      const st = $(sel)?.style;
      if (typeof st?.setProperty === "function" && st.getPropertyValue?.("--vtop") !== vtop) {
        st.setProperty("--vtop", vtop);
      }
    }
    const kbTargets = [dirPop, pickPop, $("#quota-popover")];
    if (typeof document?.querySelectorAll === "function") {
      for (const dlg of document.querySelectorAll("dialog")) {
        kbTargets.push(dlg);
        const dst = dlg?.style;
        if (typeof dst?.setProperty === "function" && dst.getPropertyValue?.("--vtop") !== vtop) {
          dst.setProperty("--vtop", vtop);
        }
      }
    }
    for (const el of kbTargets) {
      const st = el?.style;
      if (typeof st?.setProperty === "function" && st.getPropertyValue?.("--kb-bottom") !== kbBottom) {
        st.setProperty("--kb-bottom", kbBottom);
      }
    }
  }
  function applyWideBaseHeight(h) {
    for (const sel of [".side", "#side-full"]) {
      const st = $(sel)?.style;
      if (typeof st?.setProperty !== "function") continue;
      if (h) {
        if (st.getPropertyValue?.("--side-full-h") !== h) st.setProperty("--side-full-h", h);
      } else if (st.getPropertyValue?.("--side-full-h")) {
        st.removeProperty?.("--side-full-h");
      }
    }
  }
  function setVHProp(el, v) {
    const st = el?.style;
    if (typeof st?.setProperty === "function" && st.getPropertyValue?.("--vh") !== v) st.setProperty("--vh", v);
  }
  function syncElVH(el, v = lastVH) {
    const val = v || (typeof window !== "undefined" && window.innerHeight > 0 ? window.innerHeight + "px" : "");
    if (el && val) setVHProp(el, val);
  }
  function syncVHConsumers(v) {
    if (!v) return;
    for (const sel of [
      "#super-input", "#input", "#x-input", "#wd-input",
      "#file-view", "#worker-drawer", "#notes-pane",
      "#super-search", "#super-search-card", "#super-search-list",
      "#login", "#quota-popover", "#calico-head-pop", "#side-plugins-pop", "#hub-switch-pop", "#pending-list", "#cite-suggest",
      "#wd-topic-menu", "#wd-more-menu", "#tc-ctx-menu",
    ]) setVHProp($(sel), v);
    setVHProp(pickPop, v);
    setVHProp(dirPop, v);
    const lb = $("#lightbox");
    if (lb) {
      setVHProp(lb, v);
      setVHProp($(".lb-img", lb), v);
      setVHProp($(".lb-svg", lb), v);
    }
    if (typeof document?.querySelectorAll === "function") {
      for (const dlg of document.querySelectorAll("dialog")) setVHProp(dlg, v);
    }
    if ($("#file-view") && !$("#file-view").hidden) {
      setVHProp($("#file-view")?.querySelector?.(".att-video-el"), v);
      setVHProp($("#file-view")?.querySelector?.(".fv-html-sandbox"), v);
    }
    if ($("#worker-drawer") && !$("#worker-drawer").hidden) {
      syncStartupBriefVH($("#wd-thread"), lastVH || v);
    }
    if (view === "pane") {
      syncStartupBriefVH($("#thread"), lastVH || v);
    }
    if (document.body?.classList?.contains("reading-file")) {
      setVHProp($(".rv-video .att-video-el"), v);
      setVHProp($(".rv-container.is-csv .csv-stage"), v);
      setVHProp($("#rv-body .fv-html-sandbox"), v);
    }
  }
  const setRootVH = (v, opts = {}) => {
    if (!opts.consumersOnly) setVHProp(document.documentElement, v);
    syncVHConsumers(v);
  };
  function syncRootVHNow(force = false) {
    if (rootVHSyncTimer) { clearTimeout(rootVHSyncTimer); rootVHSyncTimer = 0; }
    if (!lastVH) return;
    const isN = narrow();
    if (!force && isN && isKbFlipActive() && !hasViewportOverlayOpen()) {
      rootVHSyncPending = true;
      return;
    }
    rootVHSyncPending = false;
    if (isN) {
      const writeRoot = rootVHStale || (force && !lastIsKbOpen);
      rootVHStale = false;
      setRootVH(lastVH, { consumersOnly: !writeRoot });
      return;
    }
    rootVHStale = false;
    setRootVH((!hasWideRootVHOverlayOpen() && lastBaseH > 0) ? (lastBaseH + "px") : lastVH);
  }
  let commentKbSettleTimer1 = 0, commentKbSettleTimer2 = 0;
  function cancelCommentKeyboardSettle() {
    if (commentKbSettleTimer1) { clearTimeout(commentKbSettleTimer1); commentKbSettleTimer1 = 0; }
    if (commentKbSettleTimer2) { clearTimeout(commentKbSettleTimer2); commentKbSettleTimer2 = 0; }
  }
  function scheduleCommentKeyboardSettle() {
    cancelCommentKeyboardSettle();
    const run = () => {
      setVH();
      ensureInlineVisibleAfterViewportSettle(true);
    };
    commentKbSettleTimer1 = setTimeout(() => { commentKbSettleTimer1 = 0; run(); }, 160);
    commentKbSettleTimer2 = setTimeout(() => { commentKbSettleTimer2 = 0; run(); }, 340);
  }
  function ensureInlineVisibleAfterViewportSettle(force = false) {
    const recentShrink = !!(vvLastShrankAt && performance.now() - vvLastShrankAt <= 1500);
    const kbNow = !!(lastIsKbOpen || lastKI > 0 || lastKT > 0);
    if (!force && !recentShrink) return;
    if (openInlineDecisionId) {
      let cur = getActiveInlineFocus();
      if (!cur && lastInlineFocusMeta?.id === openInlineDecisionId) {
        const sc = inlineScroller();
        if (sc?.isConnected) cur = { entryId: openInlineDecisionId, scroller: sc };
      }
      if (cur && cur.entryId === openInlineDecisionId && cur.scroller?.isConnected && (recentShrink || kbNow)) {
        ensureInlineCardVisible(cur.scroller, cur.entryId, { instant: true });
      }
      return;
    }
    if (view === "calico" && replyTo?.entry && (recentShrink || kbNow)) {
      const reDraftVisible = !$("#re-draft")?.hidden;
      if (inputHasFocus(superInputEl()) || reDraftVisible) {
        const sc = viewScroller("calico");
        if (sc?.isConnected) ensureReplyTargetVisible(sc, replyTo.entry, { instant: true });
      }
    }
  }
  function endViewportTransition() {
    if (vvSettleTimer) { clearTimeout(vvSettleTimer); vvSettleTimer = 0; }
    if (vvCapTimer) { clearTimeout(vvCapTimer); vvCapTimer = 0; }
    vvTransitioning = false;
    syncRootVHNow();
    if (deferredViewportMask && !isKbFlipActive()) {
      const pending = deferredViewportMask;
      deferredViewportMask = 0;
      scheduleLiveUpdates(pending);
    }
    ensureInlineVisibleAfterViewportSettle();
  }
  function noteViewportHeightTick() {
    const now = performance.now();
    const rapidBurst = vvLastHeightTickAt > 0 && (now - vvLastHeightTickAt) <= 120;
    vvLastHeightTickAt = now;
    if (rapidBurst) {
      vvTransitioning = true;
      if (!vvCapTimer) {
        vvCapTimer = setTimeout(() => {
          vvCapTimer = 0;
          if (vvTransitioning) endViewportTransition();
        }, 380);
      }
    }
    if (vvSettleTimer) clearTimeout(vvSettleTimer);
    vvSettleTimer = setTimeout(() => {
      vvSettleTimer = 0;
      if (vvTransitioning) endViewportTransition();
      else {
        syncRootVHNow();
        ensureInlineVisibleAfterViewportSettle();
      }
    }, 130);
  }
  let orientSettleUntil = 0, orientSyncRAF = 0, orientSyncTimer1 = 0, orientSyncTimer2 = 0;
  function setVH() {
    const v = window.visualViewport, isN = narrow();
    const appEl = $("#app");
    const nextVHNum = Math.round(v ? v.height : innerHeight);
    const nextVWNum = Math.round((v && typeof v.width === "number" && v.width > 0) ? v.width : innerWidth);
    const nextVTopNum = v ? Math.max(0, Math.round(v.offsetTop)) : 0;
    const rawWinH = (typeof innerHeight === "number" && innerHeight > 0) ? Math.round(innerHeight) : 0;
    const zoomed = !!(v && typeof v.scale === "number" && v.scale > 1.02);
    const widthChanged = !!lastVH && lastVWNum > 0 && Math.abs(nextVWNum - lastVWNum) > 2;
    const modeChg = lastNarrow !== null && lastNarrow !== isN;
    const anyEditable = isEditableFocused();
    const settlingOrientNarrow = isN && orientSettleUntil > 0 && performance.now() < orientSettleUntil && !anyEditable;
    const fh = isN
      ? (resolveNarrowFullHeight(rawWinH, nextVHNum, zoomed) || nextVHNum)
      : (rawWinH > 0 ? rawWinH : nextVHNum);

    const rawAppH = (!isN && !modeChg && appEl && !appEl.hidden && !appEl.style?.height
      && typeof appEl.clientHeight === "number" && appEl.clientHeight > 0)
      ? Math.round(appEl.clientHeight)
      : 0;
    const appH = !isN ? (rawAppH > 0 ? rawAppH : fh) : fh;
    const coarsePrimary = !isN && isCoarsePrimary();
    const tabletTouch = !isN && isTabletTouchLockEligible();
    const editable = !isN && anyEditable;
    let effVHNum = nextVHNum;
    let effVTopNum = nextVTopNum;
    const narrowVVGap = (isN && !zoomed && fh > 0 && nextVHNum > 0) ? (fh - nextVHNum) : 0;
    const narrowAccessoryBar = narrowVVGap > 24 && narrowVVGap <= 100;
    if (!lastVH && isN && !zoomed && !anyEditable && narrowVVGap > 100) {
      staleVVUntilNextFocus = true;
    }
    if (staleVVUntilNextFocus) {
      const recovered = anyEditable || widthChanged || modeChg || ((isN ? (nextVHNum >= fh - 24) : (nextVHNum >= appH - 20)) && nextVTopNum <= 2);
      if (recovered) {
        staleVVUntilNextFocus = false;
      } else if (narrowAccessoryBar) {
        effVHNum = nextVHNum;
        effVTopNum = nextVTopNum <= 2 ? nextVTopNum : 0;
      } else {
        effVHNum = isN ? fh : appH;
        effVTopNum = 0;
      }
    }
    if (!(effVHNum > 0)) return; // iOS tells of no height for a moment as an app comes back; the page keeps its own
    let nextBaseH = 0;
    let nextNarrowBaseH = 0;
    let nextSideLockH = "";
    if (!isN) {
      const maxCurH = Math.max(fh, appH, effVHNum);
      const settlingOrient = orientSettleUntil > 0 && performance.now() < orientSettleUntil && !editable && !lastKI;
      if (!lastBaseH || widthChanged || modeChg || settlingOrient) {
        nextBaseH = maxCurH;
      } else if (maxCurH >= lastBaseH) {
        nextBaseH = maxCurH;
      } else {
        const drop = lastBaseH - Math.min(fh, appH);
        const keepLock = (coarsePrimary && (editable || drop >= 100 || lastKI > 0 || lastVHNum < lastBaseH))
          || (tabletTouch && (editable || drop >= 100 || lastKI > 0 || lastVHNum < lastBaseH));
        nextBaseH = keepLock ? lastBaseH : maxCurH;
      }
      const kbActive = !zoomed && (Math.min(effVHNum, appH) < nextBaseH || effVTopNum > 0);
      const alwaysLockBase = coarsePrimary || (tabletTouch && typeof matchMedia === "function" && matchMedia("(hover: none)").matches);
      nextSideLockH = (alwaysLockBase || (tabletTouch && kbActive)) ? (nextBaseH + "px") : "";
    } else {
      const maxCurH = Math.max(fh, effVHNum);
      if (!narrowBaseH || widthChanged || modeChg || settlingOrientNarrow) {
        nextNarrowBaseH = maxCurH;
      } else if (maxCurH >= narrowBaseH) {
        nextNarrowBaseH = maxCurH;
      } else {
        const drop = narrowBaseH - maxCurH;
        const keepBase = anyEditable || (lastIsKbOpen && drop >= 100);
        nextNarrowBaseH = keepBase ? narrowBaseH : maxCurH;
      }
    }

    let visH = (!isN && !zoomed) ? Math.min(effVHNum, appH) : effVHNum;
    // Clamp anomalous keyboard insets.
    if (!isN && !zoomed && appH >= 360) {
      const minVisH = Math.min(200, Math.round(appH * 0.35));
      if (visH < minVisH) visH = minVisH;
    }
    const wideDismissGuard = !isN && !zoomed && !editable && !!kbBlurResetTimer && !widthChanged && !modeChg;
    if (wideDismissGuard && lastVHNum > 0 && visH < lastVHNum) {
      visH = Math.min(appH, lastVHNum);
    }
    const maxPan = !isN ? Math.max(0, appH - visH) : 0;
    let kt = (!isN && !zoomed) ? Math.min(effVTopNum, maxPan) : 0;
    if (wideDismissGuard && kt > lastKT) {
      kt = lastKT;
    }
    let ki = (!isN && !zoomed) ? Math.max(0, appH - visH - kt) : 0;
    // iPadOS wide PWA: appH (layout viewport) can recover before visualViewport.height
    // does when the keyboard dismisses. visH is held at lastVHNum above, so the raw
    // inset would spike by the whole desync distance and squeeze #v-calico to half
    // screen for a frame or two. The inset may recover downward during the guard
    // window, but must never grow back up until the guard ends or focus returns.
    if (wideDismissGuard && lastKI >= 0 && ki > lastKI) ki = lastKI;
    if (isN && !zoomed && !anyEditable && !widthChanged && !modeChg && lastBlurAt > 0 && fh - nextVHNum > 100 && lastVHNum > 0 && visH < lastVHNum) {
      visH = Math.min(fh, lastVHNum);
    }
    const kbBottomNum = (isN && !zoomed) ? Math.max(0, fh - visH - effVTopNum) : 0;
    const nextKbBottom = kbBottomNum + "px";
    const nextIsKbOpen = !zoomed && (isN
      ? (fh - visH > 100 || (nextNarrowBaseH > 0 && nextNarrowBaseH - visH > 100))
      : (ki > 40 || kt > 40 || (nextBaseH > 0 && appH < nextBaseH - 80)));
    narrowBaseH = nextNarrowBaseH;
    const nextVH = visH + "px";
    let nextVTop = effVTopNum + "px";
    const vhChanged = nextVH !== lastVH, vtopChanged = nextVTop !== lastVTop;
    const kbChg = ki !== lastKI || kt !== lastKT;
    const kbBottomChg = nextKbBottom !== lastKbBottom;
    const kbOpenChg = nextIsKbOpen !== lastIsKbOpen;
    const baseChg = nextBaseH !== lastBaseH, lockChg = nextSideLockH !== lastSideLockH;
    if (!isN) ensureDockedSidebarInteractive();
    const needWideDismissScrollReset = wideDismissGuard && !kt && (window.scrollY || 0) > 0;
    if (!vhChanged && !vtopChanged && !widthChanged && !modeChg && !kbChg && !kbBottomChg && !kbOpenChg && !baseChg && !lockChg && !needWideDismissScrollReset) return;
    const root = document.documentElement.style;
    const isInitial = !lastVH, prevVHNum = lastVHNum, deltaH = isInitial ? 0 : (visH - prevVHNum);
    const kbGrew = !isN && !isInitial && (ki > lastKI || kt > lastKT);
    const vhShrank = !isInitial && (deltaH < 0 || kbGrew);
    const wantKbFlip = vhChanged && !isInitial && !widthChanged
      && isN && !prefersReducedMotion() && !document.hidden
      && !vvTransitioning && !activeJump && Math.abs(deltaH) >= KB_FLIP_MIN_DELTA;

    // 1) Read phase (strictly before any DOM/style writes — zero forced synchronous reflow).
    let screenPinned = false, wdScreenPinned = false, kbFlipPlan = null, activeInline = null, activeReplyTarget = null;
    const pinTargets = [], pinInfo = new Map();
    const curScrollY = (!isN && !isInitial && !kt && (!ki || wideDismissGuard)) ? (window.scrollY || 0) : 0;
    const curNarrowScrollY = (isN && !isInitial && !anyEditable && !nextIsKbOpen && visH >= fh - 100) ? (window.scrollY || 0) : 0;
    const curAppScrollTop = (!isN && appEl) ? (appEl.scrollTop || 0) : 0;
    if (curNarrowScrollY > 0) nextVTop = "0px";
    const colSc = view === "calico" ? viewScroller("calico") : null;
    if ((vhChanged || widthChanged || kbGrew) && !isInitial) {
      if (vhShrank && !widthChanged) {
        activeInline = getActiveInlineFocus();
        if (!activeInline && openInlineDecisionId && lastInlineFocusMeta?.id === openInlineDecisionId) {
          const sc = inlineScroller();
          if (isVoidInlineFocus(document.activeElement, sc)) activeInline = { inp: null, entryId: openInlineDecisionId, scroller: sc };
        }
        if (!activeInline && view === "calico" && replyTo?.entry && colSc?.isConnected
          && (inputHasFocus(superInputEl()) || !$("#re-draft")?.hidden)) {
          activeReplyTarget = { entryId: replyTo.entry, scroller: colSc };
        }
      }
      screenPinned = view === "pane" && curMode() === "screen" && !!term?.buffer?.active && screenNearBottom();
      wdScreenPinned = !!activeWorkerKey && curWdMode() === "screen" && !!wdTerm?.buffer?.active && wdScreenNearBottom();
      if (vhShrank) {
        for (const el of document.querySelectorAll(".viewer, #log, #wd-thread, #wd-log")) {
          if (!el.offsetParent || (activeInline && activeInline.scroller === el) || (activeReplyTarget && activeReplyTarget.scroller === el)) continue;
          if (el === colSc && (!calicoStickBottom || activeJump || isCalicoAutoScrollLocked())) continue;
          const sh = el.scrollHeight, ch = el.clientHeight, st = el.scrollTop;
          if (sh - st - ch <= AT_BOTTOM_PX || (widthChanged && el === colSc && calicoStickBottom && !activeJump && !isCalicoAutoScrollLocked())) {
            pinTargets.push({ el, sh });
            pinInfo.set(el, { sh, ch, st });
          }
        }
      } else if (widthChanged && colSc && colSc.offsetParent && calicoStickBottom && !activeJump && !isCalicoAutoScrollLocked() && !(activeInline && activeInline.scroller === colSc)) {
        // Keep bottom-pinned chat glued across orientation change.
        pinTargets.push({ el: colSc, sh: colSc.scrollHeight });
      }
      if (wantKbFlip) {
        kbFlipPlan = readKbFlipPlan(deltaH, pinInfo);
        if (kbFlipPlan && kbFlipPlan.dir < 0 && kbFlipPlan.scroller) {
          for (let i = pinTargets.length - 1; i >= 0; i--) {
            if (pinTargets[i].el === kbFlipPlan.scroller) pinTargets.splice(i, 1);
          }
        }
      }
    }

    // 2) Write phase (style mutations only; zero post-write layout reads).
    const hadWideInsets = (lastKI > 0) || (lastKT > 0);
    if (vhChanged || widthChanged || modeChg) clearKbFlip({ deferPin: true });
    lastNarrow = isN; lastVWNum = nextVWNum; lastFH = fh; lastBaseH = nextBaseH; lastSideLockH = nextSideLockH; lastKI = ki; lastKT = kt;
    lastKbBottom = nextKbBottom;
    if (kbOpenChg) {
      lastIsKbOpen = nextIsKbOpen;
      appEl?.classList?.toggle?.("is-kb-open", nextIsKbOpen);
    }
    if (vhShrank && !widthChanged) vvLastShrankAt = performance.now();
    if (vhChanged) {
      lastVH = nextVH; lastVHNum = visH;
    }
    if (vtopChanged || curNarrowScrollY > 0) lastVTop = nextVTop;

    if (isN) {
      if (modeChg || hadWideInsets) {
        applyWideKeyboardInsets("0px", "0px");
        if (modeChg) applyWideBaseHeight("");
      }
      if (vhChanged || modeChg || widthChanged) {
        if (appEl?.style) appEl.style.height = nextVH;
        if (isInitial || modeChg || widthChanged || hasViewportOverlayOpen()) {
          if (rootVHSyncTimer) { clearTimeout(rootVHSyncTimer); rootVHSyncTimer = 0; }
          rootVHSyncPending = false;
          const consumersOnly = !isInitial && !widthChanged && !modeChg && nextIsKbOpen;
          if (!consumersOnly) rootVHStale = false;
          setRootVH(nextVH, { consumersOnly });
        } else {
          if ((kbOpenChg && !nextIsKbOpen) || (!nextIsKbOpen && Math.abs(deltaH) > 24)) {
            rootVHStale = true;
          }
          rootVHSyncPending = true;
          if (rootVHSyncTimer) clearTimeout(rootVHSyncTimer);
          rootVHSyncTimer = setTimeout(syncRootVHNow, 140);
        }
        if (!isInitial && vhChanged) noteViewportHeightTick();
      }
      if (vtopChanged || modeChg || curNarrowScrollY > 0) {
        if (appEl?.style) appEl.style.setProperty("--vtop", nextVTop);
        else root.setProperty("--vtop", nextVTop);
      }
      if (vtopChanged || kbBottomChg || modeChg || isInitial || curNarrowScrollY > 0) {
        syncMobileOverlayInsets(nextVTop, nextKbBottom);
      }
      if (curNarrowScrollY > 0) {
        try { window.scrollTo?.(0, 0); } catch {}
      }
    } else {
      if (appEl?.style) {
        if (appEl.style.height) appEl.style.height = "";
        if (appEl.style.getPropertyValue?.("--vtop")) appEl.style.removeProperty?.("--vtop");
      }
      if (modeChg || kbBottomChg) syncMobileOverlayInsets("0px", "0px");
      if (lockChg || modeChg || isInitial) applyWideBaseHeight(nextSideLockH);
      if (kbChg || modeChg || isInitial) {
        applyWideKeyboardInsets(kt + "px", ki + "px");
        if (hadWideInsets && ki === 0 && kt === 0 && view === "calico") {
          if (typeof requestAnimationFrame === "function") {
            requestAnimationFrame(() => { if (view === "calico") updateSuperJump(); });
          } else {
            updateSuperJump();
          }
        }
      }
      const ov = hasWideRootVHOverlayOpen();
      if (isInitial || baseChg || modeChg || ov) {
        if (rootVHSyncTimer) { clearTimeout(rootVHSyncTimer); rootVHSyncTimer = 0; }
        rootVHSyncPending = false;
        setRootVH(ov ? nextVH : (nextBaseH + "px"));
      }
      if (vhChanged) {
        if (activeWorkerKey) syncStartupBriefVH($("#wd-thread"), nextVH);
        if (view === "pane") syncStartupBriefVH($("#thread"), nextVH);
      }
      if (!isInitial && vhChanged) noteViewportHeightTick();
      if (curAppScrollTop > 0 && appEl) appEl.scrollTop = 0;
      if (curScrollY > 0) {
        try { window.scrollTo?.(0, 0); } catch {}
      }
    }
    if (kbFlipPlan) beginKbFlip(kbFlipPlan);

    // Watchdog for stuck keyboard splits when focus is gone.
    if (!zoomed && !anyEditable && ((isN && (fh - visH > 100 || nextIsKbOpen)) || (!isN && (ki > 40 || kt > 40)))) {
      if (!kbBlurResetTimer) scheduleUnfocusedViewportHeal(600);
    } else {
      cancelUnfocusedViewportHeal();
    }
    if (!isInitial && (vhChanged || vtopChanged || kbChg || curNarrowScrollY > 0)) {
      activeJump?.scheduleRecheck?.();
    }

    // 3) Post-layout pin phase (deferred to next clean frame; zero forced reflow).
    if (pinTargets.length || screenPinned || wdScreenPinned || (vhShrank && (activeInline || activeReplyTarget))) {
      const applyPin = () => {
        setVHPinRAF = 0;
        if (pinTargets.length) {
          markProgrammaticScroll(140);
          for (const { el } of pinTargets) {
            if (!el.isConnected) continue;
            const sh = el.scrollHeight;
            if (sh - el.scrollTop - el.clientHeight > 1) el.scrollTop = sh;
          }
        }
        if (screenPinned) { fitTerm(); term?.scrollToBottom?.(); }
        if (wdScreenPinned) { fitWdTerm(); wdTerm?.scrollToBottom?.(); }
        if (vhShrank && activeInline && openInlineDecisionId === activeInline.entryId) {
          if (!isInlineInputEl(document.activeElement) && isVoidInlineFocus(document.activeElement, activeInline.scroller)) focusInlineDecisionInput(activeInline.entryId);
          if (activeInline.scroller?.isConnected) ensureInlineCardVisible(activeInline.scroller, activeInline.entryId, { instant: true });
        }
        if (vhShrank && activeReplyTarget && replyTo?.entry === activeReplyTarget.entryId && activeReplyTarget.scroller?.isConnected) {
          ensureReplyTargetVisible(activeReplyTarget.scroller, activeReplyTarget.entryId, { instant: true });
        }
      };
      if (typeof requestAnimationFrame === "function") {
        if (setVHPinRAF) cancelAnimationFrame(setVHPinRAF);
        setVHPinRAF = requestAnimationFrame(applyPin);
      } else {
        applyPin();
      }
    }
  }
  function scheduleSetVH() {
    if (setVHRAF) return;
    if (typeof requestAnimationFrame === "function") {
      setVHRAF = requestAnimationFrame(() => { setVHRAF = 0; setVH(); });
    } else {
      setVH();
    }
  }
  function reconcileMobileViewportAfterReturn() {
    const opts = arguments[0] && typeof arguments[0] === "object" ? arguments[0] : null;
    if (isEditableFocused()) return;
    const healed = forceResetStuckViewport();
    if (narrow() && ((window.scrollY || 0) > 0 || (window.scrollX || 0) > 0 || opts?.afterExternalReturn)) {
      try { window.scrollTo?.(0, 0); } catch {}
    }
    scheduleSetVH();
    if (healed || opts?.afterExternalReturn) {
      cancelMobileReturnHealTimers();
      mobileReturnHealTimer1 = setTimeout(() => {
        mobileReturnHealTimer1 = 0;
        if (!isEditableFocused()) { forceResetStuckViewport(); scheduleSetVH(); }
      }, 180);
      mobileReturnHealTimer2 = setTimeout(() => {
        mobileReturnHealTimer2 = 0;
        if (!isEditableFocused()) { forceResetStuckViewport(); scheduleSetVH(); }
      }, 450);
    }
  }
  function cancelKbBlurWatchdogs() {
    if (kbBlurCheckTimer) { clearTimeout(kbBlurCheckTimer); kbBlurCheckTimer = 0; }
    if (kbBlurResetTimer) { clearTimeout(kbBlurResetTimer); kbBlurResetTimer = 0; }
    if (kbBlurFollowupTimer) { clearTimeout(kbBlurFollowupTimer); kbBlurFollowupTimer = 0; }
  }
  document.addEventListener("focusin", (e) => {
    const t = e.target;
    if (!isKeyboardEditableEl(t)) return;
    lastBlurAt = 0;
    const hadStaleVV = staleVVUntilNextFocus;
    staleVVUntilNextFocus = false;
    const hadWideDismissGuard = !narrow() && !!kbBlurResetTimer;
    cancelKbBlurWatchdogs();
    cancelUnfocusedViewportHeal();
    cancelMobileReturnHealTimers();
    if (activeJump && t.id !== "super-search-input") {
      cancelActiveJump();
    }
    if (hadWideDismissGuard || hadStaleVV) scheduleSetVH();
    if (isInlineInputEl(t) || (replyTo?.entry && (t === superInputEl() || inputHasFocus(superInputEl())))) {
      scheduleCommentKeyboardSettle();
    }
    if (!isKbFlipActive()) return;
    if (kbFlipDir > 0 || t !== kbFlipFocusedEl) clearKbFlip({ flushVH: true });
  }, true);
  document.addEventListener("focusout", (e) => {
    const t = e.target;
    if (!isKeyboardEditableEl(t)) return;
    lastBlurAt = performance.now();
    cancelCommentKeyboardSettle();
    cancelKbBlurWatchdogs();
    cancelUnfocusedViewportHeal();
    const runCheck = () => {
      kbBlurCheckTimer = 0;
      if (isEditableFocused()) return;
      if (narrow()) {
        try { window.scrollTo?.(0, 0); } catch {}
        scheduleSetVH();
      } else {
        scheduleSetVH();
      }
    };
    const runForceReset = () => {
      kbBlurResetTimer = 0;
      if (isEditableFocused()) return;
      forceResetStuckViewport();
      scheduleSetVH();
    };
    const runFollowupReset = () => {
      kbBlurFollowupTimer = 0;
      if (isEditableFocused()) return;
      forceResetStuckViewport();
    };
    kbBlurCheckTimer = setTimeout(runCheck, narrow() ? 120 : 160);
    kbBlurResetTimer = setTimeout(runForceReset, 380);
    kbBlurFollowupTimer = setTimeout(runFollowupReset, 750);
  }, true);
  // Heal silent iOS visualViewport restore on next tap.
  document.addEventListener("touchend", () => {
    if (isEditableFocused() || isKbFlipActive()) return;
    const v = window.visualViewport;
    if (narrow()) {
      const winH = (typeof innerHeight === "number" && innerHeight > 0) ? Math.round(innerHeight) : 0;
      const vvH = (v && typeof v.height === "number" && v.height > 0) ? Math.round(v.height) : 0;
      const zoomed = !!(v && typeof v.scale === "number" && v.scale > 1.02);
      if (zoomed) return;
      const fhNow = resolveNarrowFullHeight(winH, vvH, zoomed);
      if (fhNow > 0 && lastVHNum > 0 && (
        (fhNow - lastVHNum > 24 && (!vvH || vvH >= fhNow - 24))
        || (fhNow - lastVHNum > 100 && (!kbBlurResetTimer || vvH >= fhNow - 100))
      )) {
        forceResetStuckViewport();
        scheduleSetVH();
      }
    } else if (lastKI > 40 || lastKT > 40) {
      const vvH = (v && typeof v.height === "number" && v.height > 0) ? Math.round(v.height) : 0;
      const fhNow = (typeof innerHeight === "number" && innerHeight > 0) ? Math.round(innerHeight) : 0;
      if (!vvH || (fhNow > 0 && vvH >= fhNow - 20)) {
        forceResetStuckViewport();
        scheduleSetVH();
      }
    }
  }, { passive: true });
  if (isIOSCriOS()) {
    let criTouchX = 0, criTouchY = 0, criGuard = false, criScroller = null;
    const findVerticalScroller = (node) => {
      let cur = node;
      while (cur && cur !== document.body && cur !== document.documentElement) {
        if (cur.scrollHeight > cur.clientHeight + 1) {
          const ov = typeof getComputedStyle === "function" ? getComputedStyle(cur).overflowY : "";
          if (ov === "auto" || ov === "scroll" || ov === "overlay") return cur;
        }
        cur = cur.parentElement;
      }
      return null;
    };
    document.addEventListener("touchstart", (e) => {
      criGuard = false;
      criScroller = null;
      if (!e.touches || e.touches.length !== 1) return;
      const t = e.target;
      criTouchX = e.touches[0].clientX;
      criTouchY = e.touches[0].clientY;
      if (t?.closest?.(".calico-top, .d-head, .composer, .side-head")) {
        criGuard = true;
        return;
      }
      criScroller = findVerticalScroller(t);
      if (criScroller && criScroller.scrollTop <= 0) criGuard = true;
    }, { passive: true });
    document.addEventListener("touchmove", (e) => {
      if (!criGuard || !e.touches || e.touches.length !== 1) return;
      if (criScroller && criScroller.scrollTop > 0) { criGuard = false; return; }
      const dy = e.touches[0].clientY - criTouchY;
      const dx = e.touches[0].clientX - criTouchX;
      if (dy < -2) { criGuard = false; return; }
      if (dy > 4 && Math.abs(dy) >= Math.abs(dx) && e.cancelable) {
        e.preventDefault();
      }
    }, { passive: false });
    document.addEventListener("touchend", () => { criGuard = false; criScroller = null; }, { passive: true });
    document.addEventListener("touchcancel", () => { criGuard = false; criScroller = null; }, { passive: true });
  }
  function scheduleOrientationReconcile() {
    orientSettleUntil = performance.now() + 600;
    syncSideOverlayMode();
    scheduleSetVH();
    if (view === "calico") reanchorCalicoOnViewportChange(true);
    if (orientSyncRAF && typeof cancelAnimationFrame === "function") cancelAnimationFrame(orientSyncRAF);
    if (orientSyncTimer1) clearTimeout(orientSyncTimer1);
    if (orientSyncTimer2) clearTimeout(orientSyncTimer2);
    const reconcile = () => {
      syncSideOverlayMode();
      scheduleSetVH();
    };
    if (typeof requestAnimationFrame === "function") {
      orientSyncRAF = requestAnimationFrame(() => { orientSyncRAF = 0; reconcile(); });
    }
    orientSyncTimer1 = setTimeout(() => { orientSyncTimer1 = 0; reconcile(); }, 180);
    orientSyncTimer2 = setTimeout(() => { orientSyncTimer2 = 0; reconcile(); }, 420);
  }
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      if (isKbFlipActive()) clearKbFlip();
    } else {
      syncSideOverlayMode();
      syncDrawerScrimsForViewport({ force: true });
      reconcileMobileViewportAfterReturn({ afterExternalReturn: true });
      scheduleSetVH();
    }
  });
  window.visualViewport?.addEventListener("resize", scheduleSetVH);
  window.visualViewport?.addEventListener("scroll", scheduleSetVH);
  addEventListener("resize", scheduleSetVH);
  addEventListener("orientationchange", scheduleOrientationReconcile);
  addEventListener("pageshow", () => {
    syncSideOverlayMode();
    syncDrawerScrimsForViewport({ force: true });
    reconcileMobileViewportAfterReturn({ afterExternalReturn: true });
    scheduleSetVH();
  });
  addEventListener("focus", () => {
    if (!isEditableFocused()) reconcileMobileViewportAfterReturn({ afterExternalReturn: true });
  });
  setVH();

  // ───────────────────────────── boot
  // Out of the address, so neither a reload, a copied link nor Back brings them again.
  function dropParams(...names) {
    const q = new URLSearchParams(location.search), had = names.filter((k) => q.has(k));
    if (!had.length) return;
    had.forEach((k) => q.delete(k));
    history.replaceState(history.state, "", location.pathname + (q.size ? "?" + q : "") + location.hash);
  }
  function stripLaunchParams() {
    // Never forward credentials from retired invite links to a default plugin.
    const dropHash = /^#\/?peer_invite=/i.test(location.hash);
    if (!location.search && !dropHash) return;
    const q = new URLSearchParams(location.search);
    let dirty = dropHash;
    for (const k of ["lk_mobile_jump_to_browser", "lk_jump_to_browser", "peer_invite"]) {
      if (q.has(k)) { q.delete(k); dirty = true; }
    }
    if (!dirty) return;
    const rest = q.toString();
    history.replaceState(history.state, "", location.pathname + (rest ? "?" + rest : "") + (dropHash ? "" : location.hash));
  }
  var _sideHydrateRevealTimer = 0;
  function clearSideHydrating() {
    if (_sideHydrateRevealTimer) { clearTimeout(_sideHydrateRevealTimer); _sideHydrateRevealTimer = 0; }
    const sc = $(".side-scroll");
    if (sc?.classList) sc.classList.remove("is-side-hydrating", "is-side-reveal");
  }
  // One at a time. What throws before anything shows (on a snapshot an older page kept, say) leaves the offline card, and
  // the next try goes without the snapshot: never a blank page.
  function boot() {
    if (bootInFlight) return bootInFlight;
    const run = runBoot().catch((err) => {
      if (isLoginVisible() || booted) throw err;
      console.error(err);
      clearSnapCache();
      resetCachedHydration();
      $("#app").hidden = true;
      offlineBootPending = true;
      showBootOfflineOverlay("", true); // the page itself may be what is wrong, and out of date
      scheduleBootRetry();
    }).finally(() => { if (bootInFlight === run) bootInFlight = null; });
    return bootInFlight = run;
  }
  function bootShown() {
    cancelBootWatchdog();
    cancelBootRetry();
    hideBootOfflineOverlay();
  }
  async function runBoot() {
    clearSideHydrating();
    if (typeof clearNotebookColdHydrating === "function") clearNotebookColdHydrating(false);
    stripLaunchParams();
    takeReturnHub();
    const q = new URLSearchParams(location.search);
    const t = q.get("t"), code = q.get("pair");
    const hasAuthParam = !!(t || code);
    const early = window.__calicoBootSession;
    delete window.__calicoBootSession;

    if (hasAuthParam) {
      const isAccountSwitch = !!(code || (t && t.trim() !== authBackup.get()));
      if (isAccountSwitch) clearSnapCache();
      let authRedirect = "";
      dropParams("t", "pair");
      try { authRedirect = (code ? await pair(code) : await login(t)) || ""; }
      catch (err) {
        if (code) {
          loginPairFailed = true;
          $("#login-error").textContent = err.message;
        }
      }
      if (maybeRedirectToDefaultPlugin(authRedirect)) return;
    }

    const seqBeforeFetch = loginSeq; // another sign-in since has its own boot
    // Overlap the session check with painting the saved snapshot. The page
    // may throw on old cache data, so handle rejection even before the await.
    const preload = !hasAuthParam && !loginSeq && early && !early.signal.aborted ? early.response : null;
    const sessionP = api("/api/session", { timeout: 8000, preload }).then(() => null, (err) => err);

    // SWR instant paint from cached local snapshot.
    if (!hasAuthParam && !liveSuperSynced && !sup.entries.length) {
      const snap = readSnapCache();
      if (snap?.sup) {
        cachePreAuth = true;
        hydratedFromCache = true;
        userScrolledSinceCacheHydrate = false;
        calicoUserGestureSinceHydrate = false;
        sup = normSup(snap.sup, { skipSpill: true, hydrating: true });
        if (snap.state) setLocalState(snap.state);
        cachedUnreadFirstId = computeUnreadInfo(sup.entries, readCursorId).firstUnreadId || "";
        syncCalicoNotifyWatermark(sup.entries, false);
        $("#login").hidden = true;
        $("#app").hidden = false;
        const recentEl = $("#recent-list");
        const savedRecentH = Number(store.get("recentListH", 0)) || 0;
        if (recentEl?.style && savedRecentH > 0 && savedRecentH <= 600) {
          recentEl.style.minHeight = `${Math.round(savedRecentH)}px`;
        }
        setMode(mode);
        booted = false;
        view = undefined;
        route();
        booted = true;
        bootShown();
        warmComposerEditors();
      }
    }

    // A retry may already have the snapshot on screen.
    const paintedFromCache = !hasAuthParam && hydratedFromCache;
    const err = await sessionP;
    if (loginSeq !== seqBeforeFetch) return;
    if (err) {
      cachePreAuth = false;
      if (isLoginVisible()) return; // genuine 401/403 already switched to #login
      offlineBootPending = true;
      setConnDotState(false);
      if (!paintedFromCache) {
        showBootOfflineOverlay(err?.message);
      } else if (err?.gatewayAuth) toast(err.message, "attn");
      scheduleBootRetry();
      return;
    }
    cancelSessionAutoRecover();
    cancelLoginSelfHeal();
    cachePreAuth = false;
    if (paintedFromCache) {
      try { if (typeof observeThumbs === "function") observeThumbs($("#super-thread")); } catch {}
      try { if (typeof observeVideos === "function") observeVideos($("#super-thread")); } catch {}
    }
    offlineBootPending = false;
    loginPairFailed = false;
    $("#login-error").textContent = "";
    syncLoginTip();

    let stateSettled = false;
    let liveSt = null;
    const bootRoute = location.hash || (!narrow() && store.get("last", "#/calico")) || "";
    const bootAutoTab = parseAutoHashTab(location.hash);
    if (bootAutoTab) { autoTab = bootAutoTab; store.set("autoTab", autoTab); }
    if (bootRoute === "#/auto" || bootRoute.startsWith("#/auto?")) {
      if (autoTab === "integrations") warmAutoIntegrations();
      else if (autoTab === "settings") fetchSettingsCached().catch(() => null);
    } else if (bootRoute === "#/prefs" || bootRoute.startsWith("#/prefs?")) {
      fetchSettingsCached().catch(() => null);
    }
    apiEtags.delete("super");
    apiEtags.delete("state");
    const histBootP = loadHistory();
    const extBootP = loadExternal();
    const superP = api("/api/super", { etagKey: "super", timeout: 12000 }).then((r) => (r && !r._notModified ? r : null)).catch(() => null);
    const stateP = api("/api/state", { etagKey: "state", timeout: 12000 }).then((v) => {
      stateSettled = true;
      liveSt = (v && !v._notModified) ? v : null;
      return liveSt;
    }).catch(() => {
      stateSettled = true;
      return null;
    });
    // A cached pane lacks its session IDs, even on a boot retry. Fetch the
    // index now but join it only when boot has applied the live state.
    if (paintedFromCache) {
      projUI.liveReady = Promise.allSettled([bootInFlight, stateP]).then(() => {
        if (loginSeq === seqBeforeFetch) projUI.liveReady = null;
      });
    }
    const projectsRoute = bootRoute === "#/projects" || bootRoute.startsWith("#/projects/");
    if (!projectsRoute && typeof projSideBoot === "function") projSideBoot();
    loadAgentPlugins("").then((rec) => {
      if (loginSeq === seqBeforeFetch && booted && (rec?.plugins || []).length) {
        renderSide();
        renderTarget();
        renderCalicoHead();
      }
    }).catch(() => {});
    const liveSup = await superP;
    if (loginSeq !== seqBeforeFetch) return;
    if (liveSup?.plugins_summary) {
      if ((liveSup.plugins_summary.total || 0) > 0 && !pluginsPayload) {
        fetchAutoPlugins();
      } else if (!liveSup.plugins_summary.total && typeof clearSidePluginsCache === "function") {
        clearSidePluginsCache();
      }
    }
    if (!stateSettled) {
      await Promise.race([stateP, new Promise((r) => setTimeout(r, 40))]);
      if (loginSeq !== seqBeforeFetch) return;
    }

    if (paintedFromCache) {
      clearSideHydrating();
      if (typeof clearNotebookColdHydrating === "function") clearNotebookColdHydrating(false);
    }
    const reminderSeq = sessRemindSeq;
    if (liveSup) {
      applyLiveSuper(liveSup, { fromCacheReconcile: paintedFromCache, skipRender: !paintedFromCache, allowNotify: false, liveState: liveSt });
    } else if (liveSt) {
      setLocalState(liveSt);
      if (paintedFromCache) {
        renderSide();
        if (view === "calico") renderSuper({ noEnterAnim: true });
      }
      scheduleSnapCacheWrite();
    }
    if (!stateSettled) {
      stateP.then((lateSt) => {
        if (!lateSt || loginSeq !== seqBeforeFetch) return;
        setLocalState(lateSt);
        // Refresh the tree's live rows before a waiting index can use them.
        renderSide();
        scheduleLiveUpdates(LIVE_UPDATE_ENTRY | (view === "pane" ? LIVE_HEAD : 0) | (view === "calico" ? LIVE_SUPER : 0));
        scheduleSnapCacheWrite();
      });
    }
    loadHubs();
    checkUpdates();
    if (paintedFromCache) {
      connect();
      startQuota();
      if (view === "calico") {
        calicoBgHydrated = true;
        renderTarget(true);
        loadNotebook(false);
        resumeTopicAfterAuth();
      } else if (view) {
        view = undefined;
        route();
      }
    } else {
      const sideScrollEl = $(".side-scroll");
      if (sideScrollEl && !stateSettled) {
        sideScrollEl.classList.add("is-side-hydrating");
      } else {
        clearSideHydrating();
      }
      $("#login").hidden = true;
      $("#app").hidden = false;
      setMode(mode);
      connect();
      startQuota();
      booted = false;
      view = undefined;
      // Give the usable desktop sidebar a paint before laying out a long chat.
      if (liveSt && liveSup?.entries?.length && bootRoute === "#/calico" && !narrow() && !sideRailVisible() && !document.hidden) {
        renderSide();
        hideBootOfflineOverlay();
        await new Promise((resolve) => requestAnimationFrame(() => setTimeout(resolve)));
        if (loginSeq !== seqBeforeFetch) return;
      }
      if (view === undefined) route();
      booted = true;
      bootShown();
    }
    ncRestoreLaunch();
    scheduleAutoWarmup();
    warmComposerEditors();
    whenIdle(prefetchLazyFiles);
    if (projectsRoute && view !== "projects" && typeof projSideBoot === "function") projSideBoot();
    if (sessRemindSeq === reminderSeq) loadSessionReminders(); // a new reminder in liveSup already asked
    clearInterval(extTimer);
    Promise.allSettled([extBootP, histBootP]).then(() => {
      if (loginSeq !== seqBeforeFetch) return;
      const settleRecentH = () => {
        if (loginSeq !== seqBeforeFetch) return;
        const rl = $("#recent-list");
        if (!rl) return;
        if (rl.style?.minHeight) rl.style.minHeight = "";
        if (!narrow() && rl.offsetHeight > 0 && rl.offsetHeight <= 600) {
          store.set("recentListH", Math.round(rl.offsetHeight));
        }
      };
      if (typeof requestAnimationFrame === "function") requestAnimationFrame(settleRecentH);
      else settleRecentH();
    });
    if ($(".side-scroll")?.classList?.contains("is-side-hydrating")) {
      if (_sideHydrateRevealTimer) { clearTimeout(_sideHydrateRevealTimer); _sideHydrateRevealTimer = 0; }
      const finishSideHydration = () => {
        if (_sideHydrateRevealTimer) { clearTimeout(_sideHydrateRevealTimer); _sideHydrateRevealTimer = 0; }
        if (loginSeq !== seqBeforeFetch) return;
        const sc = $(".side-scroll");
        if (!sc || !sc.classList?.contains("is-side-hydrating")) return;
        try { renderSide(); } catch {}
        sc.classList.remove("is-side-hydrating");
        if (gmLive()) {
          sc.classList.add("is-side-reveal");
          setTimeout(() => { sc.classList?.remove("is-side-reveal"); }, 220);
        }
      };
      _sideHydrateRevealTimer = setTimeout(finishSideHydration, 450);
      Promise.allSettled([stateP, extBootP, histBootP]).then(() => {
        if (loginSeq !== seqBeforeFetch) return;
        if (typeof requestAnimationFrame === "function") requestAnimationFrame(finishSideHydration);
        else finishSideHydration();
      });
    }
    // Load custom identity, UI preferences (if not already delivered via /api/super) asynchronously.
    loadIdentity();
    if (typeof loadUIPrefs === "function" && !uiPrefsSynced) loadUIPrefs();
    // The hub answers the list from its own copy, so this is cheap.
    let tick = 0;
    extTimer = setInterval(() => { if (isLoginVisible() || document.hidden) return; loadExternal(); if (++tick % 3 === 0) loadHistory(); }, 3000);
    if (!SPLIT_PAGE) offerLocalApp();
  }

  // ───────────────────────────── account quota (quota.js, quota.css): its popover and the marks that open it, loaded
  // once the page is up, or as it is first asked for
  var quotaLoad = null;
  var quotaReady = false;
  var quotaEvent = null; // the latest pushed before quota.js could take it
  function initQuota() {
    const q = window.__calicoQuota;
    q.init({ api, toast, getContext: resolveActiveQuotaContext, getDispatchContext: resolveDispatchQuotaContext });
    quotaReady = true;
    if (quotaEvent) q.onEvent(quotaEvent);
    quotaEvent = null;
    return q;
  }
  function ensureQuotaLoaded() {
    if (!quotaLoad) {
      quotaLoad = loadLazyStyle("quota.css")
        .then(() => loadLazyScriptBundle("quota.js", () => window.__calicoQuota))
        .then(initQuota)
        .catch((err) => { quotaLoad = null; throw err; });
    }
    return quotaLoad;
  }
  // On each sign-in.
  function startQuota() {
    if (quotaReady) { initQuota(); return; }
    whenIdle(() => { ensureQuotaLoaded().catch(() => {}); });
  }
  function onQuotaEvent(data) {
    if (quotaReady) { window.__calicoQuota.onEvent(data); return; }
    quotaEvent = data;
    if (!quotaLoad) startQuota(); // also after a load that failed
  }
  function openQuota() {
    return ensureQuotaLoaded().then((q) => q.open(), (err) => toast(lazyFailText(err, tx("common.quotaLoadFailed", "订阅额度面板加载失败，请重试")), "attn"));
  }

  var shareCardLoadPromise = null;
  var shareCardScriptPromise = null;
  var shareCardOpenSeq = 0;
  function shareCardAssetUrl(fileName, refSel, refFile) {
    return lazyAssetUrl(fileName, refSel, refFile);
  }
  function isShareCardStyleReady() {
    const existing = document.querySelector?.('link[rel="stylesheet"][data-share-card-css], link[rel="stylesheet"][href*="share-card.css"]');
    return !!(existing && (existing.dataset?.loaded === "1" || existing.sheet));
  }
  function loadShareCardStyle(url) {
    const existing = document.querySelector?.('link[rel="stylesheet"][data-share-card-css], link[rel="stylesheet"][href*="share-card.css"]');
    if (existing) {
      if (existing.dataset?.loaded === "1" || existing.sheet) return Promise.resolve();
      return new Promise((resolve, reject) => {
        existing.addEventListener("load", () => { if (existing.dataset) existing.dataset.loaded = "1"; resolve(); }, { once: true });
        existing.addEventListener("error", () => {
          try { existing.remove?.(); } catch {}
          reject(lazyFileError("share-card"));
        }, { once: true });
      });
    }
    return new Promise((resolve, reject) => {
      const link = document.createElement("link");
      link.rel = "stylesheet";
      link.href = url;
      if (link.dataset) link.dataset.shareCardCss = "1";
      link.addEventListener("load", () => { if (link.dataset) link.dataset.loaded = "1"; resolve(); }, { once: true });
      link.addEventListener("error", () => {
        try { link.remove?.(); } catch {}
        reject(lazyFileError("share-card"));
      }, { once: true });
      const customLink = document.querySelector?.('link[rel="stylesheet"][href*="custom.css"]');
      if (customLink?.parentNode) customLink.parentNode.insertBefore(link, customLink);
      else (document.head || document.documentElement).appendChild(link);
    });
  }
  function loadShareCardScript(url) {
    if (window.__calicoShareCard?.open) return Promise.resolve(window.__calicoShareCard);
    if (shareCardScriptPromise) return shareCardScriptPromise;
    const sp = new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = url;
      script.async = true;
      script.addEventListener("load", () => {
        if (window.__calicoShareCard?.open) resolve(window.__calicoShareCard);
        else {
          try { script.remove?.(); } catch {}
          reject(new Error("share-card.js unavailable"));
        }
      }, { once: true });
      script.addEventListener("error", () => {
        try { script.remove?.(); } catch {}
        reject(lazyFileError("share-card"));
      }, { once: true });
      (document.head || document.body || document.documentElement).appendChild(script);
    }).finally(() => {
      if (shareCardScriptPromise === sp) shareCardScriptPromise = null;
    });
    shareCardScriptPromise = sp;
    return sp;
  }
  function ensureShareCardLoaded() {
    if (window.__calicoShareCard?.open && isShareCardStyleReady()) {
      window.__calicoShareCard?.init?.({ getContext: resolveShareCardContext, toast });
      return Promise.resolve(window.__calicoShareCard);
    }
    if (shareCardLoadPromise) return shareCardLoadPromise;
    const cssUrl = shareCardAssetUrl("share-card.css", 'link[rel="stylesheet"][href*="app.css"]', "app.css");
    const jsUrl = shareCardAssetUrl("share-card.js", 'script[src*="app.js"]', "app.js");
    const p = Promise.all([loadShareCardStyle(cssUrl), loadShareCardScript(jsUrl)])
      .then(([, apiObj]) => {
        const sc = apiObj || window.__calicoShareCard;
        if (!sc?.open) throw new Error("share-card unavailable");
        if (!isShareCardStyleReady()) throw new Error("share-card.css failed");
        sc.init?.({ getContext: resolveShareCardContext, toast });
        return sc;
      })
      .finally(() => {
        if (shareCardLoadPromise === p) shareCardLoadPromise = null;
      });
    shareCardLoadPromise = p;
    return p;
  }
  function openShareCardForEntry(entryId) {
    const id = String(entryId || "");
    const opts = arguments[1] && typeof arguments[1] === "object" ? arguments[1] : null;
    if (window.__calicoShareCard?.open && isShareCardStyleReady()) {
      window.__calicoShareCard?.init?.({ getContext: resolveShareCardContext, toast });
      window.__calicoShareCard?.open?.(id, opts);
      return Promise.resolve(true);
    }
    const seq = ++shareCardOpenSeq;
    return ensureShareCardLoaded().then(() => {
      if (seq !== shareCardOpenSeq) return false;
      window.__calicoShareCard?.open?.(id, opts);
      return true;
    }).catch((err) => {
      if (seq === shareCardOpenSeq) {
        toast(lazyFailText(err, tx("share.loadFailed", "分享卡组件加载失败，请重试")), "attn");
      }
      return false;
    });
  }

  var _panelsApi = null;
  var _panelsLoadPromise = null;
  var _panelsActionSeq = 0;
  function buildAppPanelsHost() {
    return {
      fn: {
        $, $$, AGENT_LABEL, ago, agyRejectsEffort, allKnownWorkers, api, applyAutoBodyMode,
        applyComposerDispatchBarPref, applyDelegateDecisionPref, applyLook, archiveForWorker, askUser, AT_BOTTOM_PX,
        authFetch, autoCache, base, bindDrawerSheetDrag, builtinFileOverrideFor, cacheSettingsData, calicoAvatarImgHTML,
        canApplyQueuedAutoUpdate, cancelQueuedUpdate, canTransitionDisplay, checkUpdates, chpCancelSettingsRefresh,
        chpHandleLiveRouter, chpSyncSettingsBase, cleanUpdateError, closeDirPick, closePick,
        composerDispatchBarEnabled, computeInboxSig, computeSettingsPlgSig, computeSettingsSig, computeTimersSig, copy,
        copyText, curLang, currentHubBaseUrl, currentHubDisplayName, defaultModelName, DELEGATE_DECISION_MAX_RUNES,
        delegateDecisionCustomLabel, delegateDecisionDefaultLabel, delegateDecisionEnabled, delegateDecisionPrefSig,
        devRename, drawNextShuffledIdx, effectiveAgentLastError, effortsFor, ENGINE_OVERRIDE_ROWS,
        enhanceDirInput, esc, fetchAutoPlugins, fetchSettingsCached, filteredInboxTriggers, flashCopyButtonOk,
        flushPhraseCustomHubSync, FONTS, catalogModelName, modelNameOf, getAgentByName, gmIn, gmKeyed,
        gmLive, gmSw, handleHubSwitchClick, hasDistinctThinkingPhrases, hubSwitchExtSVG, hydrateRichContent,
        identityDisplayName, identityErrorText, identityPreviewImgHTML, identityProfile, INBOX_PAGE_SIZE, inboxExpanded,
        inboxTextId, inferBrandGlyphKey, inspectCustomThinkingPhrases, INT_ICONS, intModal, isAppPanelsLoaded,
        isIMEComposing, isLoginVisible, isLoopbackHostname, isOld, isPostCompositionSafariEnter, isRelease,
        isWorkerAborted, jumpToEntry, kb, KIND_LABEL, loadAgentPlugins, loadAuto, loadExternal, loadHistory, loadHubs,
        loadLarkStatus, loadNotebook, loadUIPrefs, locInt, machineDisplay, markProgrammaticScroll, md, memDoneState,
        memFileCache, memImportFile, modelInfoResolved, modelsFor, narrow, newCode, normalizeAutoTab, normalizePrefsTab,
        normalizeProactiveIntervalJS, normalizeThinkingPhrasePack, normalizeThinkingPhraseRaw, normModelKind, normSup,
        notifyEnvState, openAuto, openFile, openWorkerFromAnywhere, openWorkerFromLink, pad2, pairing, paneOf,
        parseSafeHubUrl, parseSafePluginProxyUrl, patchHubSettings, patchSettingsPluginsInPlace, PI_THINKING_SUFFIX_RE,
        plgSig, pluginCanOpenWeb, pluginCatalogByMachine, pluginCleanSummary, pluginGlyphKey, pluginIconSVG,
        pluginKindLabel, pluginLabelOf, pluginOpenWebHref, pluginSourceTypeLabel, pluginStateLabel,
        prefersReducedMotion, prefs, processAvatarFile, RECOMMENDED_ROUTINE_DEFAULTS, RECOMMENDED_ROUTINE_TOTAL,
        recommendedRoutinesFrom, refPillsHtml, remote, renderCalicoHead, renderRouterPendingBars, renderSide,
        renderSidePluginPages, renderSuper, renderTarget, renderUpdateEntry, replaceHash, requestHubUpdate,
        resetSuperWorkingPhraseDeck, resetUpdateFlow, resolveThinkingPhrasePool, restoreSimpleScroll, route, ROUTER,
        runeCount, saveIdentityPatch, schedulePhraseCustomHubSync, scheduleUnparkSuperRows,
        setLocalState, setMode, setText, showLogin, SOURCE_LABEL, SOURCE_ZH, standalonePluginsFor, STATUS_LABEL, store,
        stripThreadMarkdownLine, superWorkingPoolSig, supportsTopLayerExit, syncThemePickerUI, syncDevModeUI,
        syncDispatchBarSwitchUI, syncPendingUpdateFromServer, syncPick, syncPrefsTabsUI,
        syncUIPrefsPatch, THINKING_PHRASE_MAX_LINES, THINKING_PHRASE_MAX_RUNES, THINKING_PHRASE_PACKS, tilde,
        tildeForMachine, timeoutSignal, timerForm, timerModal, timerRunsOpen, title, toast, TOAST_OK, TOAST_WARN, trackIME,
        triggerBlobDownload, tx, UPDATE_REQ_OPTS, updateFlow, updateQueuedLabel, updateQueuedNoteText,
        validateDelegateDecisionLabel, viewScroller, waitForNodesReconnect, when, workerDisplayName, workerLabelOf,
        workerStatus,
      },
      s: {
        get view() { return view; }, set view(v) { view = v; },
        get state() { return state; }, set state(v) { state = v; },
        get sup() { return sup; }, set sup(v) { sup = v; },
        get autoTab() { return autoTab; }, set autoTab(v) { autoTab = v; },
        get prefsTab() { return prefsTab; }, set prefsTab(v) { prefsTab = v; },
        get mode() { return mode; }, set mode(v) { mode = v; },
        get superWorkingTurnActive() { return superWorkingTurnActive; }, set superWorkingTurnActive(v) { superWorkingTurnActive = v; },
        get uiPrefsSynced() { return uiPrefsSynced; }, set uiPrefsSynced(v) { uiPrefsSynced = v; },
        get phraseCustomSyncTimer() { return phraseCustomSyncTimer; }, set phraseCustomSyncTimer(v) { phraseCustomSyncTimer = v; },
        get phraseCustomPendingVal() { return phraseCustomPendingVal; }, set phraseCustomPendingVal(v) { phraseCustomPendingVal = v; },
        get intPayload() { return intPayload; }, set intPayload(v) { intPayload = v; },
        get pluginsPayload() { return pluginsPayload; }, set pluginsPayload(v) { pluginsPayload = v; },
        get pluginsFetchGen() { return pluginsFetchGen; }, set pluginsFetchGen(v) { pluginsFetchGen = v; },
        get pluginsFetchPromise() { return pluginsFetchPromise; }, set pluginsFetchPromise(v) { pluginsFetchPromise = v; },
        get intModalKind() { return intModalKind; }, set intModalKind(v) { intModalKind = v; },
        get intModalDraft() { return intModalDraft; }, set intModalDraft(v) { intModalDraft = v; },
        get inboxThread() { return inboxThread; }, set inboxThread(v) { inboxThread = v; },
        get inboxRoutesOpen() { return inboxRoutesOpen; }, set inboxRoutesOpen(v) { inboxRoutesOpen = v; },
        get inboxRenderLimit() { return inboxRenderLimit; }, set inboxRenderLimit(v) { inboxRenderLimit = v; },
        get memEditing() { return memEditing; }, set memEditing(v) { memEditing = v; },
        get memData() { return memData; }, set memData(v) { memData = v; },
        get memQuery() { return memQuery; }, set memQuery(v) { memQuery = v; },
        get memPreSearchOpen() { return memPreSearchOpen; }, set memPreSearchOpen(v) { memPreSearchOpen = v; },
        get memSearchRemote() { return memSearchRemote; }, set memSearchRemote(v) { memSearchRemote = v; },
        get pickOpen() { return pickOpen; },
        get dirCtx() { return dirCtx; },
        get pendingJumpEntry() { return pendingJumpEntry; }, set pendingJumpEntry(v) { pendingJumpEntry = v; },
        get chpEngines() { return chpEngines; }, set chpEngines(v) { chpEngines = v; },
        get chpEnginesLoaded() { return chpEnginesLoaded; }, set chpEnginesLoaded(v) { chpEnginesLoaded = v; },
        get chpPendingModelName() { return chpPendingModelName; }, set chpPendingModelName(v) { chpPendingModelName = v; },
        get chpPopSig() { return chpPopSig; }, set chpPopSig(v) { chpPopSig = v; },
        get recommendedBase() { return recommendedBase; }, set recommendedBase(v) { recommendedBase = v; },
        get recommendedFoldOpen() { return recommendedFoldOpen; }, set recommendedFoldOpen(v) { recommendedFoldOpen = v; },
        get latestSettingsBase() { return latestSettingsBase; }, set latestSettingsBase(v) { latestSettingsBase = v; },
        get booted() { return booted; },
        get devAddr() { return devAddr; }, set devAddr(v) { devAddr = v; },
        get devHubAddOpen() { return devHubAddOpen; }, set devHubAddOpen(v) { devHubAddOpen = v; },
        get devAutoUpdate() { return devAutoUpdate; }, set devAutoUpdate(v) { devAutoUpdate = v; },
        get devPayload() { return devPayload; }, set devPayload(v) { devPayload = v; },
        get devTimer() { return devTimer; }, set devTimer(v) { devTimer = v; },
        get hubRestartWaitInFlight() { return hubRestartWaitInFlight; },
        get hubs() { return hubs; }, set hubs(v) { hubs = v; },
        get inboxLoadSeq() { return inboxLoadSeq; }, set inboxLoadSeq(v) { inboxLoadSeq = v; },
        get lastVersionCheckAt() { return lastVersionCheckAt; }, set lastVersionCheckAt(v) { lastVersionCheckAt = v; },
        get versionInfo() { return versionInfo; }, set versionInfo(v) { versionInfo = v; },
        get versionRetries() { return versionRetries; }, set versionRetries(v) { versionRetries = v; },
      },
    };
  }
  function mountAppPanelsIfRegistered() {
    if (_panelsApi) return _panelsApi;
    if (typeof window.__calicoRegisterPanels === "function") {
      _panelsApi = window.__calicoRegisterPanels(buildAppPanelsHost());
    }
    return _panelsApi;
  }
  function isAppPanelsLoaded() {
    return !!mountAppPanelsIfRegistered();
  }
  // A lazy file didn't come: the Hub is away (its stream, once open, is not), or just this file failed.
  const lazyFileError = (fileName) => sseEverOpened && liveEv?.readyState !== esOpenState() ? hubLostError() : new Error(`${fileName} failed`);
  // The same for the user; a Hub updated meanwhile has the files of its own build only (server.go's static).
  function lazyFailText(err, otherText) {
    if (err?.hubLost) return err.message;
    return document.getElementById("update-bar") ? tx("common.pageOutdated", "Calico 已更新，刷新页面后再打开") : otherText;
  }
  var requestedScripts = new Set();
  function loadLazyScriptBundle(fileName, mountFn) {
    requestedScripts.add(fileName);
    return new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = assetUrl(fileName);
      script.async = true;
      script.addEventListener("load", () => {
        let apiObj = null;
        try { apiObj = mountFn(); } catch (err) { console.error(err); }
        if (apiObj) resolve(apiObj);
        else {
          try { script.remove?.(); } catch {}
          reject(new Error(`${fileName} unavailable`));
        }
      }, { once: true });
      script.addEventListener("error", () => {
        try { script.remove?.(); } catch {}
        reject(lazyFileError(fileName));
      }, { once: true });
      (document.head || document.body || document.documentElement).appendChild(script);
    });
  }
  function whenIdle(fn) {
    if (typeof requestIdleCallback === "function") requestIdleCallback(fn, { timeout: 1200 });
    else setTimeout(fn, 350);
  }
  // Warm one script at a time after paint. Keep a copy for a page left
  // open over a Hub update, without running any of the modules yet.
  var lazyFilesPrefetched = false;
  function canPrefetchScripts() {
    const connection = globalThis.navigator?.connection;
    return !connection?.saveData && !["slow-2g", "2g"].includes(connection?.effectiveType);
  }
  async function prefetchLazyFiles() {
    if (lazyFilesPrefetched || !canPrefetchScripts()) return;
    lazyFilesPrefetched = true;
    const first = ["pane", "ext", "file"].includes(view) ? "app-viewer.js"
      : view === "projects" ? "app-projects.js" : "app-panels.js";
    for (const file of [first, ...Object.keys(globalThis.__calicoAssets || {})]) {
      if (!/^app-.*\.js$/.test(file) || requestedScripts.has(file)) continue;
      requestedScripts.add(file);
      // WebKit can download a fetch() response again for a <script>. Use
      // the script destination and preload there since it lacks prefetch.
      await new Promise((resolve) => {
        const link = document.createElement("link");
        link.rel = link.relList?.supports?.("prefetch") ? "prefetch" : "preload";
        link.as = "script";
        link.fetchPriority = "low";
        link.href = assetUrl(file);
        // An ignored hint may fire no event. Let the queue advance without
        // cancelling a slow download that can still complete.
        const timer = setTimeout(resolve, 5000);
        link.onload = link.onerror = () => { clearTimeout(timer); link.remove(); resolve(); };
        (document.head || document.body || document.documentElement).appendChild(link);
      });
    }
  }
  // Before the user's own stylesheet, whose rules win.
  function loadLazyStyle(fileName) {
    return new Promise((resolve, reject) => {
      const link = document.createElement("link");
      link.rel = "stylesheet";
      link.href = assetUrl(fileName);
      link.addEventListener("load", resolve, { once: true });
      link.addEventListener("error", () => { link.remove?.(); reject(lazyFileError(fileName)); }, { once: true });
      const custom = document.querySelector?.('link[rel="stylesheet"][href*="custom.css"]');
      if (custom?.parentNode) custom.parentNode.insertBefore(link, custom);
      else document.head.appendChild(link);
    });
  }
  function ensureAppPanelsLoaded() {
    if (mountAppPanelsIfRegistered()) return Promise.resolve(_panelsApi);
    if (_panelsLoadPromise) return _panelsLoadPromise;
    const p = loadLazyScriptBundle("app-panels.js", mountAppPanelsIfRegistered).finally(() => {
      if (_panelsLoadPromise === p) _panelsLoadPromise = null;
    });
    _panelsLoadPromise = p;
    return p;
  }
  function yieldLazyOpenFrame() {
    if (typeof document === "undefined" || document.hidden) return Promise.resolve();
    if (typeof Document !== "function" || !(document instanceof Document)) return Promise.resolve();
    if (typeof requestAnimationFrame === "function") {
      return new Promise((resolve) => requestAnimationFrame(() => resolve()));
    }
    if (typeof scheduler !== "undefined" && typeof scheduler.yield === "function") {
      return scheduler.yield();
    }
    return new Promise((resolve) => setTimeout(resolve, 0));
  }
  function runLazyPanelAction(methodName, args, opts = {}) {
    if (typeof cancelParkedSuperTimer === "function") cancelParkedSuperTimer();
    const apiObj = mountAppPanelsIfRegistered();
    if (apiObj && typeof apiObj[methodName] === "function") {
      return apiObj[methodName](...args);
    }
    const seq = ++_panelsActionSeq;
    return ensureAppPanelsLoaded().then((loaded) => yieldLazyOpenFrame().then(() => {
      if (opts.guarded && seq !== _panelsActionSeq) return false;
      return loaded?.[methodName]?.(...args);
    })).catch((err) => {
      if (!opts.silent && (!opts.guarded || seq === _panelsActionSeq)) {
        toast(lazyFailText(err, tx("common.panelLoadFailed", "面板组件加载失败，请重试")), "attn");
      }
      return false;
    });
  }

  var _workerApi = null;
  var _workerLoadPromise = null;
  var _workerActionSeq = 0;
  function cancelPendingLazyWorkerOpen() {
    _workerActionSeq++;
  }
  function buildAppWorkerHost() {
    return {
      fn: {
        $, actsOf, agentLabelOf, allKnownEntries, anchorPopover, answerLiveChoice, answerLiveKey, api, askUnsent, applyCalicoPos,
        applyDrawerReturnOnOpen, archiveForWorker, armThreadBottomPin, askHTML, askSettled, asSent,
        beginCalicoLayoutLock, bindComposer, bindDrawerSheetDrag, bindTermScrollUX, bindTermUX,
        bindThreadScrollPinAbort, blockedWorkerLabel, cancelBriefAutoCollapse, cancelChatDraw,
        cancelThreadScrollPin, cancelThreadStreamPacer, captureCalicoPos,
        captureCalicoVisualShift, captureDesktopDrawerMetrics, captureDrawerResizeSnapshot, captureWdSkelOpacity,
        cleanLabel, cleanLog, cleanTopicText, clearDrawerReturnStack, clearEarlierLoadTimers, clearKbFlip,
        clearMobileSheetOpen, clearPopoverAnchorStyles, clearPreStagedDesktopDrawer, clearSheetDismissMotion,
        clearSheetWillChange, clearStartupFallback, clearThreadEarlierCache, clearWdContentReveal, clearWdSkelVeil,
        clearWdSwitchFade, closeCalicoMenus, closeDirPick, closeFilePane, closeLiveSession, closePick,
        cmdKey, collectTransferFiles, computeCalicoShiftPx, computeReplyThreads,
        computeScreenDelta, computeWorkerThreadMap, copyText, curLang, curWdMode, darkMQ, disarmInterrupt,
        drawerDefaultW, drawerDragMaxW, drawerGripWideCut, DrawerShell, drawThread, earlierCursor,
        effectiveAgentLastError, effectiveAgentRetryCount, ensureDockedSidebarInteractive, ensureXterm, entryKey, esc,
        esClosedState, extractCleanIntent, extractHtmlDataImages, extractWorkerTargetFromEl, find,
        findCachedPrefixOverlap, findWorkerForPane, finishDrawerGlide, firstCleanThreadLine, flushChatDraw,
        flushPendingUnreadAnchor, flushThreadStreamPacer, formatLocalizedStepText, formatRunModelDisplay,
        formatWorkerRetryStatusLabel, getHistIndex, getThreadEarlierCache, getWorkerLookup, hasModelCatalog, histName,
        holdScrimImmediate, hubDisplayStatus, hubOf, hydrateRichContent, isActiveWorker, isAgentPendingAskVisible,
        isAnyRightDrawerOpen, isDesktopDrawerViewport, isDirtyHistTitle, isKbFlipActive, isLayoutGliding,
        isLoginVisible, isMatureLiveWorker, isOverlaySidebarViewport, isWideNotesViewport, isWorker, isWorkerAborted,
        joinChatFeed, jumpToSessCall, keepThread, keepThreadEarlier, keepThreadPlan, keepWdEarlier, leaveChatFeed,
        liveCardAsk, loadHistory, machineName, mainColWidthChangesForDrawer, markPaneSeen, markProgrammaticScroll, md,
        mdCache, modelInfoResolved, modelsFor, mountOrPatchAskBox, nearBottom, newOpId, NO_ACTS, normalizeEffortValue,
        normModelKind, normTranscriptKind, openES, openSafeExternalUrl, openThreadDrawer, openThreadFromAnywhere,
        paneCmd, paneOf, paneURL, parkOffscreenSuperRows, parseCreatedMs, parseSafeExternalUrl, parseWorkerTodoMsg,
        peekDrawerReturn, pinPopoverForClose, playDesktopDrawerClose, playDrawerTransition, playMobileSheetOpen,
        playMobileSheetSwap, playOverlaySheetClose, pluginLabelOf, popDrawerReturnStack, prefs, preStageDesktopDrawer,
        promoteSheetWillChange, readTranscript, reconcileMobileViewportAfterReturn, recordStartupLog,
        releasePopoverClosePin, renderEngineModelBadge, renderPendingBar, renderPlainShellFallback, renderSide,
        renderStartupPlaceholder, renderWorkerTaskBriefHtml, resetDrawerMotion, resetEarlier,
        resolvedPostSideW, resolveEffectiveWorkerStatus, resolveStartupLogAlert, resolveThread,
        resolveThreadLiveContext, resolveWorkerRunTuple, runDesktopDrawerGlide, sameAgentHost,
        scheduleAutoLoadEarlier, scheduleStartupFallback, scheduleUnparkSuperRows, scroller, sendMessageToPane,
        sendToTargetPane, sessCmdStatus, sessEnded, sessSubStatus, sessSubTargets, setAppDrawerW, setHTML,
        setSideOverlayOpen, setText, settleOnceTyped, setUnifiedDrawerWide, SKELETON, splitLiveTailMeta, stick,
        stopKind, stopKindLabel, stopStreamBottomFollow, stopTlLiveTicker, store, submitAskFreeform,
        syncAppDrawerClasses, syncAskActs, syncAskStop, syncDrawerBackButtons, syncExpandedPrompts,
        syncNotebookVisibility, syncQuotaContext, syncRootVHNow, syncScreenOverflowX, syncSideActive,
        syncStartupStatus, syncStartupTask, syncSuperAskFromLive, syncTlLiveWhisper, TERM_MAX_ROWS, TERM_MIN_ROWS,
        TERM_SCROLLBACK, termCursorBlink, termFrameWraps, termTheme, threadCache, threadMsgs, threadPlanCache, tilde,
        title, toast, toggleAskFold, toggleAskFull, transcriptKey, triggerArmedInterrupt, triggerWdContentReveal,
        triggerWdSwitchFade, trimDrawerReturnToKind, tx, typeIntoSpecificPane, unifiedDrawerW, updateTermFrameWraps,
        viewScroller, wdDrawer, wdHistoryEarlier, wdHistoryFetchedAt, wdModelEl, wdMoreState, wdRun, wdThreadEl,
        wdViewerEl, when, workerHist, workerLabelOf, workerMsgsRawSig,
      },
      s: {
        get _drawerGlideState() { return _drawerGlideState; },
        get _lastDrawerW() { return _lastDrawerW; },
        get _lastWorkerW() { return _lastWorkerW; }, set _lastWorkerW(v) { _lastWorkerW = v; },
        get _parkedSuperRows() { return _parkedSuperRows; },
        get activeThreadRoot() { return activeThreadRoot; },
        get activeWorkerKey() { return activeWorkerKey; },
        get calicoLayoutLock() { return calicoLayoutLock; },
        get calicoMenuOpen() { return calicoMenuOpen; },
        get closeSuperSearchFn() { return closeSuperSearchFn; },
        get closeTermLinkMenu() { return closeTermLinkMenu; },
        get dirCtx() { return dirCtx; },
        get drawerReturnStack() { return drawerReturnStack; },
        get drawerWide() { return drawerWide; },
        get hubs() { return hubs; },
        get notesOpen() { return notesOpen; },
        get pendingOpen() { return pendingOpen; }, set pendingOpen(v) { pendingOpen = v; },
        get pickOpen() { return pickOpen; },
        get preXtermWdFrame() { return preXtermWdFrame; }, set preXtermWdFrame(v) { preXtermWdFrame = v; },
        get rootVHSyncPending() { return rootVHSyncPending; },
        get rootVHSyncTimer() { return rootVHSyncTimer; },
        get showRaw() { return showRaw; }, set showRaw(v) { showRaw = v; },
        get sideOverlayOpen() { return sideOverlayOpen; },
        get sideRenderedOnce() { return sideRenderedOnce; },
        get state() { return state; },
        get sup() { return sup; },
        get superSearchOpen() { return superSearchOpen; },
        get view() { return view; },
        get wdArchiveOnly() { return wdArchiveOnly; },
        get wdComposerOpen() { return wdComposerOpen; }, set wdComposerOpen(v) { wdComposerOpen = v; },
        get wdFromThread() { return wdFromThread; }, set wdFromThread(v) { wdFromThread = v; },
        get wdHistId() { return wdHistId; }, set wdHistId(v) { wdHistId = v; },
        get wdLastLive() { return wdLastLive; }, set wdLastLive(v) { wdLastLive = v; },
        get wdLastLivePaneId() { return wdLastLivePaneId; }, set wdLastLivePaneId(v) { wdLastLivePaneId = v; },
        get wdLastLiveTitle() { return wdLastLiveTitle; }, set wdLastLiveTitle(v) { wdLastLiveTitle = v; },
        get wdMode() { return wdMode; },
        get wdPaneId() { return wdPaneId; },
        get wdPeekMode() { return wdPeekMode; }, set wdPeekMode(v) { wdPeekMode = v; },
        get wdScrollRestoreActive() { return wdScrollRestoreActive; }, set wdScrollRestoreActive(v) { wdScrollRestoreActive = v; },
        get wdScrollRestoreGen() { return wdScrollRestoreGen; }, set wdScrollRestoreGen(v) { wdScrollRestoreGen = v; },
        get wdStream() { return wdStream; }, set wdStream(v) { wdStream = v; },
        get wdStreamRetryAttempt() { return wdStreamRetryAttempt; }, set wdStreamRetryAttempt(v) { wdStreamRetryAttempt = v; },
        get wdStreamRetryTimer() { return wdStreamRetryTimer; }, set wdStreamRetryTimer(v) { wdStreamRetryTimer = v; },
        get wdTaskNote() { return wdTaskNote; }, set wdTaskNote(v) { wdTaskNote = v; },
        get wdTaskTitle() { return wdTaskTitle; }, set wdTaskTitle(v) { wdTaskTitle = v; },
        get wdTerm() { return wdTerm; }, set wdTerm(v) { wdTerm = v; },
        get wdWasLive() { return wdWasLive; }, set wdWasLive(v) { wdWasLive = v; },
        get wdWorkerName() { return wdWorkerName; },
      },
    };
  }
  function mountAppWorkerIfRegistered() {
    if (_workerApi) return _workerApi;
    if (typeof window.__calicoRegisterWorker === "function") {
      _workerApi = window.__calicoRegisterWorker(buildAppWorkerHost());
    }
    return _workerApi;
  }
  function ensureAppWorkerLoaded() {
    if (mountAppWorkerIfRegistered()) return Promise.resolve(_workerApi);
    if (_workerLoadPromise) return _workerLoadPromise;
    const p = loadLazyScriptBundle("app-worker.js", mountAppWorkerIfRegistered).finally(() => {
      if (_workerLoadPromise === p) _workerLoadPromise = null;
    });
    _workerLoadPromise = p;
    return p;
  }
  function runLazyWorkerAction(methodName, args, opts = {}) {
    if (typeof cancelParkedSuperTimer === "function") cancelParkedSuperTimer();
    const apiObj = mountAppWorkerIfRegistered();
    if (apiObj && typeof apiObj[methodName] === "function") {
      return apiObj[methodName](...args);
    }
    const seq = ++_workerActionSeq;
    return ensureAppWorkerLoaded().then((loaded) => yieldLazyOpenFrame().then(() => {
      if (opts.guarded && seq !== _workerActionSeq) return false;
      return loaded?.[methodName]?.(...args);
    })).catch((err) => {
      if (!opts.silent && (!opts.guarded || seq === _workerActionSeq)) {
        toast(lazyFailText(err, tx("common.workerLoadFailed", "任务抽屉加载失败，请重试")), "attn");
      }
      return false;
    });
  }

  var _viewerApi = null;
  var _viewerLoadPromise = null;
  // A file and an image open apart: each channel's latest open wins.
  var _viewerActionSeq = { file: 0, lightbox: 0 };
  function cancelPendingLazyFileOpen() {
    _viewerActionSeq.file++;
    cancelPendingLazyLightbox();
  }
  function cancelPendingLazyLightbox() {
    _viewerActionSeq.lightbox++;
  }
  function buildAppViewerHost() {
    return {
      fn: {
        $, applyThumbSrc, authFetch, baseFileName, bindVideoSource, buildFileOpenCandidates, buildSandboxedCardSrcdoc,
        cleanAttachName, clearFileGalleryImgFailed, closeFilePane, collectNotebookImageGallery, CSV_MAX_PARSE_ROWS,
        CSV_PAGE_SIZE, currentDrawerHistoryDepth, currentVisualTheme, detectCodeLang, esc, evictThumbsLRU, EXACT_QS,
        fetchFile, fetchHtmlFile, FILE_DL_MAX, fileContextMachine, fileReadRoute, fileTries, findFile, fmtSize, goBack,
        highlightCode, HL_MAX_BYTES, HL_MAX_LINES, HTML_EXT, HTML_SANDBOX_ATTR, htmlFileURL, hubOf,
        hydrateRichContent, IMG_EXT, IMG_TYPE, imgMime, isDrawerHistorySyncEnabled, isStandaloneMode, lbTabProtected,
        lightbox, loadHubs, machineName, markProgrammaticScroll, md, MD_EXT, narrow, openSandboxedHtmlWindow,
        parseDelimitedTable, probeVideoFile, pushDrawerHistoryDepth, restoreSimpleScroll, routeReq,
        showFilePane, showLogin, supportsTopLayerExit, syncActiveFileMarks, syncElVH,
        thumbDims, thumbMeta, thumbs, toast, totalDrawerReturnDepth, triggerBlobDownload, tx, VIDEO_EXT, viewScroller,
        wideFileHash,
        CALICO_FONT_MONO, CALICO_FONT_SANS, cancelHtmlDwellTimer, cancelParkedSuperTimer, darkMQ, htmlFileCache, ICON_RV_VISUAL,
        isAnyMobileSheetAnimating, isLayoutGliding, prefersReducedMotion, rememberRvHeight, richVisualHash,
        rvHeightCache, rvHeightKey, rvHeightMax, withCalicoStreamScrollAnchor,
        kb, paBase, porButton, porCurrent, porDlg, porLoading, porURL, porError, porDispose, projTitle,
        api, askUser, newOpId, poName, poFind, projSessKey, sendProjectReview, noteComposer, captureNotesReturnTo, captureWorkerReturnTo,
      },
      s: {
        get drawerHistoryGen() { return drawerHistoryGen; }, set drawerHistoryGen(v) { drawerHistoryGen = v; },
        get drawerReturnStack() { return drawerReturnStack; },
        get fileNavStack() { return fileNavStack; }, set fileNavStack(v) { fileNavStack = v; },
        get fileSeq() { return fileSeq; }, set fileSeq(v) { fileSeq = v; },
        get fileUrl() { return fileUrl; }, set fileUrl(v) { fileUrl = v; },
        get fvCur() { return fvCur; }, set fvCur(v) { fvCur = v; },
        get fvLastMachine() { return fvLastMachine; }, set fvLastMachine(v) { fvLastMachine = v; },
        get fvLastReqPath() { return fvLastReqPath; }, set fvLastReqPath(v) { fvLastReqPath = v; },
        get navCur() { return navCur; },
        get rvCur() { return rvCur; }, set rvCur(v) { rvCur = v; },
        get rvIOSeen() { return rvIOSeen; },
        get state() { return state; },
        get view() { return view; },
        get wideFileUrl() { return wideFileUrl; }, set wideFileUrl(v) { wideFileUrl = v; },
        get wideSeq() { return wideSeq; }, set wideSeq(v) { wideSeq = v; },
      },
    };
  }
  function mountAppViewerIfRegistered() {
    if (_viewerApi) return _viewerApi;
    if (typeof window.__calicoRegisterViewer === "function") {
      _viewerApi = window.__calicoRegisterViewer(buildAppViewerHost());
    }
    return _viewerApi;
  }
  function ensureAppViewerLoaded() {
    if (mountAppViewerIfRegistered()) return Promise.resolve(_viewerApi);
    if (_viewerLoadPromise) return _viewerLoadPromise;
    const p = loadLazyScriptBundle("app-viewer.js", mountAppViewerIfRegistered).finally(() => {
      if (_viewerLoadPromise === p) _viewerLoadPromise = null;
    });
    _viewerLoadPromise = p;
    return p;
  }
  // failed(text): shown where the file would be, besides the toast.
  function runLazyViewerAction(methodName, args, channel, failed) {
    if (typeof cancelParkedSuperTimer === "function") cancelParkedSuperTimer();
    const apiObj = mountAppViewerIfRegistered();
    if (apiObj && typeof apiObj[methodName] === "function") {
      return apiObj[methodName](...args);
    }
    const seq = channel ? ++_viewerActionSeq[channel] : 0;
    const isCurrent = () => !channel || seq === _viewerActionSeq[channel];
    return ensureAppViewerLoaded().then((loaded) => yieldLazyOpenFrame().then(() => {
      if (!isCurrent()) return false;
      return loaded?.[methodName]?.(...args);
    })).catch((err) => {
      if (isCurrent()) {
        const msg = lazyFailText(err, tx("common.viewerLoadFailed", "预览组件加载失败，请重试"));
        toast(msg, "attn");
        failed?.(msg);
      }
      return false;
    });
  }

  function buildAppProjectsHost() {
    return {
      fn: {
        $, PROJ_BRANCH_SVG, PROJ_CHEV_SVG, PROJ_MORE_SVG, PROJ_X_SVG, anchorPopover, askUser, authFetch,
        dismissToastsWhere, engineGlyph, esc, isPopoverOpen, kb, loadSessions, openFile, patchKeyedList,
        porOpen, projApi, projBranch, projDirKey, projDirsHTML, projDotHTML, projEnterSession, projKindName,
        projLaunchOpen, projLen, projMachineOf, projMachineOptsHTML, projMachines, projScope, projSessKey,
        projStatusLabel, projTitle, projUI, projWhen, renderProjects, syncPick, toast, tx,
        PLK_ART, PLK_TITLE_MAX, paBase, plkKind, plkSvg, plkUrlBad, po, poFind, poName, poPath, reviewableFile,
      },
      s: {
        get view() { return view; },
      },
    };
  }

  var _todayApi = null;
  var _todayLoadPromise = null;
  function buildAppTodayHost() {
    return {
      fn: {
        $, api, apiEtags, assetUrl, buildCalicoSessionFilter, chatEntries, closeToday, computeReplyThreads, curLang,
        enterTopicFilter, esc, EXT_STATE, extName, fileLinkAttrs, findChatEntryById, focusNS,
        formatNotebookTimerClock, formatNotebookTimerFreq, gmKeyed, jumpToEntry, KIND_LABEL, localDayKey, locEv,
        openPendingAskContext, openTimerDetail, openToday, optimisticallyResolved, pendingItemMeta, plainLine,
        putInComposer, replaceHash, sepTime, setReply, STATUS_LABEL, superInputEl, tilde, todayHash, todayPane, tx,
        unifiedPendingQueue,
      },
      s: {
        get cachePreAuth() { return cachePreAuth; },
        get pendingTopicSwitch() { return pendingTopicSwitch; },
        get replyTo() { return replyTo; },
        get todayDate() { return todayDate; }, set todayDate(v) { todayDate = v; },
        get todayOpen() { return todayOpen; },
      },
    };
  }
  function mountAppTodayIfRegistered() {
    if (!_todayApi && typeof window.__calicoRegisterToday === "function") _todayApi = window.__calicoRegisterToday(buildAppTodayHost());
    return _todayApi;
  }
  function ensureAppTodayLoaded() {
    return _todayLoadPromise ||= loadLazyStyle("today.css")
      .then(() => loadLazyScriptBundle("app-today.js", mountAppTodayIfRegistered))
      .catch((err) => { _todayLoadPromise = null; throw err; });
  }

  function resolveShareCardContext(entryId) {
    const id = String(entryId || "").trim();
    if (!id) return null;
    const all = allKnownEntries();
    const target = all.find((x) => x?.id === id) || findChatEntryById(id);
    if (!target) return null;
    const visible = all.filter((e) => e && (e.role === "user" || e.role === "calico") && !isHiddenSuperEntry(e));
    const thInfo = computeReplyThreads(all);
    const rootId = thInfo?.allMsgToRoot?.get(entryKey(target)) || "";
    const thread = rootId ? (thInfo.allThreads.get(rootId) || null) : null;
    const topic = String(thread?.title || target.topic || "").trim()
      || (target.text ? threadTitleFromText(threadEntryPlainText(target), "") : "");
    return {
      target,
      entries: visible,
      thread,
      topic,
      assistantName: identityDisplayName(),
    };
  }

  async function offerLocalApp() {
    const local = ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname);
    if (local || !matchMedia("(pointer: fine)").matches || store.get("local-app-off", false)) return;
    let r;
    try { r = await api("/api/local-app"); } catch { return; }
    if (!r.url) return;
    $("#local-app").hidden = false;
    $("#local-app-open").title = r.url;
    $("#local-app-open").onclick = async (e) => {
      e.preventDefault();
      try {
        // A one-time code signs the new address in, like scanning a QR code.
        const p = await api("/api/pair/new", { body: { kind: "browser" } });
        location.href = `${r.url}/?pair=${encodeURIComponent(p.code)}${location.hash}`;
      } catch (err) { toast(err.message, "attn"); }
    };
    $("#local-app-x").onclick = () => { store.set("local-app-off", true); $("#local-app").hidden = true; };
  }
  function refreshAllForLang() {
    rebuildTimeFormatters();
    // Invalidate cached DOM signatures for immediate repaint.
    superBodyKey = "";
    pendingBarSig = "";
    pendingListSig = "";
    _lastJumpUiKey = "";
    _thPopInputSig = "";
    _lastNotebookRenderKey = "";
    const clearCache = (sel) => {
      const el = $(sel);
      if (!el) return;
      el._html = "";
      el._kItems = null; // keyed lists (01's patchKeyedList) judge their rows anew
      el._sig = "";
      el._dataSigAll = "";
      el._turnDataSigs = null;
      el._prefsSig = "";
      el._memSig = "";
      el._timersSig = "";
      el._inboxSig = "";
      el._intSig = "";
      el._pluginsSig = "";
      el._settingsSig = "";
      el._settingsPlgSig = "";
      el._devSig = "";
    };
    for (const sel of ["#super-thread", "#crew", "#worker-list", "#live-list", "#rail-live", "#recent-list", "#shells", "#pending-bar", "#pending-list", "#calico-pending-bar", "#router-status", "#router-model", "#prefs-body", "#auto-body", "#devices-body", "#thread", "#wd-thread", "#x-thread", "#np-tasks-list", "#np-files-list", "#np-timers-list", "#np-plans-list", "#np-plans-groups", "#np-pins-list", "#calico-threads-list"]) {
      clearCache(sel);
    }
    $$("select").forEach((s) => { s._html = ""; });
    try { renderSide(); } catch {}
    try { renderUpdateEntry(); } catch {}
    try { renderRouterPendingBars(); } catch {}
    try { renderSuper({ force: true }); } catch {}
    try { renderTarget(true); } catch {}
    try { renderExt(); } catch {}
    try { renderNotebook(); } catch {}
    try { syncDrawerBackButtons(); } catch {}
    if (activeWorkerKey) try { syncWorkerDrawerMeta({ skipThreadRedraw: true }); } catch {}
    try { window.__calicoQuota?.onLangChange?.(); } catch {}
    try { window.__calicoShareCard?.onLangChange?.(); } catch {}
    try { $$("select").forEach((s) => syncPick(s)); } catch {}
    if (view === "prefs") {
      try { renderPrefs(); } catch {}
    } else if (view === "auto") {
      try {
        const body = $("#auto-body");
        if (body) body._tabRendered = false;
        if (!renderAutoTabFromCache(body, autoTab)) loadAuto();
      } catch {}
    } else if (view === "devices") {
      try { loadDevices(); } catch {}
    } else if (view === "projects") {
      try { renderProjects(); } catch {}
    } else if (view === "new") {
      try { ncRender(); } catch {}
    } else if (view === "pane" && current) {
      try { $("#d-model")._key = ""; renderHead(); $("#thread")?._redraw?.(); } catch {}
    } else if (view === "ext" && extCur) {
      try { renderExtHead(false); } catch {}
    }
    for (const c of sessCards) renderSessOverview(c); // the cards' titles (their sigs carry the language)
    if (intModal?.open && intModalKind) {
      try {
        if (intModalKind === "plugin") renderPluginModal();
        else if (intModalKind === "plugin-install") renderPluginInstallModal();
        else if (intModalDraft) {
          const item = (intPayload?.integrations || []).find((x) => x.kind === intModalKind) || { kind: intModalKind };
          renderIntModal(item);
        }
      } catch {}
    }
    if (activeThreadRoot) {
      try { syncTopicStageUI(); } catch {}
    }
    if (activeWorkerKey) {
      try {
        if (wdModelEl) wdModelEl._key = "";
        syncWorkerDrawerMeta({ skipThreadRedraw: true });
        if (wdThreadEl?._redraw) wdThreadEl._redraw();
      } catch {}
    }
    if (timerModal?.open) {
      try { const tf = timerForm || $("#timer-form"); if (tf) syncTimerForm(tf); } catch {}
    }
    try { window.__calicoRefreshSearchLang?.(); } catch {}
    try { syncSuperCiteSuggestLang(); } catch {}
  }
  if (typeof document !== "undefined" && typeof document.addEventListener === "function") {
    const _scrollRevealTimers = new WeakMap();
    let _userScrollIntentAt = 0;
    let _scrollPointerDown = false;
    const _markScrollIntent = () => {
      _userScrollIntentAt = typeof performance !== "undefined" ? performance.now() : Date.now();
    };
    const _armScrolling = (el) => {
      if (!el || el.nodeType !== 1 || !el.classList) return;
      if (el.scrollHeight <= el.clientHeight + 1 && el.scrollWidth <= el.clientWidth + 1) return;
      if (!el.classList.contains("is-scrolling")) el.classList.add("is-scrolling");
      const prev = _scrollRevealTimers.get(el);
      if (prev) clearTimeout(prev);
      _scrollRevealTimers.set(el, setTimeout(() => {
        _scrollRevealTimers.delete(el);
        el.classList.remove("is-scrolling");
      }, 240));
    };
    const _resolveCalicoViewer = (target) => {
      const node = target && target.nodeType === 1 ? target : target?.parentElement;
      if (!node) return null;
      const matched = typeof node.closest === "function" ? node.closest("#v-calico .viewer.chatbg") : null;
      if (matched) return matched;
      for (let cur = node, depth = 0; cur && depth < 16; cur = cur.parentElement, depth++) {
        if (cur.classList?.contains("viewer") && cur.classList?.contains("chatbg")) {
          const parent = cur.parentElement;
          if (!parent || !parent.id || parent.id === "v-calico") return cur;
          return null;
        }
      }
      return null;
    };
    const _scrollKeys = new Set(["PageUp", "PageDown", "Home", "End", "ArrowUp", "ArrowDown", " "]);
    document.addEventListener("wheel", (ev) => {
      _markScrollIntent();
      const calicoViewer = _resolveCalicoViewer(ev && ev.target);
      if (calicoViewer) _armScrolling(calicoViewer);
    }, { capture: true, passive: true });
    document.addEventListener("touchstart", _markScrollIntent, { capture: true, passive: true });
    document.addEventListener("touchmove", _markScrollIntent, { capture: true, passive: true });
    document.addEventListener("pointerdown", () => { _scrollPointerDown = true; _markScrollIntent(); }, { capture: true, passive: true });
    document.addEventListener("pointerup", () => { _scrollPointerDown = false; }, { capture: true, passive: true });
    document.addEventListener("pointercancel", () => { _scrollPointerDown = false; }, { capture: true, passive: true });
    document.addEventListener("keydown", (ev) => {
      const t = ev?.target;
      if (ev && _scrollKeys.has(ev.key) && !(t?.tagName === "INPUT" || t?.tagName === "TEXTAREA" || t?.isContentEditable)) _markScrollIntent();
    }, { capture: true, passive: true });
    document.addEventListener("scroll", (ev) => {
      const now = typeof performance !== "undefined" ? performance.now() : Date.now();
      if (typeof isLayoutGliding === "function" && isLayoutGliding()) return;
      const el = ev && ev.target;
      if (!el || el.nodeType !== 1 || !el.classList) return;
      if (now < programmaticScrollUntil) return; // the page's own scroll, as after a send: the class restyles the whole chat
      const active = el.classList.contains("is-scrolling");
      if (!active && !_scrollPointerDown && (now - _userScrollIntentAt) > 1400) return;
      _armScrolling(el); // measures el, a forced layout: last
    }, { capture: true, passive: true });
  }
  // Text selected in a session joins its draft as a Markdown quote, on lines of its own at the end, the caret below it
  // for what to say about it; nothing is sent.
  function quoteIntoDraft(el, raw) {
    const text = String(raw || "").replace(/\r\n?/g, "\n").replace(/[ \t]+$/gm, "").replace(/\n{3,}/g, "\n\n").replace(/^\n+|\n+$/g, "");
    if (!el || !text) return;
    const v = String(el.value || ""), gap = !v || v.endsWith("\n\n") ? "" : v.endsWith("\n") ? "\n" : "\n\n";
    el.setSelectionRange(v.length, v.length);
    // Each on its own: the editor folds a long quote, never the lines around it.
    for (const t of [gap, text.replace(/^(?=.)/gm, "> ").replace(/^$/gm, ">"), "\n\n"]) if (t) insertPastedText(el, t);
    el.focus({ preventScroll: true });
  }
  var closeSelectionBar; // a page changed in place (no hashchange) closes it (route)
  // Keep just the quoted words lit as focus moves into the editor. This does not touch
  // the message DOM or enter the jump controller's scroll hold.
  function flashQuotedPassage({ range, entryId }) {
    if (!window.CSS?.highlights) return;
    if (!range) {
      const message = document.querySelector(entrySelector(entryId));
      if (!message) return;
      range = document.createRange();
      range.selectNodeContents(message);
    }
    const mark = new Highlight(range);
    CSS.highlights.set("quoted-passage", mark);
    setTimeout(() => {
      if (CSS.highlights.get("quoted-passage") === mark) CSS.highlights.delete("quoted-passage");
    }, 560);
  }
  function initSelectionQuoteReply() {
    if (typeof document === "undefined" || typeof window === "undefined" || typeof document.addEventListener !== "function") return;
    const pop = $("#sel-quote-pop");
    const popBtn = $("#sel-quote-btn");
    const popShareBtn = $("#sel-share-btn");
    const mainBar = $("#sel-quote-bar");
    const mainBarText = $("#sel-quote-bar-text");
    const mainBarBtn = $("#sel-quote-bar-btn");
    const mainBarShareBtn = $("#sel-quote-bar-share");
    if (!pop && !mainBar) return;

    const popSideBtn = $("#sel-side-btn");
    const popNote = $("#sel-note-btn"), barNote = $("#sel-note-bar-btn");
    const popSep = pop?.querySelector?.(".sel-quote-sep");
    const popBtns = [popBtn, popNote, popSideBtn, popShareBtn].filter(Boolean);
    const mainBarBtns = [mainBarBtn, barNote, mainBarShareBtn].filter(Boolean);
    const noFG = typeof HTMLElement === "undefined" || !("focusGroup" in HTMLElement.prototype);
    const isShareEl = (el) => !!(el && (el === popShareBtn || el === mainBarShareBtn));

    const SEL_EXCLUDE_SEL = [
      "input", "textarea", "select", "button", "[contenteditable]",
      ".xterm", "#screen", "#log",
      ".composer", ".topic-slice-status", ".super-search", "dialog",
      ".sel-quote-pop", ".sel-quote-bar",
      ".msg-acts", ".re", ".re-draft", ".src-badge", ".pin-ind",
      ".msg-workers", ".msg-artifacts", ".grounding-meta", ".grounding-btn",
      ".decision-wrap", ".reply-opts", ".reply-receipt", ".reply-receipt-wrap", ".reply-inline",
      ".inplace-receipts", ".mine-state-bar", ".mine-reply-row", ".silent-ack-slot",
      ".md-code-bar", ".md-code-fold-btn", ".md-float-acts", ".md-table-acts", ".rv-head", ".rv-foot", ".uf-toggle", ".ri-quote",
      ".att", ".thumbs", ".mine-media", ".mine-videos",
    ].join(", ");

    let activeTarget = null;
    let pendingTarget = null;
    let pendingTargetUntil = 0;
    let lastOutsidePressAt = 0;
    let lastAppliedAt = 0;
    let lastAppliedKey = "";
    let touchCollapseTimer = 0;
    let dismissedKey = "";
    let isPointerDown = false;
    let touchTimer = 0;
    let evalRAF = 0;
    const nowTs = () => (typeof performance !== "undefined" && typeof performance.now === "function" ? performance.now() : Date.now());
    const clearTouchCollapseTimer = () => {
      if (touchCollapseTimer) { clearTimeout(touchCollapseTimer); touchCollapseTimer = 0; }
    };
    const clearPendingTarget = () => {
      pendingTarget = null;
      pendingTargetUntil = 0;
    };
    const getLockedTarget = () => activeTarget || (pendingTarget && nowTs() <= pendingTargetUntil ? pendingTarget : resolveSelectionTarget());
    const captureSnap = (t) => {
      if (!t || t.shareSnapshot) return t?.shareSnapshot || null;
      let frag = null;
      try { frag = t.range?.cloneContents?.() || null; } catch {}
      return (t.shareSnapshot = { frag, rawText: String(t.rawText || t.excerpt || ""), anc: t.range?.commonAncestorContainer || null, start: t.range?.startContainer || null });
    };
    const lockPendingTarget = (ttlMs = 800, withSnap = false) => {
      const t = getLockedTarget();
      if (t) {
        if (withSnap) captureSnap(t);
        pendingTarget = t;
        pendingTargetUntil = nowTs() + ttlMs;
      }
      return t;
    };

    const isTouchMode = () => {
      if (typeof window.matchMedia !== "function") return false;
      if (window.matchMedia("(pointer: coarse)").matches) return true;
      return window.matchMedia("(hover: none)").matches && (!window.matchMedia("(pointer: none)").matches || (typeof navigator !== "undefined" && (navigator.maxTouchPoints || 0) > 0));
    };
    const setOpenState = (container, btns, open, roving = false) => {
      if (!container) return;
      container.classList?.toggle?.("is-open", !!open);
      container.setAttribute?.("aria-hidden", open ? "false" : "true");
      if ("inert" in container) container.inert = !open;
      btns.forEach((b, i) => b.setAttribute?.("tabindex", !open ? "-1" : (roving && noFG ? (i ? "-1" : "0") : "0")));
    };
    const isAnyOpen = () => !!(pop?.classList?.contains("is-open") || mainBar?.classList?.contains("is-open"));
    const hideDesktopPop = () => setOpenState(pop, popBtns, false, true);
    const hideTouchBars = () => {
      setOpenState(mainBar, mainBarBtns, false);
      if (pop?.classList?.contains("is-touch")) hideDesktopPop();
    };
    const hideAll = () => { clearTouchCollapseTimer(); activeTarget = null; hideDesktopPop(); hideTouchBars(); };
    hideAll();
    closeSelectionBar = () => { clearPendingTarget(); hideAll(); $(".note-pop[open]")?.close?.(); };

    if (pop && popBtns.length > 1 && noFG) {
      const setPopTab = (k) => popBtns.forEach((b, i) => b.setAttribute?.("tabindex", i === k ? "0" : "-1"));
      pop.addEventListener?.("focusin", (e) => {
        const i = pop.classList?.contains("is-open") ? popBtns.indexOf(e?.target) : -1;
        if (i >= 0) setPopTab(i);
      });
      pop.addEventListener?.("keydown", (e) => {
        const shown = popBtns.filter((b) => !b.hidden), i = pop.classList?.contains("is-open") ? shown.indexOf(document.activeElement) : -1;
        if (i < 0) return;
        const d = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
        const n = d ? (i + (typeof getComputedStyle === "function" && getComputedStyle(pop)?.direction === "rtl" ? -d : d) + shown.length) % shown.length : (e.key === "Home" ? 0 : e.key === "End" ? shown.length - 1 : -1);
        if (n < 0) return;
        e.preventDefault?.();
        setPopTab(popBtns.indexOf(shown[n]));
        shown[n]?.focus?.({ preventScroll: true });
      });
    }

    const nodeToElement = (node) => {
      if (!node) return null;
      return node.nodeType === 1 ? node : (node.parentElement || null);
    };
    const effectiveRangeBoundaryNode = (range, isEnd) => {
      let node = isEnd ? range.endContainer : range.startContainer;
      const offset = isEnd ? range.endOffset : range.startOffset;
      if (!node) return null;
      if (!isEnd) {
        if (node.nodeType === 1 && offset < (node.childNodes?.length || 0)) {
          return node.childNodes[offset];
        }
        return node;
      }
      if (offset === 0) {
        let cur = node;
        while (cur && cur !== range.commonAncestorContainer) {
          if (cur.previousSibling) {
            cur = cur.previousSibling;
            while (cur.lastChild) cur = cur.lastChild;
            return cur;
          }
          cur = cur.parentNode;
        }
        return node;
      }
      if (node.nodeType === 1 && offset > 0 && offset <= (node.childNodes?.length || 0)) {
        let cur = node.childNodes[offset - 1];
        while (cur && cur.lastChild) cur = cur.lastChild;
        return cur || node;
      }
      return node;
    };
    const getSelectionRect = (range) => {
      const r = range.getBoundingClientRect?.();
      if (r && (r.width > 0 || r.height > 0)) return r;
      const rects = range.getClientRects?.();
      if (rects && rects.length) {
        for (let i = 0; i < rects.length; i++) {
          if (rects[i].width > 0 || rects[i].height > 0) return rects[i];
        }
      }
      return null;
    };
    const lookupEntryById = (entryId) => {
      if (!entryId) return null;
      if (typeof findChatEntryById === "function") {
        const hit = findChatEntryById(entryId);
        if (hit && hit.id) return hit;
      }
      if (typeof allKnownEntries === "function") {
        const all = allKnownEntries();
        for (let i = all.length - 1; i >= 0; i--) {
          if (all[i]?.id === entryId) return all[i];
        }
      }
      return null;
    };
    const resolveSelectionTarget = () => {
      if (typeof window.getSelection !== "function") return null;
      if (typeof isLoginVisible === "function" && isLoginVisible()) return null;
      if (superSearchOpen || document.querySelector?.("dialog[open]")) return null;
      const ae = document.activeElement;
      if (ae && (ae.tagName === "INPUT" || ae.tagName === "TEXTAREA")) {
        if (typeof ae.selectionStart === "number" && typeof ae.selectionEnd === "number" && ae.selectionStart !== ae.selectionEnd) {
          return null;
        }
      } else if (ae && ae.isContentEditable) {
        const curSel = window.getSelection();
        if (curSel?.anchorNode && ae.contains?.(curSel.anchorNode)) return null;
      }
      const sel = window.getSelection();
      if (!sel || sel.isCollapsed || !sel.rangeCount) return null;
      const rawText = String(sel.toString() ?? "");
      const excerpt = cleanSelectionQuoteText(rawText);
      if (Array.from(excerpt).length < 2) return null;
      let range = null;
      try { range = sel.getRangeAt(0); } catch { return null; }
      if (!range) return null;
      const startEl = nodeToElement(effectiveRangeBoundaryNode(range, false));
      const endEl = nodeToElement(effectiveRangeBoundaryNode(range, true));
      if (!startEl || !endEl) return null;
      if (startEl.closest?.(SEL_EXCLUDE_SEL) || endEl.closest?.(SEL_EXCLUDE_SEL)) return null;
      if (range.startOffset > 0 && nodeToElement(range.startContainer)?.closest?.(SEL_EXCLUDE_SEL)) return null;
      if (range.endOffset > 0 && nodeToElement(range.endContainer)?.closest?.(SEL_EXCLUDE_SEL)) return null;

      let stableRange = range;
      try { if (typeof range.cloneRange === "function") stableRange = range.cloneRange(); } catch {}
      const buildTarget = (scope, entryId, scrollEl) => {
        const entry = lookupEntryById(entryId);
        if (!entry || !entry.id || (entry.role !== "user" && entry.role !== "calico")) return null;
        return {
          scope,
          message: sMsg,
          entryId: entry.id,
          entry,
          excerpt,
          rawText,
          shareSnapshot: null,
          topic: typeof resolveQuoteEntryTopic === "function" ? resolveQuoteEntryTopic(entry) : "",
          range: stableRange,
          scrollEl,
          key: `${scope}|${entry.id}|${excerpt}`,
        };
      };

      // Main chat messages inside #super-thread (both total stream & in-place topic filter)
      const sMsg = startEl.closest?.("#super-thread .msg[data-id]");
      const eMsg = endEl.closest?.("#super-thread .msg[data-id]");
      if (sMsg || eMsg) {
        if (!sMsg || !eMsg || sMsg !== eMsg || sMsg.classList?.contains("is-media-only")) return null;
        if (view !== "calico" || $("#v-calico")?.hidden) return null;
        if (typeof isDesktopDrawerViewport === "function" && !isDesktopDrawerViewport()
          && !!(activeWorkerKey || $("#app")?.classList?.contains("has-file"))) return null;
        return buildTarget("main", String(sMsg.dataset?.id || "").trim(), sMsg.closest?.(".viewer.chatbg") || $("#v-calico .viewer.chatbg"));
      }

      // 2) A session's own page, while its composer is there to quote into: no chat entry behind it, so no share card
      const own = startEl.closest?.("#thread .msg, #x-thread .msg");
      if (own && own === endEl.closest?.("#thread .msg, #x-thread .msg")) {
        const ext = !!own.closest("#x-thread"), form = ext ? $("#x-composer") : $("#composer");
        if (view !== (ext ? "ext" : "pane") || !form?.offsetParent) return null;
        return { scope: "session", message: own, input: ext ? xInput : paneInput, rawText, range: stableRange, scrollEl: viewScroller(), key: `session|${location.hash}|${excerpt}` };
      }

      return null;
    };

    const showForTarget = (target) => {
      if (!target) {
        hideAll();
        return;
      }
      if (dismissedKey && dismissedKey === target.key) {
        hideAll();
        return;
      }
      clearTouchCollapseTimer();
      clearPendingTarget();
      lastOutsidePressAt = 0;
      lastAppliedAt = 0;
      lastAppliedKey = "";
      activeTarget = target;
      const inSession = target.scope === "session";
      const touch = isTouchMode(), canNote = target.message.classList?.contains("assistant");
      if (barNote) barNote.hidden = !canNote;
      if (popNote) popNote.hidden = !canNote;
      if (touch && !inSession) {
        hideDesktopPop();
        if (mainBar) {
          if (mainBarText) mainBarText.textContent = formatExcerptQuotes(target.excerpt);
          setOpenState(mainBar, mainBarBtns, true);
        }
        return;
      }
      hideTouchBars();
      if (!pop) return;
      pop.classList.toggle("is-touch", touch);
      // In a session: ask beside it; in a side chat: hand it to its source.
      const across = typeof splitPaired === "function" && splitPaired();
      const side = inSession && (across || SIDE_PAGE || (view === "pane" && !!actsOf(find(current)).fork));
      if (popSideBtn) {
        popSideBtn.hidden = !side;
        $("#sel-side-lbl").textContent = across ? tx("split.quote", "引用到另一栏") : SIDE_PAGE ? tx("sidechat.toMainShort", "放进主会话") : tx("sidechat.ask", "在侧边问");
      }
      if (popShareBtn) popShareBtn.hidden = inSession;
      if (popSep) popSep.hidden = inSession && !side;
      const rect = getSelectionRect(target.range);
      if (!rect) {
        hideAll();
        return;
      }
      const scRect = target.scrollEl?.getBoundingClientRect?.() || null;
      if (scRect && (rect.bottom < scRect.top + 2 || rect.top > scRect.bottom - 2)) {
        hideAll();
        return;
      }
      const vw = window.innerWidth || document.documentElement?.clientWidth || 1280;
      const vh = window.innerHeight || document.documentElement?.clientHeight || 800;
      const popW = pop.offsetWidth || 176;
      const popH = pop.offsetHeight || 36;
      const pad = 12;
      const gap = 8;
      const minTop = Math.max(pad, scRect ? Math.round(scRect.top) + 6 : pad);
      const maxTop = Math.max(pad, vh - popH - pad);
      let top = touch && scRect ? scRect.bottom - popH - gap : rect.top - popH - gap;
      let placement = "top";
      if (top < minTop) {
        top = rect.bottom + gap;
        placement = "bottom";
      }
      top = Math.max(pad, Math.min(top, maxTop));
      let left = rect.left + rect.width / 2 - popW / 2;
      left = Math.max(pad, Math.min(left, vw - popW - pad));
      pop.style.left = `${Math.round(left)}px`;
      pop.style.top = `${Math.round(top)}px`;
      if (pop.dataset) pop.dataset.placement = placement;
      setOpenState(pop, popBtns, true, true);
    };

    const evaluateNow = () => {
      const target = resolveSelectionTarget();
      if (!target) {
        if (dismissedKey) {
          const sel = window.getSelection?.();
          if (!sel || sel.isCollapsed) dismissedKey = "";
        }
        hideAll();
        return;
      }
      if (dismissedKey && dismissedKey !== target.key) dismissedKey = "";
      showForTarget(target);
    };
    const scheduleEval = () => {
      if (evalRAF && typeof cancelAnimationFrame === "function") cancelAnimationFrame(evalRAF);
      if (typeof requestAnimationFrame === "function") {
        evalRAF = requestAnimationFrame(() => {
          evalRAF = 0;
          evaluateNow();
        });
      } else {
        evaluateNow();
      }
    };

    const applySelectionAction = (target, opts = {}) => {
      const now = nowTs();
      const isShare = opts.action === "share";
      const t = target || getLockedTarget();
      const applyKey = t ? `${opts.action || "quote"}|${t.key || ""}` : "";
      if (opts.dedupe && lastAppliedAt && now - lastAppliedAt < 450 && (!applyKey || !lastAppliedKey || applyKey === lastAppliedKey)) {
        return false;
      }
      const snap = isShare && t ? captureSnap(t) : null;
      const note = opts.action === "note" && t?.message?.isConnected && t.message.classList.contains("assistant")
        ? replyNoteAt(t.message, t.range, t.rawText) : null;
      const rect = note && getSelectionRect(t.range);
      clearTimeout(touchTimer);
      touchTimer = 0;
      clearTouchCollapseTimer();
      dismissedKey = "";
      clearPendingTarget();
      hideAll();
      try { window.getSelection?.()?.removeAllRanges?.(); } catch {}
      if (opts.action === "note") {
        if (!note?.quote || !rect) return false;
        lastAppliedAt = now;
        lastAppliedKey = applyKey;
        const composer = t.scope === "main" ? superComposerCtrl : t.input === xInput ? xComposer : paneComposer;
        const block = nodeToElement(t.range.commonAncestorContainer)?.closest("p, li");
        composer.comment(note, { rect, block, range: t.range, message: t.message, scrollEl: t.scrollEl });
        return true;
      }
      if (t && !isShare) flashQuotedPassage(t);
      if (t?.scope === "session") {
        lastAppliedAt = now;
        lastAppliedKey = applyKey;
        if (opts.action !== "side") quoteIntoDraft(t.input, t.rawText);
        else if (typeof splitPaired === "function" && splitPaired()) quoteAcross(t.rawText);
        else if (SIDE_PAGE) sideToMain(t.rawText);
        else openSideChat(t.rawText);
        return true;
      }
      if (!t || !t.entry) return false;
      if (isShare) {
        if (!snap || (!snap.frag && !snap.rawText.trim())) return false;
        lastAppliedAt = now;
        lastAppliedKey = applyKey;
        openShareCardForEntry(t.entry.id, { selectionSnapshot: snap });
        return true;
      }
      lastAppliedAt = now;
      lastAppliedKey = applyKey;
      if (typeof canOpenInlineQuoteComment === "function" && canOpenInlineQuoteComment(t.entry)) {
        return openInlineQuoteComment(t.entry, t.excerpt, { topic: t.topic });
      }
      if (narrow() && openInlineDecisionId) {
        openInlineDecisionId = null;
        lastInlineFocusMeta = null;
        clearCalicoInlineFocusHold();
        syncCalicoInlineFocus({ forceClear: true });
      }
      if (replyTo?.mode === "supplement" && replyTo.entry !== t.entry.id) {
        const inp = superInputEl();
        if (inp) {
          setInlineDraft(replyTo.entry, inp.value);
          inp.value = "";
          grow(inp);
        }
      }
      setReply(t.entry, { mode: "quote", excerptText: t.excerpt, topic: t.topic, focus: true });
      return true;
    };

    const bindActionBtn = (btn, opts = {}) => {
      if (!btn) return;
      const isShare = opts.action === "share";
      const ignoreBtnChild = (ev) => !!(opts.barOnly && ev?.target && (ev.target.tagName === "BUTTON" || ev.target.closest?.("button")));
      let lockedTarget = null;
      let touchStartPt = null;
      const capturePress = (ev) => {
        if (ignoreBtnChild(ev)) return;
        ev.preventDefault?.();
        ev.stopPropagation?.();
        clearTouchCollapseTimer();
        const t = lockPendingTarget(800, isShare);
        if (t) lockedTarget = t;
      };
      btn.addEventListener("touchstart", (ev) => {
        if (ignoreBtnChild(ev)) return;
        const pt = ev.touches?.[0] || ev.changedTouches?.[0] || null;
        touchStartPt = pt ? { x: pt.clientX, y: pt.clientY } : null;
        capturePress(ev);
      }, { passive: false });
      btn.addEventListener("touchend", (ev) => {
        if (ignoreBtnChild(ev)) return;
        ev.preventDefault?.();
        ev.stopPropagation?.();
        const endPt = ev.changedTouches?.[0] || ev.touches?.[0] || null;
        const startPt = touchStartPt;
        touchStartPt = null;
        if (startPt && endPt && Math.hypot(endPt.clientX - startPt.clientX, endPt.clientY - startPt.clientY) > 28) {
          lockedTarget = null;
          return;
        }
        const t = lockedTarget || getLockedTarget();
        lockedTarget = null;
        if (t) applySelectionAction(t, { action: opts.action, dedupe: true });
      }, { passive: false });
      btn.addEventListener("touchcancel", () => { touchStartPt = null; lockedTarget = null; }, { passive: true });
      btn.addEventListener("pointerdown", capturePress);
      btn.addEventListener("mousedown", capturePress);
      btn.addEventListener("click", (ev) => {
        if (ignoreBtnChild(ev)) return;
        ev.preventDefault?.();
        ev.stopPropagation?.();
        const t = lockedTarget || getLockedTarget();
        lockedTarget = null;
        applySelectionAction(t, { action: opts.action, dedupe: true });
      });
    };
    [...popBtns, ...mainBarBtns].forEach((b) => bindActionBtn(b, { action: b === popNote || b === barNote ? "note" : b === popSideBtn ? "side" : isShareEl(b) ? "share" : "quote" }));
    bindActionBtn(mainBar, { barOnly: true });

    const onDocPressStart = (ev) => {
      if (ev.target?.closest?.(".sel-quote-pop, .sel-quote-bar")) {
        clearTouchCollapseTimer();
        lockPendingTarget(800, isShareEl(ev.target) || isShareEl(ev.target?.closest?.("button")));
        return;
      }
      lastOutsidePressAt = nowTs();
      clearPendingTarget();
      if (ev.type === "pointerdown") {
        isPointerDown = true;
        dismissedKey = "";
        if (!isTouchMode()) hideDesktopPop();
      }
    };
    document.addEventListener("touchstart", onDocPressStart, { capture: true, passive: true });
    document.addEventListener("pointerdown", onDocPressStart, { capture: true });
    document.addEventListener("pointerup", (ev) => {
      if (ev.target?.closest?.(".sel-quote-pop, .sel-quote-bar")) return;
      isPointerDown = false;
      if (!isTouchMode()) scheduleEval();
    }, { capture: true });
    document.addEventListener("pointercancel", () => {
      isPointerDown = false;
    }, { capture: true });
    document.addEventListener("mouseup", (ev) => {
      if (ev.target?.closest?.(".sel-quote-pop, .sel-quote-bar")) return;
      isPointerDown = false;
      if (!isTouchMode()) scheduleEval();
    }, { capture: true });
    document.addEventListener("keyup", (ev) => {
      if (isTouchMode()) return;
      if (!ev || ev.key === "Escape") return;
      if (ev.key === "Shift" || ev.key.startsWith("Arrow") || ev.key === "Home" || ev.key === "End" || ((ev.metaKey || ev.ctrlKey) && String(ev.key).toLowerCase() === "a")) {
        scheduleEval();
      }
    });
    document.addEventListener("keydown", (ev) => {
      if (!ev || ev.key !== "Escape" || ev.isComposing || ev.keyCode === 229) return;
      if (!isAnyOpen()) return;
      dismissedKey = activeTarget?.key || pendingTarget?.key || "";
      clearPendingTarget();
      hideAll();
      ev.preventDefault();
    });
    document.addEventListener("selectionchange", () => {
      if (isTouchMode()) {
        clearTimeout(touchTimer);
        touchTimer = 0;
        const sel = window.getSelection?.();
        if (!sel || sel.isCollapsed) {
          dismissedKey = "";
          const now = nowTs();
          if (pendingTarget && now <= pendingTargetUntil) {
            activeTarget = null;
            return;
          }
          if (activeTarget && isAnyOpen() && (!lastOutsidePressAt || now - lastOutsidePressAt > 400)) {
            pendingTarget = activeTarget;
            pendingTargetUntil = now + 350;
            activeTarget = null;
            clearTouchCollapseTimer();
            touchCollapseTimer = setTimeout(() => {
              touchCollapseTimer = 0;
              if (!activeTarget) {
                clearPendingTarget();
                hideTouchBars();
              }
            }, 220);
            return;
          }
          clearTouchCollapseTimer();
          clearPendingTarget();
          hideTouchBars();
          activeTarget = null;
          return;
        }
        clearTouchCollapseTimer();
        touchTimer = setTimeout(() => {
          touchTimer = 0;
          evaluateNow();
        }, 110);
        return;
      }
      if (isPointerDown) return;
      if (!activeTarget && !isAnyOpen() && window.getSelection?.()?.isCollapsed) { // the caret moved, as with every key typed
        dismissedKey = "";
        return;
      }
      scheduleEval();
    });
    document.addEventListener("scroll", () => {
      if (!pop?.classList?.contains("is-open")) return;
      // A session at work scrolls itself as it writes: its bar goes along with the selection.
      if (activeTarget?.scope === "session") return scheduleEval();
      hideDesktopPop();
      activeTarget = null;
    }, { capture: true, passive: true });
    window.addEventListener("resize", () => {
      if (pop?.classList?.contains("is-open")) {
        hideDesktopPop();
        activeTarget = null;
      }
    }, { passive: true });
    window.addEventListener("hashchange", closeSelectionBar);
  }

  // ───────────────────────────── Inline cite input & # quick autocomplete
  const CITE_LABEL_MAX_UNITS = 1200;
  const CITE_LABEL_CLAUSE_MIN_UNITS = 600;
  const CITE_SUGGEST_MAX_ITEMS = 7;
  const ICON_CITE_SUGGEST_TOPIC = `<svg class="cs-ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M6.2 2.8 4.8 13.2M11.2 2.8 9.8 13.2M2.8 6.1h10.4M2.3 9.9h10.4"/></svg>`;
  const ICON_CITE_SUGGEST_ARROW = `<svg class="cs-ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M11.2 11.2 4.8 4.8"/><path d="M9.6 4.8H4.8v4.8"/></svg>`;
  const CITE_GENERIC_TOPICS = new Set(["话题线", "thread", "calico"]);

  function sanitizeCiteLabel(raw) {
    let s = String(raw ?? "")
      .replace(/[\r\n\t]+/g, " ")
      .replace(/[\u0000-\u001F\u007F-\u009F\u200B-\u200F\u202A-\u202E\u2066-\u2069\uFEFF]+/g, "")
      .replace(/```[\s\S]*?```/g, " ")
      .replace(/\[image:[^\]]*\]/gi, " ")
      .replace(/!\[([^\]\n]*)\]\([^)\n]*\)/g, "$1")
      .replace(/\[([^\]\n]+)\]\([^)\n]*\)/g, "$1")
      .replace(/^\s*(?:[#>*•]+|[-+*]\s+|\d+[.)]\s+)+/, "")
      .replace(/\\([!"#$%&'()*+,\-.\/:;<=>?@\[\\\]^_`{|}~])/g, "$1")
      .replace(/(\*\*|__|~~)/g, "")
      .replace(/`+/g, "")
      .replace(/[\[\]()\\]+/g, " ")
      .replace(/\s+/g, " ")
      .trim();
    s = s.replace(/^[\s,，、：:；;·•—–。！？!?]+/, "")
      .replace(/[\s,，、：:；;·•\-—–。！？!?]+$/, "")
      .trim();
    return s;
  }

  function clipCiteLabel(raw, maxUnits = CITE_LABEL_MAX_UNITS) {
    const str = sanitizeCiteLabel(raw);
    if (!str) return "";
    const enforceMaxLen = (v) => {
      const chars = Array.from(v);
      return chars.length <= 36 ? v : chars.slice(0, 35).join("").trimEnd() + "…";
    };
    if (threadTitleVisualUnits(str) <= maxUnits) return enforceMaxLen(str);
    let accU = 0;
    let bestBreak = "";
    let offset = 0;
    for (const ch of str) {
      const cu = threadTitleCharUnits(ch);
      if (accU >= CITE_LABEL_CLAUSE_MIN_UNITS && accU <= maxUnits && /[，,、：:；;—–·|]/.test(ch)) {
        bestBreak = str.slice(0, offset);
      }
      if (accU + cu > maxUnits) break;
      accU += cu;
      offset += ch.length;
    }
    if (bestBreak) {
      const cleanBreak = sanitizeCiteLabel(bestBreak);
      if (cleanBreak && threadTitleVisualUnits(cleanBreak) >= CITE_LABEL_CLAUSE_MIN_UNITS) {
        return enforceMaxLen(cleanBreak);
      }
    }
    const budget = Math.max(400, maxUnits - 100);
    let u = 0;
    let cutIdx = 0;
    for (const ch of str) {
      const cu = threadTitleCharUnits(ch);
      if (u + cu > budget) break;
      u += cu;
      cutIdx += ch.length;
    }
    let clipped = str.slice(0, cutIdx);
    const nextCh = str.slice(cutIdx, cutIdx + 1);
    if (/[A-Za-z0-9]/.test(nextCh) && /[A-Za-z0-9]$/.test(clipped)) {
      const ws = clipped.lastIndexOf(" ");
      if (ws > 0 && ws >= clipped.length - 10 && threadTitleVisualUnits(clipped.slice(0, ws)) >= 500) {
        clipped = clipped.slice(0, ws);
      }
    }
    clipped = clipped.replace(/[\s,，、：:；;·•\-—–]+$/, "").trim();
    const base = clipped || str.slice(0, Math.max(1, cutIdx)).trim();
    return enforceMaxLen(base.length < str.length ? base + "…" : base);
  }

  function isUsableCiteTopic(topic) {
    const clean = sanitizeCiteLabel(typeof cleanTopicText === "function" ? cleanTopicText(topic) : topic);
    if (!clean) return "";
    if (CITE_GENERIC_TOPICS.has(clean.toLowerCase())) return "";
    return clean;
  }

  function buildEntryCiteTopicMap(entries) {
    const map = new Map();
    const list = Array.isArray(entries) ? entries : [];
    if (Array.isArray(sup?.topics)) {
      for (const t of sup.topics) {
        const tp = isUsableCiteTopic(t?.topic || t?.title);
        if (!tp) continue;
        if (Array.isArray(t.entry_ids)) {
          for (const eid of t.entry_ids) if (eid && !map.has(eid)) map.set(eid, tp);
        }
        if (t.root_id && !map.has(t.root_id)) map.set(t.root_id, tp);
        if (t.latest_id && !map.has(t.latest_id)) map.set(t.latest_id, tp);
      }
    }
    if (list.length && typeof computeReplyThreads === "function") {
      try {
        const info = computeReplyThreads(list);
        if (info?.allMsgToRoot && info?.allThreads) {
          for (const e of list) {
            if (!e?.id || map.has(e.id)) continue;
            const rootId = info.allMsgToRoot.get(e.id);
            const th = rootId ? info.allThreads.get(rootId) : null;
            const tp = isUsableCiteTopic(th?.topic);
            if (tp) map.set(e.id, tp);
          }
        }
      } catch {}
    }
    for (const e of list) {
      if (!e?.id) continue;
      const direct = isUsableCiteTopic(e.topic);
      if (direct) map.set(e.id, direct);
    }
    return map;
  }

  function buildCiteShortLabel(entry, opts = null) {
    const e = entry || {};
    const directTopic = isUsableCiteTopic(opts?.topic ?? e.topic);
    if (directTopic) {
      const clipped = clipCiteLabel(directTopic);
      if (clipped) return clipped;
    }
    if (e.id && opts?.topicMap instanceof Map) {
      const mapped = isUsableCiteTopic(opts.topicMap.get(e.id));
      if (mapped) {
        const clipped = clipCiteLabel(mapped);
        if (clipped) return clipped;
      }
    } else if (e.id && opts?.resolveTopic !== false && typeof allKnownEntries === "function") {
      const mapped = isUsableCiteTopic(buildEntryCiteTopicMap(allKnownEntries()).get(e.id));
      if (mapped) {
        const clipped = clipCiteLabel(mapped);
        if (clipped) return clipped;
      }
    }

    const rawText = String(e.text || "");
    const plain = typeof threadEntryPlainText === "function" ? threadEntryPlainText(e) : rawText;
    const lines = typeof cleanThreadLines === "function" ? cleanThreadLines(plain) : [sanitizeCiteLabel(plain)].filter(Boolean);
    if (lines.length) {
      let lineIdx = 0;
      while (lineIdx < lines.length - 1 && typeof isThreadAckPhrase === "function" && isThreadAckPhrase(stripLeadingThreadAck(lines[lineIdx]))) {
        lineIdx++;
      }
      let lead = typeof stripLeadingThreadAck === "function" ? stripLeadingThreadAck(lines[lineIdx]) : lines[lineIdx];
      if (!sanitizeCiteLabel(lead)) lead = lines[lineIdx];
      const clause = typeof extractThreadTitleClause === "function" ? (extractThreadTitleClause(lead) || lead) : lead;
      const clipped = clipCiteLabel(clause);
      if (clipped) return clipped;
    }
    const rawClipped = clipCiteLabel(plain);
    if (rawClipped) return rawClipped;

    if (/\[image:[^\]]+\]/i.test(rawText)) {
      return clipCiteLabel(tx("calico.imageMsg", "图片消息")) || "图片消息";
    }
    if (e.role === "user" && typeof splitUserAttachmentBlock === "function") {
      const split = splitUserAttachmentBlock(rawText);
      if (split.paths?.length) {
        const hasImg = split.paths.some((p) => typeof IMG_EXT !== "undefined" && IMG_EXT.test(p));
        const fb = hasImg ? tx("calico.imageMsg", "图片消息") : tx("calico.attachMsg", "附件消息");
        return clipCiteLabel(fb) || "附件消息";
      }
    }
    if (/^[ \t]{0,3}(?:`{3,}|~{3,})/m.test(rawText)) {
      return clipCiteLabel(tx("calico.codeSnippet", "代码片段")) || "代码片段";
    }
    if (Array.isArray(e.options) && e.options.some((o) => typeof o === "string" && o.trim())) {
      return clipCiteLabel(tx("calico.citeFallbackPending", "待拍板消息")) || "待拍板消息";
    }
    return clipCiteLabel(tx("calico.citeFallbackMsg", "历史消息")) || "历史消息";
  }

  function insertCiteTokenIntoValue(value, start, end, label, entryId, opts = null) {
    const text = String(value ?? "");
    const eid = String(entryId || "").trim();
    const safeLabel = sanitizeCiteLabel(label) || clipCiteLabel(tx("calico.citeFallbackMsg", "历史消息")) || "历史消息";
    const s = Math.max(0, Math.min(text.length, typeof start === "number" ? start : text.length));
    const e = Math.max(s, Math.min(text.length, typeof end === "number" ? end : s));
    const before = text.slice(0, s);
    const after = text.slice(e);
    const needLeadSpace = !opts?.fromHashTrigger && before.length > 0 && !/[\s\u00A0\u3000(\[{（【「『“‘：，、；]$/.test(before);
    const lead = needLeadSpace ? " " : "";
    const token = `[${safeLabel}](#${eid})`;
    const hasTrailSpace = /^[ \t]/.test(after);
    const trail = hasTrailSpace ? "" : " ";
    const nextValue = before + lead + token + trail + after;
    const caret = before.length + lead.length + token.length + 1;
    return { value: nextValue, caret, token, from: s, to: e, insert: lead + token + trail };
  }

  function extractHashCiteTrigger(value, caretPos, selectionEnd = caretPos) {
    const text = String(value ?? "");
    const start = typeof caretPos === "number" ? caretPos : text.length;
    const end = typeof selectionEnd === "number" ? selectionEnd : start;
    if (start !== end || start <= 0 || start > text.length) return null;
    const before = text.slice(0, start);
    const m = before.match(/(?:^|[\s\u00A0\u3000])#([^\s\u00A0\u3000]*)$/);
    if (!m) return null;
    const query = m[1] || "";
    if (query.startsWith("#")) return null;
    const hashStart = start - query.length - 1;
    return { start: hashStart, end: start, query };
  }

  // `@` mentions one of the human's own sessions. It opens at line start,
  // after whitespace or after a non-ASCII char (`看下@…`), never inside an email.
  function extractSessionCiteTrigger(value, caretPos, selectionEnd = caretPos) {
    const text = String(value ?? "");
    const start = typeof caretPos === "number" ? caretPos : text.length;
    const end = typeof selectionEnd === "number" ? selectionEnd : start;
    if (start !== end || start <= 0 || start > text.length) return null;
    const m = text.slice(0, start).match(/(?:^|\s|[^\x00-\x7F])@([^\s@]*)$/);
    if (!m) return null;
    const query = m[1] || "";
    return { start: start - query.length - 1, end: start, query, mark: "@" };
  }
  const extractCiteTrigger = (value, caretPos, selectionEnd, hash = false) =>
    (hash && extractHashCiteTrigger(value, caretPos, selectionEnd)) || (hash === "only" ? null : extractSessionCiteTrigger(value, caretPos, selectionEnd));

  function sessionCiteTarget(src) {
    if (!src || src.hub) return "";
    const kind = String(src.kind || "").toLowerCase();
    // The hub reads Codex only by its full session id.
    if ((kind === "codex" || kind === "windows-codex") && !UUID_FULL_RE.test(src.session || "")) return "";
    const cwd = tilde(src.cwd || "");
    const target = `/s/${kind}/${src.session || ""}${src.machine ? "@" + src.machine : ""}${/^[~\w./-]{1,240}$/.test(cwd) ? "?cwd=" + cwd : ""}`;
    return SESSION_REF_TARGET_RE.test(target) ? target : "";
  }
  // Sidebar sessions the human started (live panes, external, ended) as the
  // sidebar's own selection lists them (11a, each conversation once), newest
  // first or ranked by the sidebar search; Calico's own workers are excluded.
  function rankSessionCiteCandidates(query, limit = CITE_SUGGEST_MAX_ITEMS) {
    const pool = [];
    for (const t of collectSearchableTasks()) {
      const target = t.action.kind === "pane" || t.action.kind === "ext" || t.action.kind === "hist" ? sessionCiteTarget(t.src) : "";
      if (target) pool.push({ ...t, target });
    }
    const q = String(query || "").trim();
    const ranked = q ? scoreAndFilterTasks(pool, q) : pool.sort((a, b) => (b.timeMs || 0) - (a.timeMs || 0));
    const out = [];
    for (const t of ranked) {
      // Machine first: same-title sessions on different computers stay apart even when the summary is clipped.
      const where = t.src?.machine ? machineName(t.src.machine) : "";
      out.push({
        id: t.key,
        target: t.target,
        label: clipCiteLabel(t.displayTitle) || t.displayTitle,
        summary: [where, ...String(t.subText || "").split(" · ").filter((s) => s !== where)].filter(Boolean).join(" · "),
        when: t.timeMs ? ago(t.timeMs) : "",
        isPending: t.stateBucket === "blocked",
      });
      if (out.length >= limit) break;
    }
    return out;
  }

  function citeSummaryAddsNothing(label, summary) {
    const lbl = normalizeThreadCompareText(label), sum = normalizeThreadCompareText(summary);
    return !summary || !!(lbl && sum && lbl.includes(sum));
  }
  // `#` lists topics too, each cited by its latest message: with no query the ones in motion first, else the best match.
  function rankTopicCiteCandidates(query) {
    const squash = (s) => s.replace(/[\s#\-_:/`*]+/g, "");
    const q = String(query ?? "").trim().toLowerCase(), compactQ = squash(q);
    const active = sup?.topics || [], seen = new Set(), scored = [];
    [...active, ...(sup?.threads || [])].forEach((t, i) => {
      const id = [t?.latest_id, t?.root_id].find((x) => /^e\d+$/.test(x || "") && !isPendingChatDelete(x));
      const topic = isUsableCiteTopic(t?.topic || t?.title), key = normalizeTopicKey(topic);
      if (!id || !topic || t.closed || seen.has(t.root_id) || seen.has(key)) return;
      if (!t.topic && !(t.total_count > 1)) return; // a message on its own: it is under messages
      seen.add(t.root_id).add(key);
      const label = clipCiteLabel(topic), names = [label, topic, cleanTopicText(t.full_title || t.title || "")].map((s) => s.toLowerCase());
      const isPending = !!(t.pending_kind || t.pending_ids?.length);
      const moving = !!(t.router_busy || t.active_workers?.length || t.has_waiting_timer || t.stuck);
      let score = 0;
      if (!q) score = (moving ? 8 : 0) + (t.pinned ? 4 : 0) + (isPending ? 3 : 0) + (i < active.length ? 10 : 0);
      else {
        if (names[0] === q || names[1] === q) score = 120;
        else if (names.some((s) => s.startsWith(q))) score = 100;
        else if (names.some((s) => s.includes(q))) score = 80;
        else if (compactQ.length >= 2 && names.some((s) => squash(s).includes(compactQ))) score = 65;
        else return;
        score += (isPending ? 6 : 0) + (moving ? 4 : 0) + (t.pinned ? 2 : 0) + (i < active.length ? 2 : 0);
      }
      const summary = citeEntrySummary(t.preview || "");
      scored.push({
        kind: "topic",
        id: "topic:" + (t.root_id || id),
        target: id,
        label,
        summary: citeSummaryAddsNothing(label, summary) ? "" : summary,
        when: t.latest_at ? sepTime(t.latest_at) : "",
        isPending,
        score,
        atMs: toValidTs(t.latest_at),
      });
    });
    return scored.sort((a, b) => b.score - a.score || b.atMs - a.atMs).slice(0, q ? 5 : 4);
  }

  function rankCiteCandidates(entries, query, opts = null) {
    const list = Array.isArray(entries) ? entries : [];
    const limit = Math.max(1, Math.min(8, Number(opts?.limit) || CITE_SUGGEST_MAX_ITEMS));
    const q = String(query ?? "").trim().toLowerCase();
    const compactQ = q.replace(/[\s#\-_:/]+/g, "");
    const topicMap = opts?.topicMap instanceof Map ? opts.topicMap : buildEntryCiteTopicMap(list);
    const seen = new Set();
    const dedup = [];
    for (let i = list.length - 1; i >= 0; i--) {
      const e = list[i];
      if (!e || !e.id || !/^e\d+$/.test(String(e.id))) continue;
      if (e.role !== "calico" && e.role !== "user") continue;
      if (seen.has(e.id)) continue;
      if (typeof isHiddenSuperEntry === "function" && isHiddenSuperEntry(e)) continue;
      seen.add(e.id);
      dedup.push({ entry: e, recency: i });
    }

    const scored = [];
    for (let idx = 0; idx < dedup.length; idx++) {
      const { entry: e, recency } = dedup[idx];
      const topic = topicMap.get(e.id) || "";
      const label = buildCiteShortLabel(e, { topic, topicMap, resolveTopic: false });
      const rawPlain = typeof threadEntryPlainText === "function" ? threadEntryPlainText(e) : String(e.text || "");
      const summary = citeEntrySummary(rawPlain);
      const isPending = typeof opts?.isPending === "function" ? !!opts.isPending(e) : isCiteTargetOpenPending(e, e.id);
      const when = e.at ? sepTime(e.at) : "";
      let score = 0;
      if (!q) {
        score = 10;
      } else {
        const idLow = String(e.id).toLowerCase();
        const topicLow = topic.toLowerCase();
        const labelLow = label.toLowerCase();
        const bodyLow = String(rawPlain || "").toLowerCase();
        const compactTopic = topicLow ? topicLow.replace(/[\s#\-_:/`*]+/g, "") : "";
        const compactLabel = labelLow.replace(/[\s#\-_:/`*]+/g, "");
        const compactBody = bodyLow.replace(/[\s#\-_:/`*]+/g, "");
        if (idLow === q || (/^\d+$/.test(q) && idLow === "e" + q)) score = 120;
        else if ((topicLow && topicLow.startsWith(q)) || labelLow.startsWith(q)) score = 100;
        else if ((topicLow && topicLow.includes(q)) || labelLow.includes(q)) score = 80;
        else if (idLow.startsWith(q) || (/^\d+$/.test(q) && idLow.startsWith("e" + q))) score = 70;
        else if (compactQ.length >= 2 && ((compactTopic && compactTopic.includes(compactQ)) || compactLabel.includes(compactQ))) score = 65;
        else if (bodyLow.startsWith(q)) score = 50;
        else if (bodyLow.includes(q)) score = 40;
        else if (compactQ.length >= 2 && compactBody.includes(compactQ)) score = 35;
        if (!score) continue;
        if (isPending) score += 6;
      }
      const displaySummary = citeSummaryAddsNothing(label, summary)
        ? (e.role === "user" ? tx("common.you", "你") : (typeof identityDisplayName === "function" ? identityDisplayName() : "Calico"))
        : summary;
      scored.push({
        id: e.id,
        entry: e,
        topic,
        label,
        summary: displaySummary,
        when,
        isPending,
        score,
        recency,
      });
    }
    scored.sort((a, b) => (b.score - a.score) || (b.recency - a.recency));
    return scored.slice(0, limit);
  }

  // Topics, then messages, less the ones the topics listed are cited by.
  function rankHashCiteCandidates(query) {
    const topics = rankTopicCiteCandidates(query), limit = !topics.length ? CITE_SUGGEST_MAX_ITEMS : query ? 5 : 4;
    const msgs = rankCiteCandidates(typeof allKnownEntries === "function" ? allKnownEntries() : [], query, { limit: limit + topics.length });
    return [...topics, ...msgs.filter((m) => !topics.some((t) => t.target === m.id)).slice(0, limit)];
  }

  var citeSuggestState = { // var: a render can ask before this line has run
    open: false,
    items: [],
    activeIdx: 0,
    trigger: null,
    dismissedHashPos: -1,
    pointerInside: false,
    pointerInsideUntil: 0,
    bound: false,
    activeMenuKind: "",
    input: null, // the composer the list is for (bindCiteSuggest)
    chosen: false, // an item picked out by arrow keys or the pointer
  };
  function citeInput() {
    return citeSuggestState.input || superInputEl();
  }

  function isCompetingSlashMenuOpen(input) {
    if (citeSuggestState.activeMenuKind && citeSuggestState.activeMenuKind !== "cite") return true;
    const val = String(input?.value || "");
    const caret = typeof input?.selectionStart === "number" ? input.selectionStart : val.length;
    if (/^\/[^\s]*$/.test(val.slice(0, caret))) return true;
    if (typeof document !== "undefined" && typeof document.querySelectorAll === "function") {
      try {
        const nodes = document.querySelectorAll('#slash-menu:not([hidden]), .slash-menu:not([hidden]), [data-composer-menu="slash"]:not([hidden])');
        for (const n of nodes || []) {
          if (n && !n.hidden && n.getAttribute?.("aria-hidden") !== "true") return true;
        }
      } catch {}
    }
    return false;
  }

  function notifyComposerMenuState(kind, open) {
    if (open) {
      citeSuggestState.activeMenuKind = kind || "";
      if (kind !== "cite") closeSuperCiteSuggest();
    } else if (!kind || citeSuggestState.activeMenuKind === kind) {
      citeSuggestState.activeMenuKind = "";
    }
  }

  function isSuperCiteSuggestOpen() {
    return !!citeSuggestState?.open && citeSuggestState.items.length > 0;
  }

  function closeSuperCiteSuggest(opts = null) {
    const wasOpen = citeSuggestState.open;
    citeSuggestState.open = false;
    citeSuggestState.items = [];
    citeSuggestState.activeIdx = 0;
    if (opts?.dismissAt != null) citeSuggestState.dismissedHashPos = opts.dismissAt;
    if (opts?.clearDismiss) citeSuggestState.dismissedHashPos = -1;
    citeSuggestState.trigger = null;
    citeSuggestState.chosen = false;
    if (citeSuggestState.activeMenuKind === "cite") citeSuggestState.activeMenuKind = "";
    const pop = $("#cite-suggest");
    if (pop) {
      pop.hidden = true;
      pop.replaceChildren?.();
    }
    const inp = citeInput();
    if (inp) {
      inp.setAttribute?.("aria-expanded", "false");
      inp.removeAttribute?.("aria-activedescendant");
    }
    syncCiteMarkButtons();
    if (typeof syncComposerSuggest === "function") syncComposerSuggest({ ui: 1 });
    return wasOpen;
  }
  function openCiteMark() {
    return isSuperCiteSuggestOpen() && citeSuggestState.input === superInputEl() ? citeSuggestState.trigger.mark || "#" : "";
  }
  function syncCiteMarkButtons() {
    for (const b of $("#super-composer")?.querySelectorAll?.(".cite-mark") || []) {
      const on = b.dataset.mark === openCiteMark();
      b.classList.toggle("is-active", on);
      b.setAttribute("aria-expanded", String(on));
    }
  }
  // The # and @ buttons of Calico's composer: as if the mark was typed at the caret. Pressed again, the list shuts.
  function pressCiteMark(mark) {
    const inp = superInputEl(), start = inp.selectionStart, end = inp.selectionEnd, before = inp.value.slice(0, start);
    const typed = extractCiteTrigger(inp.value, start, end, true);
    if (openCiteMark() === mark) closeSuperCiteSuggest({ dismissAt: citeSuggestState.trigger.start });
    else if (mark === "@" && !rankSessionCiteCandidates("", 1).length) toast(tx("calico.refAtNone", "还没有可以引用的会话"));
    else if (typed && (typed.mark || "#") === mark) {
      closeSuperCiteSuggest({ clearDismiss: true });
      syncSuperCiteSuggest({ force: true }, inp);
    } else {
      const insert = (before && !/\s$/.test(before) ? " " : "") + mark;
      applySuperInputCiteValue(inp, { value: before + insert + inp.value.slice(end), caret: start + insert.length, from: start, to: end, insert });
    }
    inp.focus({ preventScroll: true });
  }

  function updateCiteSuggestActiveDOM(opts = null) {
    const pop = $("#cite-suggest");
    const inp = citeInput();
    if (!pop || !citeSuggestState.open) return;
    const shouldScroll = !!opts?.scroll;
    const btns = pop.querySelectorAll?.(".cite-suggest-item") || [];
    let activeId = "";
    for (let i = 0; i < btns.length; i++) {
      const on = i === citeSuggestState.activeIdx;
      btns[i].classList?.toggle?.("is-active", on);
      btns[i].setAttribute?.("aria-selected", on ? "true" : "false");
      if (on) {
        activeId = btns[i].id || "";
        if (shouldScroll) btns[i].scrollIntoView?.({ block: "nearest" });
      }
    }
    if (inp) {
      if (activeId) inp.setAttribute?.("aria-activedescendant", activeId);
      else inp.removeAttribute?.("aria-activedescendant");
    }
  }

  function renderSuperCiteSuggest() {
    const pop = $("#cite-suggest");
    const inp = citeInput();
    if (!pop) return;
    if (!citeSuggestState.open || !citeSuggestState.items.length) {
      closeSuperCiteSuggest();
      return;
    }
    const ariaLbl = citeSuggestState.trigger?.mark === "@" ? tx("calico.citeSessionAria", "引用会话") : tx("calico.citeSuggestAria", "引用话题或消息");
    if (pop.getAttribute?.("aria-label") !== ariaLbl) pop.setAttribute?.("aria-label", ariaLbl);
    const html = citeSuggestState.items.map((item, i, all) => {
      const sec = all[0].kind !== "topic" || (i && all[i - 1].kind === item.kind) ? "" // headed only when topics lead the list
        : `<div class="cite-suggest-sec" role="presentation">${esc(item.kind === "topic" ? tx("calico.citeSecTopics", "话题") : tx("calico.citeSecMessages", "消息"))}</div>`;
      const on = i === citeSuggestState.activeIdx;
      const optId = `cite-suggest-opt-${i}`;
      const dot = item.isPending ? `<span class="cite-pending-dot" aria-hidden="true"></span>` : "";
      const sum = item.summary ? `<span class="cs-sum">${esc(item.summary)}</span>` : "";
      const when = item.when ? `<span class="cs-time">${esc(item.when)}</span>` : "";
      return `${sec}<button type="button" role="option" id="${optId}" class="cite-suggest-item${on ? " is-active" : ""}" data-cite-idx="${i}" data-cite-id="${esc(item.id)}" aria-selected="${on ? "true" : "false"}" tabindex="-1">${item.kind === "topic" ? ICON_CITE_SUGGEST_TOPIC : ICON_CITE_SUGGEST_ARROW}<span class="cs-lbl">${esc(item.label)}</span>${dot}${sum}${when}</button>`;
    }).join("");
    pop.innerHTML = html;
    // One list, above the box of the composer it is for (placeCiteSuggest: the new chat's, a comment's).
    const form = inp?._cite?.form, wrap = $("#cite-suggest-wrap");
    if (form && wrap && !form.contains(wrap)) {
      const box = form.querySelector(".cbox");
      if (box?.querySelector(".plan")) box.querySelector(".files").before(wrap); // under the plan and the notes, by the words
      else box?.before(wrap);
    }
    if (!placeCiteSuggest()) return;
    syncElVH(pop);
    pop.hidden = false;
    if (inp) {
      inp.setAttribute?.("aria-controls", "cite-suggest");
      inp.setAttribute?.("aria-autocomplete", "list");
      inp.setAttribute?.("aria-expanded", "true");
      inp.setAttribute?.("aria-activedescendant", `cite-suggest-opt-${citeSuggestState.activeIdx}`);
    }
    syncCiteMarkButtons();
    if (typeof syncComposerSuggest === "function") syncComposerSuggest();
  }

  // The new chat's box sits in a scrolling page: there the list opens where more of it shows, above the box or below
  // it (is-below), no taller than that, and follows the page as it scrolls or resizes. So it does for a comment on a
  // message, over the page (is-floating): what scrolls would cut it off there. Its box gone or out of sight, it shuts
  // (false). Elsewhere: above, as styled.
  function placeCiteSuggest() {
    const inp = citeSuggestState.input, form = inp?._cite?.form, comment = form ? null : inp?.closest?.("[data-inline-box]");
    const pop = $("#cite-suggest"), wrap = $("#cite-suggest-wrap"), cbox = comment || form?.querySelector?.(".cbox");
    const page = comment ? viewScroller("calico") : form?.closest?.(".nc-body");
    if (!pop || !wrap) return false;
    wrap.classList?.toggle?.("is-floating", !!comment);
    if (!comment) wrap.style?.removeProperty?.("inset");
    if (!page || !cbox) {
      if (!form) closeSuperCiteSuggest({ clearDismiss: true });
      wrap.classList?.remove?.("is-below");
      pop.style.removeProperty?.("--cite-room");
      return !!form;
    }
    if (!page._citeFollow) {
      page._citeFollow = () => { if (isSuperCiteSuggestOpen()) placeCiteSuggest(); };
      page.addEventListener("scroll", page._citeFollow, { passive: true });
      addEventListener("resize", page._citeFollow, { passive: true });
    }
    const p = page.getBoundingClientRect(), b = cbox.getBoundingClientRect(), above = b.top - p.top - 16, below = p.bottom - b.bottom - 16;
    const down = comment ? below > 240 || below > above : above < 96 && below > above; // a comment's: off the message it is on
    if (comment) {
      if (!b.height || b.bottom < p.top || b.top > p.bottom) {
        closeSuperCiteSuggest({ clearDismiss: true });
        return false;
      }
      if (wrap.parentElement !== document.body) document.body.append(wrap);
      wrap.style.inset = `${down ? b.bottom : b.top}px ${document.documentElement.clientWidth - b.right}px auto ${b.left}px`;
    } else if (down !== (wrap.previousElementSibling === cbox)) (down ? cbox.after(wrap) : cbox.before(wrap));
    wrap.classList.toggle("is-below", down);
    pop.style.setProperty("--cite-room", Math.max(44, down ? below : above) + "px"); // 44: one row, never none
    // Shrunk, the list keeps its active item in view (Enter takes that one); itself only, not the page.
    const act = pop.querySelector?.(".cite-suggest-item.is-active");
    if (act && act.offsetTop + act.offsetHeight > pop.scrollTop + pop.clientHeight) pop.scrollTop = act.offsetTop + act.offsetHeight - pop.clientHeight;
    else if (act && act.offsetTop < pop.scrollTop) pop.scrollTop = act.offsetTop;
    return true;
  }

  // res: insertCiteTokenIntoValue's. In an editor it goes in as an edit (undo, folds and pills kept), else by value.
  function applySuperInputCiteValue(inp, res) {
    if (!inp) return;
    if (inp.replaceRange) inp.replaceRange(res.from, res.to, res.insert);
    else inp.value = res.value;
    inp.focus?.({ preventScroll: true });
    if (typeof inp.setSelectionRange === "function") {
      try { inp.setSelectionRange(res.caret, res.caret); } catch {}
    } else {
      inp.selectionStart = res.caret;
      inp.selectionEnd = res.caret;
    }
    syncSuperInputCiteValue(inp);
  }

  // A cite edit tells the composer as typing does (bindComposer: size, draft, typing pulse; the list).
  function syncSuperInputCiteValue(inp) {
    if (!inp.dataset?.inlineInput) grow(inp);
    try {
      if (typeof Event === "function" && typeof inp.dispatchEvent === "function") {
        inp.dispatchEvent(new Event("input", { bubbles: true }));
      }
    } catch {}
  }

  function insertEntryCiteIntoSuperInput(entry, opts = null) {
    const inp = superInputEl();
    if (!inp || !entry || !entry.id) return false;
    closeSuperCiteSuggest({ clearDismiss: true });
    const label = opts?.label || buildCiteShortLabel(entry);
    const val = String(inp.value || "");
    const hasStart = typeof inp.selectionStart === "number" && Number.isFinite(inp.selectionStart);
    const hasEnd = typeof inp.selectionEnd === "number" && Number.isFinite(inp.selectionEnd);
    const start = hasStart ? inp.selectionStart : val.length;
    const end = hasEnd ? inp.selectionEnd : start;
    const res = insertCiteTokenIntoValue(val, start, end, label, entry.id, { fromHashTrigger: false });
    applySuperInputCiteValue(inp, res);
    return true;
  }

  // The trigger the list was opened for, if the draft still has it at the caret, as typed (not sent, switched or moved off).
  function liveCiteTrigger(inp) {
    const val = String(inp?.value || ""), s = typeof inp?.selectionStart === "number" ? inp.selectionStart : val.length;
    const trig = inp?._cite && extractCiteTrigger(val, s, typeof inp.selectionEnd === "number" ? inp.selectionEnd : s, inp._cite.hash);
    return trig && sameCiteTrigger(trig, citeSuggestState.trigger) ? trig : null;
  }
  function sameCiteTrigger(a, b) {
    return !!a && !!b && a.start === b.start && a.query === b.query && a.mark === b.mark;
  }
  // A session goes in by its link `[label](#/s/…)` (a pill); its hub ID is resolved as the message is sent: by
  // the hub for Calico (sessionRefsIn), by withSessionIDs for an agent.
  function pickSuperCiteSuggestItem(idx) {
    const inp = citeSuggestState.input, item = citeSuggestState.items[idx], trig = liveCiteTrigger(inp);
    closeSuperCiteSuggest({ clearDismiss: true });
    if (!item || !trig) return false;
    const res = insertCiteTokenIntoValue(inp.value, trig.start, trig.end, item.label, item.target || item.id, { fromHashTrigger: true });
    applySuperInputCiteValue(inp, res);
    return true;
  }
  // A picked session's hub ID (it names one only Calico can resolve), "" when the hub has none.
  async function sessionRefId(item) {
    const m = item.target.match(SESSION_REF_TARGET_RE);
    return (await api("/api/super/ref", { body: { kind: m[1], session: m[2], machine: m[3] || "", cwd: m[4] || "", title: item.label }, local: true }))?.id || "";
  }
  // A session by hub ID as an agent gets it: `[label](#s456)` and how to read it.
  function sessionCiteText(ref, id) {
    return tx("nc.citeText", "{ref}（可用 `calico session show {id}` 读取）", { ref, id });
  }
  // An agent can't follow a `[label](#/s/…)` link: as a message goes to one of this Hub's (to: its row, which its
  // composer sends to; "new": a new chat's, not listed yet), send(text) gets each as its session's hub ID and how to
  // read it (sessionCiteText). A row gone from the list, a shell (it runs what was typed) and a linked Hub's (its IDs
  // are its own) get it as written, as does text with no link, at once. One the hub can't name keeps it unsent.
  function withSessionIDs(text, send, to) {
    if (to !== "new" && (!to || to.hub || !actsOf(to).send)) return send(text);
    const links = sessionLinks(text).filter(l => !l.hint);
    if (!links.length) return send(text);
    const deliver = (ids) => {
      let out = "", at = 0;
      links.forEach(({ index, ref, label, target }, i) => {
        if (!ids[i]) throw new Error(tx("nc.citeNoId", "没能取得引用会话的编号，消息没有发出"));
        const short = target.startsWith("/") ? insertCiteTokenIntoValue("", 0, 0, label.trim(), ids[i]).token : ref;
        out += text.slice(at, index) + sessionCiteText(short, ids[i]);
        at = index + ref.length;
      });
      return send(out + text.slice(at));
    };
    // Copied or forked questions already carry the Hub ID. They need no lookup.
    const ids = links.map(l => l.target.startsWith("/") ? sessionRefId(l) : l.target);
    return ids.every(id => typeof id === "string") ? deliver(ids) : Promise.all(ids).then(deliver);
  }

  // The list follows the caret in a composer bound by bindCiteSuggest (by default the one it is for).
  function syncSuperCiteSuggest(opts = null, inp = citeInput()) {
    const c = inp?._cite;
    if (!c) return false;
    if (!c.active()) {
      if (citeSuggestState.input === inp) closeSuperCiteSuggest({ clearDismiss: true });
      return false;
    }
    if (citeSuggestState.input !== inp) {
      closeSuperCiteSuggest({ clearDismiss: true });
      citeSuggestState.input = inp;
    }
    const ime = inp._imeTracker;
    if (!opts?.force && (ime?.composing || superComposing)) {
      return isSuperCiteSuggestOpen();
    }
    const val = String(inp.value || "");
    const caretStart = typeof inp.selectionStart === "number" ? inp.selectionStart : val.length;
    const caretEnd = typeof inp.selectionEnd === "number" ? inp.selectionEnd : caretStart;
    const trig = extractCiteTrigger(val, caretStart, caretEnd, c.hash);
    if (!trig) { // most keys typed: look no further
      if (citeSuggestState.open || citeSuggestState.dismissedHashPos !== -1) closeSuperCiteSuggest({ clearDismiss: true });
      return false;
    }
    if (isCompetingSlashMenuOpen(inp)) {
      closeSuperCiteSuggest();
      return false;
    }
    if (citeSuggestState.dismissedHashPos === trig.start) {
      closeSuperCiteSuggest();
      return false;
    }
    citeSuggestState.dismissedHashPos = -1;
    const items = trig.mark === "@" ? rankSessionCiteCandidates(trig.query) : rankHashCiteCandidates(trig.query);
    if (!items.length) {
      closeSuperCiteSuggest();
      return false;
    }
    const prevId = citeSuggestState.open && citeSuggestState.items[citeSuggestState.activeIdx]?.id;
    const keepIdx = prevId ? items.findIndex((x) => x.id === prevId) : -1;
    if (!sameCiteTrigger(trig, citeSuggestState.trigger)) citeSuggestState.chosen = false; // picked out at another @, or before more was typed
    citeSuggestState.open = true;
    citeSuggestState.trigger = trig;
    citeSuggestState.items = items;
    citeSuggestState.activeIdx = keepIdx >= 0 ? keepIdx : 0;
    citeSuggestState.activeMenuKind = "cite";
    if (pendingOpen && c.form) {
      pendingOpen = false;
      renderPendingBar({ skipJump: true });
    }
    try {
      if (typeof CustomEvent === "function" && typeof document?.dispatchEvent === "function") {
        document.dispatchEvent(new CustomEvent("calico:composer-menu-open", { detail: { kind: "cite" } }));
      }
    } catch {}
    renderSuperCiteSuggest();
    return isSuperCiteSuggestOpen();
  }

  function syncSuperCiteSuggestLang() {
    if (isSuperCiteSuggestOpen()) syncSuperCiteSuggest({ force: true });
  }

  function handleSuperCiteSuggestKeydown(e, ime, input) {
    if (!isSuperCiteSuggestOpen() || input !== citeSuggestState.input) return false;
    if (isIMEComposing(e, ime)) return false;
    if (isPostCompositionSafariEnter(e, ime)) {
      e.preventDefault();
      return true;
    }
    const key = e.key;
    // Left from a draft that changed since (sent, switched), or in an agent's box before an item was picked out
    // (its `@path` mentions): the key does as usual.
    const pick = key === "Enter" || key === "Tab";
    if (!liveCiteTrigger(input) || (pick && input._cite.choose && !citeSuggestState.chosen)) {
      closeSuperCiteSuggest({ clearDismiss: true });
      return false;
    }
    if (key === "ArrowDown") {
      e.preventDefault();
      e.stopPropagation();
      citeSuggestState.chosen = true;
      citeSuggestState.activeIdx = (citeSuggestState.activeIdx + 1) % citeSuggestState.items.length;
      updateCiteSuggestActiveDOM({ scroll: true });
      return true;
    }
    if (key === "ArrowUp") {
      e.preventDefault();
      e.stopPropagation();
      citeSuggestState.chosen = true;
      citeSuggestState.activeIdx = (citeSuggestState.activeIdx - 1 + citeSuggestState.items.length) % citeSuggestState.items.length;
      updateCiteSuggestActiveDOM({ scroll: true });
      return true;
    }
    if ((key === "Enter" && !e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) || (key === "Tab" && !e.metaKey && !e.ctrlKey && !e.altKey)) {
      e.preventDefault();
      e.stopPropagation();
      e.stopImmediatePropagation?.();
      pickSuperCiteSuggestItem(citeSuggestState.activeIdx);
      return true;
    }
    if (key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      e.stopImmediatePropagation?.();
      closeSuperCiteSuggest({ dismissAt: citeSuggestState.trigger ? citeSuggestState.trigger.start : -1 });
      return true;
    }
    return false;
  }

  // `@` (and with hash `#`, for Calico's topics and messages) opens the list in this composer; its keys go through
  // bindComposer. c: { form (none: a comment's box, over the page), hash ("only": no `@`), choose (Enter and Tab pick
  // only an item picked out first), active () }.
  function bindCiteSuggest(inp, c) {
    const pop = $("#cite-suggest");
    if (!inp || !pop || inp._cite) return;
    inp._cite = c;
    const ime = trackIME(inp);
    const sync = (opts) => syncSuperCiteSuggest(opts, inp);
    inp.addEventListener("input", (ev) => {
      if (ev?.isComposing || ime?.composing || superComposing) return;
      sync();
    });
    inp.addEventListener("compositionend", () => {
      sync({ force: true });
    });
    inp.addEventListener("click", () => {
      if (!ime?.composing && !superComposing) sync();
    });
    inp.addEventListener("keyup", (ev) => {
      if (!ev || ime?.composing || ev.isComposing || ev.keyCode === 229) return;
      if (ev.key === "ArrowLeft" || ev.key === "ArrowRight" || ev.key === "Home" || ev.key === "End") {
        sync();
      }
    });
    for (const type of ["calico:sent", "calico:draft"]) {
      inp.addEventListener(type, () => { if (citeSuggestState.input === inp) closeSuperCiteSuggest({ clearDismiss: true }); });
    }
    inp.addEventListener("blur", (ev) => {
      if (!isSuperCiteSuggestOpen() || citeSuggestState.input !== inp) return;
      const now = typeof performance !== "undefined" ? performance.now() : Date.now();
      if (citeSuggestState.pointerInside || now < citeSuggestState.pointerInsideUntil) return;
      const rel = ev?.relatedTarget;
      if (rel && pop.contains?.(rel)) return;
      closeSuperCiteSuggest({ clearDismiss: true });
    });
  }

  function bindInlineCiteSuggest(inp) {
    bindCiteSuggest(inp, { hash: "only", active: () => inp.isConnected && openInlineDecisionId === inp.dataset.inlineInput });
  }

  function initSuperCiteSuggest() {
    if (citeSuggestState.bound) return;
    citeSuggestState.bound = true;
    const pop = $("#cite-suggest");
    if (pop) pop.hidden = true;
    if (!pop) return;
    bindCiteSuggest(superInputEl(), { form: $("#super-composer"), hash: true, active: () => view === "calico" });
    // An agent's pane of this Hub (in its editor; a shell's textarea takes `@` as typed, a linked Hub's IDs are its own).
    bindCiteSuggest(paneInputEl(), { form: $("#composer"), choose: true, active: () => view === "pane" && !!paneInputEl().wanted && !find(current)?.hub });
    bindCiteSuggest(xInput, { form: $("#x-composer"), choose: true, active: () => view === "ext" && !!xInput.wanted && !(currentHistory() || shownExt())?.hub });

    for (const b of $("#super-composer")?.querySelectorAll?.(".cite-mark") || []) {
      b.addEventListener("mousedown", (ev) => ev.preventDefault()); // the caret stays
      b.addEventListener("click", () => pressCiteMark(b.dataset.mark));
    }
    pop.addEventListener("mousedown", (ev) => ev.preventDefault());
    pop.addEventListener("pointerdown", () => {
      const now = typeof performance !== "undefined" ? performance.now() : Date.now();
      citeSuggestState.pointerInside = true;
      citeSuggestState.pointerInsideUntil = now + 450;
    });
    pop.addEventListener("click", (ev) => {
      const btn = ev.target?.closest?.(".cite-suggest-item[data-cite-idx]");
      citeSuggestState.pointerInside = false;
      citeSuggestState.pointerInsideUntil = 0;
      if (!btn) return;
      ev.preventDefault();
      ev.stopPropagation();
      const idx = Number(btn.dataset.citeIdx);
      if (Number.isInteger(idx) && idx >= 0) pickSuperCiteSuggestItem(idx);
    });
    pop.addEventListener("pointermove", (ev) => {
      if (ev?.pointerType === "touch") return;
      const btn = ev.target?.closest?.(".cite-suggest-item[data-cite-idx]");
      if (!btn) return;
      const idx = Number(btn.dataset.citeIdx);
      if (Number.isInteger(idx) && idx >= 0 && idx < citeSuggestState.items.length) {
        citeSuggestState.chosen = true;
        if (idx === citeSuggestState.activeIdx) return;
        citeSuggestState.activeIdx = idx;
        updateCiteSuggestActiveDOM({ scroll: false });
      }
    });

    document.addEventListener("pointerup", (ev) => {
      if (citeSuggestState.pointerInside && pop.contains?.(ev?.target)) {
        const now = typeof performance !== "undefined" ? performance.now() : Date.now();
        citeSuggestState.pointerInsideUntil = now + 350;
      }
      citeSuggestState.pointerInside = false;
    }, { capture: true, passive: true });
    document.addEventListener("pointercancel", () => {
      citeSuggestState.pointerInside = false;
      citeSuggestState.pointerInsideUntil = 0;
    }, { capture: true, passive: true });
    document.addEventListener("pointerdown", (ev) => {
      if (!isSuperCiteSuggestOpen()) return;
      const t = ev.target, inp = citeSuggestState.input;
      if (pop.contains?.(t) || t === inp || inp?.contains?.(t) || t?.closest?.(".cite-mark")) return;
      citeSuggestState.pointerInside = false;
      citeSuggestState.pointerInsideUntil = 0;
      closeSuperCiteSuggest({ clearDismiss: true });
    }, { capture: true });
    document.addEventListener("calico:composer-menu-open", (ev) => {
      const kind = ev?.detail?.kind || "";
      if (kind && kind !== "cite") notifyComposerMenuState(kind, true);
    });
    document.addEventListener("calico:composer-menu-close", (ev) => {
      const kind = ev?.detail?.kind || "";
      notifyComposerMenuState(kind, false);
    });
    window.addEventListener("hashchange", () => closeSuperCiteSuggest({ clearDismiss: true }));
    window.__calicoComposerMenus = {
      notifyOpen: (kind) => notifyComposerMenuState(kind, true),
      notifyClose: (kind) => notifyComposerMenuState(kind, false),
      closeCite: () => closeSuperCiteSuggest(),
      isCiteOpen: () => isSuperCiteSuggestOpen(),
    };
  }

  function isEditablePasteTarget(el) {
    if (!el || el === document.body || el === document.documentElement) return false;
    const node = el.nodeType === 1 ? el : el.parentElement;
    if (!node) return false;
    if (node.isContentEditable) return true;
    const tag = String(node.tagName || "").toUpperCase();
    if (tag === "INPUT" || tag === "TEXTAREA") return true;
    const ce = node.getAttribute?.("contenteditable");
    if (ce === "" || ce === "true" || ce === "plaintext-only") return true;
    if (node.closest?.('input, textarea, [contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"], [data-inline-input]')) return true;
    return false;
  }

  function hasBlockingModalForGlobalPaste() {
    if (isLoginVisible() || $("#app")?.hidden) return true;
    if (superSearchOpen || ($("#super-search") && !$("#super-search").hidden)) return true;
    if (pickOpen || dirCtx) return true;
    if ($("#lightbox")?.open) return true;
    if (document.querySelector?.("dialog[open]")) return true;
    for (const d of document.querySelectorAll?.("dialog") || []) {
      if (d?.open) return true;
    }
    for (const sel of ["#int-modal", "#timer-modal", "#mem-import-modal", "#mobile-connect-sheet"]) {
      if ($(sel)?.open) return true;
    }
    for (const m of document.querySelectorAll?.('[aria-modal="true"]') || []) {
      if (m && !m.hidden && m.getAttribute?.("aria-hidden") !== "true") return true;
    }
    for (const ren of document.querySelectorAll?.(".pm-rename-input, .dev-rename-input, [data-rename-input], [data-topic-rename-input]") || []) {
      if (ren && !ren.hidden && !ren.closest?.("[hidden]")) return true;
    }
    if (typeof devRename !== "undefined" && devRename?.key) return true;
    if (activeWorkerKey && $("#worker-drawer") && !$("#worker-drawer").hidden) return true;
    if ($("#file-view") && !$("#file-view").hidden) return true;
    if (notesOpen && typeof isWideNotesViewport === "function" && !isWideNotesViewport()) return true;
    return false;
  }

  function findOpenInlineInputForGlobalPaste() {
    const isUsableInline = (inp) => {
      if (!inp || inp.disabled || inp.readOnly || inp.isConnected === false) return false;
      const box = inp.closest?.("[data-inline-box]");
      if (box?.hidden) return false;
      return true;
    };
    if (openInlineDecisionId) {
      const escId = typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(openInlineDecisionId) : openInlineDecisionId;
      const mInp = $("#super-thread")?.querySelector?.(`[data-inline-input="${escId}"]`);
      if (isUsableInline(mInp)) return { kind: "inline", el: mInp, id: openInlineDecisionId };
    }
    const boxes = $("#super-thread")?.querySelectorAll?.("form.reply-inline[data-inline-box]") || [];
    for (const box of boxes) {
      if (box.hidden) continue;
      const inp = box.querySelector?.("[data-inline-input]");
      if (isUsableInline(inp)) {
        return { kind: "inline", el: inp, id: inp.dataset?.inlineInput || box.dataset?.inlineBox || "" };
      }
    }
    return null;
  }

  function resolveGlobalPasteTarget() {
    if (view !== "calico") return null;
    if (hasBlockingModalForGlobalPaste()) return null;

    const inlineHit = findOpenInlineInputForGlobalPaste();
    if (inlineHit) return inlineHit;

    const vCalico = $("#v-calico");
    const superInp = superInputEl();
    if (superInp && !superInp.disabled && !superInp.readOnly && !vCalico?.hidden && !vCalico?.classList?.contains?.("is-parked")) {
      return { kind: "main", el: superInp, form: $("#super-composer") };
    }
    return null;
  }

  function handleGlobalUnfocusedPaste(ev) {
    if (!ev || ev.defaultPrevented) return;
    if (isEditablePasteTarget(document.activeElement) || isEditablePasteTarget(ev.target)) return;
    const dt = ev.clipboardData;
    if (!dt) return;
    const rawFiles = collectTransferFiles(dt);
    if (rawFiles.length) return;
    const plain = dt.getData?.("text/plain") || "";
    const html = dt.getData?.("text/html") || "";
    if (!plain.trim()) return;
    const hit = resolveGlobalPasteTarget();
    if (!hit || !hit.el) return;

    const richText = extractPastedRichLinks(html, plain);
    const textToInsert = richText !== null ? richText : plain;
    ev.preventDefault();

    const ta = hit.el;
    if (hit.kind === "inline" && hit.id) {
      focusInlineDecisionInput(hit.id);
    } else {
      trackIME(ta);
      bindCompositionGuard(ta);
      ta.focus?.({ preventScroll: true });
      const valLen = String(ta.value || "").length;
      if (valLen > 0 && (typeof ta.selectionStart !== "number" || (ta.selectionStart === 0 && ta.selectionEnd === 0))) {
        try { ta.setSelectionRange?.(valLen, valLen); } catch {}
      }
    }

    if (!insertPastedText(ta, textToInsert)) return;

    if (hit.kind === "inline") {
      syncInlineInputState(ta, { scrollIntoView: true });
    } else if (hit.form?._syncComposerUI) {
      hit.form._syncComposerUI();
    } else {
      grow(ta);
      if (replyTo?.mode === "supplement" && replyTo.entry) setInlineDraft(replyTo.entry, ta.value);
      else storeSuperDraft(superDraftKey, ta.value);
    }
  }

  function hydrateMainComposerDraft() {
    const saved = getMainComposerDraft();
    const superInp = superInputEl();
    if (!superInp || superInp.value || !saved) return;
    superInp.value = saved;
    $("#super-composer")?._syncComposerUI?.();
  }

  document.addEventListener("paste", handleGlobalUnfocusedPaste);
  hydrateMainComposerDraft();
  initSuperCiteSuggest();
  for (const [input, th] of [[paneInputEl(), $("#thread")], [xInput, $("#x-thread")]]) {
    input.addEventListener("calico:sent", () => followSentChat(th));
  }
  initSelectionQuoteReply();
  window.CalicoI18n?.onChange?.(() => refreshAllForLang());
  initSplit();
  boot();
