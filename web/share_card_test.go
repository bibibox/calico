package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShareCardEmbedded(t *testing.T) {
	t.Parallel()

	for _, rel := range []string{"share-card.js", "share-card.css"} {
		embedded, err := fs.ReadFile(FS, rel)
		if err != nil {
			t.Fatalf("web.FS missing %s: %v", rel, err)
		}
		if len(embedded) < 1024 {
			t.Fatalf("embedded web/%s unexpectedly small (%d bytes)", rel, len(embedded))
		}
		rawWeb, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read web/%s: %v", rel, err)
		}
		if len(embedded) >= len(rawWeb) {
			t.Fatalf("served web.FS %s (%d B) should be stripped smaller than raw web/%s (%d B)", rel, len(embedded), rel, len(rawWeb))
		}
	}

	if out, err := runNodeCheck(t, "", "share-card.js"); err != nil {
		t.Fatalf("node --check web/share-card.js failed: %v\n%s", err, string(out))
	}

	htmlBytes, err := fs.ReadFile(FS, "index.html")
	if err != nil {
		t.Fatalf("read served index.html: %v", err)
	}
	html := string(htmlBytes)
	for _, eager := range []string{
		`share-card.css`,
		`share-card.js`,
		`id="share-card-modal"`,
	} {
		if strings.Contains(html, eager) {
			t.Fatalf("served index.html must lazy-load %s instead of mounting it synchronously on first screen", eager)
		}
	}
	shareJSBytes, err := fs.ReadFile(FS, "share-card.js")
	if err != nil {
		t.Fatalf("read served share-card.js: %v", err)
	}
	shareJS := string(shareJSBytes)
	for _, needle := range []string{
		`id="share-card-modal"`,
		`closedby="any"`,
		`ensureModalMounted`,
	} {
		if !strings.Contains(shareJS, needle) {
			t.Fatalf("served share-card.js missing lazy modal contract %q", needle)
		}
	}
	appJS := string(AppJS())
	for _, needle := range []string{
		`function ensureShareCardLoaded()`,
		`function openShareCardForEntry(entryId)`,
		`customLink.parentNode.insertBefore(link, customLink)`,
	} {
		if !strings.Contains(appJS, needle) {
			t.Fatalf("assembled app.js missing lazy share-card loader contract %q", needle)
		}
	}
}

func TestShareCardCoreRenderingRedactionAndSafariPipeline(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	// Strictly follows Node v22 assert/strict anti-OOM rules:
	// - scalar & boolean assertions only (never pass fake DOM trees to assert)
	// - parentNode / parentElement defined non-enumerable
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const threadSrc = fs.readFileSync(process.argv[2], "utf8");
const allAppSrc = appSrc + "\n" + threadSrc;
const shareSrc = fs.readFileSync(path.join(process.cwd(), "share-card.js"), "utf8");
const shareCss = fs.readFileSync(path.join(process.cwd(), "share-card.css"), "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const htmlSrc = fs.readFileSync(path.join(process.cwd(), "index.html"), "utf8");

// ─── 1. Brand footer copy, lazy modal template & CSS static contracts ───
assert.equal(htmlSrc.includes('id="share-card-modal"'), false, "first-screen index.html must not eagerly ship #share-card-modal DOM");
assert.equal(i18nSrc.includes('"share.brandTitle"'), false, "first-screen i18n.js must not eagerly ship share-card modal strings");
assert.equal(shareSrc.includes('"share.brandTitle": "Calico · 你的个人 Super Agent"'), true, "ZH brand title matches Super Agent positioning");
assert.equal(shareSrc.includes('"share.brandSub": "开源 · 本地优先"'), true, "ZH brand subtitle matches");
assert.equal(shareSrc.includes('"share.brandTitle": "Calico · Your Personal Super Agent"'), true, "EN brand title matches Super Agent positioning");
assert.equal(shareSrc.includes('"share.brandSub": "Open-source · Local-first"'), true, "EN brand subtitle matches");
assert.equal(shareSrc.includes("多代理协同工作台") || i18nSrc.includes("多代理协同工作台"), false, "retired footer phrasing must not appear");
assert.equal(shareCss.includes("contain: style;") && shareCss.includes("transform: none;"), true, "dialog.sc-sheet uses iPad-safe contain:style + transform:none");
assert.equal(shareCss.includes("-webkit-touch-callout: default;"), true, "sc-png-img enables iOS long-press touch callout");
assert.equal(shareCss.includes("max-height: 58vh;"), false, "sc-png-img must not squish tall 2x share cards to 58vh");
assert.equal(shareSrc.includes('<dialog id="share-card-modal" class="sc-sheet" closedby="any"'), true, "lazy dialog uses standalone .sc-sheet without slide-in .sheet class");
assert.equal(shareSrc.includes('class="btn primary small" id="sc-copy-btn"'), true, "Copy image button is the primary action");
assert.equal(shareSrc.includes('class="btn small" id="sc-download-btn"'), true, "Download PNG button is the secondary action");
assert.equal(shareSrc.includes('id="sc-copy-btn-label"'), true, "Copy button includes dedicated label span that keeps the Copy image label");
assert.equal(shareSrc.includes('<div class="sc-png-view" id="sc-png-view">'), true, "Real <img> PNG preview container is visible by default");
assert.equal(shareSrc.includes('<article class="sc-card" id="sc-live-card" data-i18n-aria="share.modalTitle" aria-label="生成对话分享图" hidden>'), true, "DOM redact card starts hidden until redact mode is toggled");
assert.equal(shareSrc.includes('"share.copyHttpFallback": "当前为 HTTP 链接，浏览器限制写入剪贴板，可右键预览图复制或点下载 PNG"'), true, "ZH HTTP clipboard fallback copy matches exact 1-line guidance");
assert.equal(shareSrc.includes("share.copiedBtn"), false, "Copy button no longer swaps to a duplicate Copied label");
assert.equal(shareSrc.includes('"share.copiedToast": "已复制高清 PNG 到剪贴板"') && shareSrc.includes('"share.copiedToast": "Copied HD PNG to clipboard"'), true, "Copy success toast names no scale: a long card exports below 3×");
assert.equal(shareSrc.includes('notify(tr("share.copiedToast", "已复制高清 PNG 到剪贴板"), "ok");'), true, "Copy success toast uses ok tone");

// ─── 2. Load i18n + share-card.js in clean sandbox with recording Canvas 2D mock ───
function createShareEnv({ lang = "zh", theme = "light", coat = "border-calico", secureContext = true, clipboardMode = "ok", iosStandalone = false, locationObj = undefined, mockImageMode = "none" } = {}) {
  const toasts = [];
  const downloads = [];
  const revokedUrls = [];
  const clipboardCalls = [];
  const canvasDrawLogs = [];
  const imageLoads = [];
  const docElListeners = new Map();
  let urlSeq = 1;
  let timerSeq = 1;
  const timers = new Map();
  let blobCallbacks = [];
  let pendingBlobAsync = false;

  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  function makeNode(tag = "DIV", id = "") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      tagName: tag.toUpperCase(),
      id,
      children: [],
      dataset: {},
      style: {},
      hidden: false,
      disabled: false,
      checked: false,
      open: false,
      src: "",
      href: "",
      download: "",
      _text: "",
      _html: "",
      _className: "",
      get className() { return this._className; },
      set className(v) { this.classList._setFromString(v); },
      get textContent() { return this._text; },
      set textContent(v) { this._text = String(v ?? ""); },
      get innerHTML() { return this._html; },
      set innerHTML(v) { this._html = String(v ?? ""); },
      setAttribute(k, v) {
        const val = String(v ?? "");
        attrs.set(k, val);
        if (k === "id") this.id = val;
        if (k === "class") this.classList._setFromString(val);
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          this.dataset[camel] = val;
        }
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); if (k === "src") this.src = ""; },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      dispatchEvent(ev) {
        for (const fn of listeners.get(ev.type) || []) fn(ev);
        if (ev.bubbles && this.parentNode && typeof this.parentNode.dispatchEvent === "function") {
          this.parentNode.dispatchEvent(ev);
        }
      },
      appendChild(child) {
        if (child && typeof child === "object") {
          Object.defineProperty(child, "parentNode", { value: this, configurable: true, enumerable: false, writable: true });
          Object.defineProperty(child, "parentElement", { value: this, configurable: true, enumerable: false, writable: true });
          this.children.push(child);
        }
        return child;
      },
      remove() {},
      click() {
        if (this.tagName === "A") downloads.push({ href: this.href, download: this.download });
        this.dispatchEvent({ type: "click", target: this, bubbles: true, preventDefault() {} });
      },
      showModal() { this.open = true; },
      close() {
        if (!this.open) return;
        this.open = false;
        this.dispatchEvent({ type: "close", target: this });
      },
      closest(sel) {
        if (sel === "[data-sc-ctx]" && this.dataset.scCtx) return this;
        if (sel === "button[data-sc-width]" && this.tagName === "BUTTON" && this.dataset.scWidth) return this;
        if (sel === "#sc-theme-toggle" && this.id === "sc-theme-toggle") return this;
        if (sel === "[data-sc-pick]" && this.dataset.scPick) return this;
        if (sel === "#sc-live-card [data-rid]" && this.dataset.rid) return this;
        return null;
      },
      getBoundingClientRect() { return { top: 0, left: 0, width: 800, height: 600 }; },
      querySelector(sel) { return queryOne(this, sel); },
      querySelectorAll(sel) { return queryAll(this, sel); },
    };
    Object.defineProperty(el, "parentNode", { value: null, configurable: true, enumerable: false, writable: true });
    Object.defineProperty(el, "parentElement", { value: null, configurable: true, enumerable: false, writable: true });
    el.classList = makeClassList(el);
    return el;
  }

  function matchSel(el, sel) {
    if (!el || !sel) return false;
    if (sel.startsWith("#")) return el.id === sel.slice(1);
    if (sel === ".sc-stage") return el.classList?.contains?.("sc-stage");
    if (sel === "span") return el.tagName === "SPAN";
    if (sel === "[data-sc-ctx]") return Boolean(el.dataset?.scCtx);
    if (sel === "[data-sc-width]") return Boolean(el.dataset?.scWidth);
    const attrM = sel.match(/^\[data-sc-ctx="([^"]+)"\]$/);
    if (attrM) return el.dataset?.scCtx === attrM[1];
    const wAttrM = sel.match(/^\[data-sc-width="([^"]+)"\]$/);
    if (wAttrM) return el.dataset?.scWidth === wAttrM[1];
    return false;
  }
  function queryAll(root, sel, out = []) {
    for (const ch of root.children || []) {
      if (matchSel(ch, sel)) out.push(ch);
      queryAll(ch, sel, out);
    }
    return out;
  }
  function queryOne(root, sel) {
    const arr = queryAll(root, sel);
    return arr.length ? arr[0] : null;
  }

  // Build lightweight modal DOM tree
  const modal = makeNode("DIALOG", "share-card-modal");
  const ids = [
    "sc-theme-pill", "sc-theme-toggle", "sc-modal-close", "sc-stage", "sc-multi-box", "sc-multi-hint", "sc-multi-list",
    "sc-opt-eyebrow", "sc-opt-hide-user", "sc-opt-sanitize", "sc-opt-stamp",
    "sc-redact-counter", "sc-redact-reset", "sc-stage-tip-text",
    "sc-live-card", "sc-png-view", "sc-png-notice", "sc-png-img", "sc-png-meta",
    "sc-preview-toggle", "sc-copy-btn", "sc-download-btn",
  ];
  const byId = new Map([["share-card-modal", modal]]);
  for (const id of ids) {
    const tag = id.startsWith("sc-opt-") ? "INPUT" : (id === "sc-png-img" ? "IMG" : ((id.endsWith("-btn") || id === "sc-theme-toggle") ? "BUTTON" : "DIV"));
    const n = makeNode(tag, id);
    if (id === "sc-stage") n.classList.add("sc-stage");
    if (id === "sc-copy-btn") {
      const lbl = makeNode("SPAN", "sc-copy-btn-label");
      lbl.textContent = lang === "en" ? "Copy image" : "复制图片";
      n.appendChild(lbl);
      byId.set("sc-copy-btn-label", lbl);
    }
    modal.appendChild(n);
    byId.set(id, n);
  }
  for (const mode of ["with-q", "reply-only", "multi"]) {
    const b = makeNode("BUTTON", "");
    b.setAttribute("data-sc-ctx", mode);
    modal.appendChild(b);
  }
  for (const wm of ["standard", "wide"]) {
    const b = makeNode("BUTTON", "");
    b.setAttribute("data-sc-width", wm);
    modal.appendChild(b);
  }

  function makeCanvas() {
    const ops = { texts: [], textCalls: [], rects: 0, rectCalls: [], lines: 0, clips: 0, scales: [], fillStyles: [], drawImages: [], paths: [] };
    canvasDrawLogs.push(ops);
    let curPath = null;
    let lastClosedPath = null;
    const ctx2d = {
      font: "",
      fillStyle: "",
      strokeStyle: "",
      lineWidth: 1,
      lineCap: "butt",
      lineJoin: "miter",
      globalAlpha: 1,
      textAlign: "left",
      textBaseline: "alphabetic",
      shadowColor: "",
      shadowBlur: 0,
      shadowOffsetY: 0,
      save() {},
      restore() {},
      translate() {},
      scale(sx, sy) { ops.scales.push([sx, sy]); },
      beginPath() { curPath = { moveTo: null, arcTos: [], fillStyle: "", strokeStyle: "" }; },
      closePath() {
        if (curPath && curPath.arcTos.length) {
          ops.paths.push(curPath);
          lastClosedPath = curPath;
        }
        curPath = null;
      },
      moveTo(x, y) { if (curPath) curPath.moveTo = [x, y]; },
      lineTo() { ops.lines++; },
      arcTo(x1, y1, x2, y2, r) { if (curPath) curPath.arcTos.push({ x1, y1, x2, y2, r }); },
      arc() {},
      clip() { ops.clips++; },
      setLineDash() {},
      fill() {
        ops.fillStyles.push(this.fillStyle);
        if (lastClosedPath && !lastClosedPath.fillStyle) lastClosedPath.fillStyle = this.fillStyle;
      },
      stroke() {
        if (lastClosedPath && !lastClosedPath.strokeStyle) lastClosedPath.strokeStyle = this.strokeStyle;
      },
      drawImage(img, x, y, w, h) {
        ops.drawImages.push({ src: img?.src || "", x, y, w, h });
      },
      fillRect(x, y, w, h) {
        ops.rects++;
        ops.fillStyles.push(this.fillStyle);
        ops.rectCalls.push({ x, y, w, h, fillStyle: this.fillStyle });
      },
      fillText(str, x, y) {
        ops.texts.push(String(str));
        ops.textCalls.push({ text: String(str), x, y, align: this.textAlign, font: this.font });
      },
      measureText(str) {
        let w = 0;
        for (const ch of String(str || "")) w += /[\u2e80-\uffff]/.test(ch) ? 13 : 7.2;
        return { width: w };
      },
    };
    const cv = {
      width: 0,
      height: 0,
      _ops: ops,
      getContext(kind) { return kind === "2d" ? ctx2d : null; },
      toDataURL(mime) {
        if (mockImageMode === "taint" && cv.width === 2 && cv.height === 2) {
          throw new Error("SecurityError: tainted canvas");
        }
        return "data:" + (mime || "image/png") + ";base64,AA==";
      },
      toBlob(cb, mime) {
        const blob = { size: 48 * 1024, type: mime || "image/png" };
        if (pendingBlobAsync) {
          blobCallbacks.push(() => cb(blob));
        } else {
          Promise.resolve().then(() => cb(blob));
        }
      },
    };
    return cv;
  }

  class MockImage {
    constructor() {
      this.naturalWidth = 0;
      this.naturalHeight = 0;
      this.width = 0;
      this.height = 0;
      this.onload = null;
      this.onerror = null;
      this._src = "";
    }
    get src() { return this._src; }
    set src(val) {
      this._src = String(val || "");
      imageLoads.push(this._src);
      Promise.resolve().then(() => {
        if (mockImageMode === "error") {
          if (typeof this.onerror === "function") this.onerror(new Error("decode error"));
          return;
        }
        this.naturalWidth = 480;
        this.naturalHeight = 240;
        this.width = 480;
        this.height = 240;
        if (typeof this.onload === "function") this.onload();
      });
    }
  }

  const docEl = {
    lang: lang === "en" ? "en" : "zh-CN",
    dataset: { theme, coat, font: "sans" },
    setAttribute(k, v) { if (k === "lang") this.lang = String(v); },
    getAttribute(k) { return k === "lang" ? this.lang : null; },
  };
  const body = makeNode("BODY", "");
  body.appendChild(modal);

  class FakeClipboardItem {
    constructor(data) {
      this.types = Object.keys(data);
      this.data = data;
    }
  }

  const clipboardObj = clipboardMode === "unsupported" ? undefined : {
    write(items) {
      clipboardCalls.push({
        syncBeforeBlobResolve: blobCallbacks.length > 0,
        hasPngType: Array.isArray(items) && items.length === 1 && items[0].types.includes("image/png"),
        hasPromiseValue: Boolean(items?.[0]?.data?.["image/png"] && typeof items[0].data["image/png"].then === "function"),
      });
      if (clipboardMode === "throw") throw new Error("SecurityError");
      if (clipboardMode === "reject") return Promise.reject(new Error("NotAllowedError"));
      return Promise.resolve();
    },
  };

  const ctx = {
    Math, Number, String, Boolean, Object, Array, Set, Map, Uint8Array, Promise, Date, RegExp, Error,
    TextEncoder, encodeURIComponent, decodeURIComponent,
    Image: mockImageMode === "none" ? undefined : MockImage,
    setTimeout: (fn, ms) => {
      const id = timerSeq++;
      timers.set(id, { fn, ms: Number(ms || 0) });
      return id;
    },
    clearTimeout: (id) => { timers.delete(id); },
    isSecureContext: secureContext,
    location: locationObj,
    ClipboardItem: clipboardMode === "unsupported" ? undefined : FakeClipboardItem,
    navigator: {
      language: lang === "en" ? "en-US" : "zh-CN",
      languages: [lang === "en" ? "en-US" : "zh-CN"],
      userAgent: iosStandalone ? "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)" : "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)",
      platform: iosStandalone ? "iPhone" : "MacIntel",
      maxTouchPoints: iosStandalone ? 5 : 0,
      standalone: iosStandalone,
      clipboard: clipboardObj,
    },
    URL: {
      createObjectURL() { return "blob:share-" + (urlSeq++); },
      revokeObjectURL(u) { revokedUrls.push(u); },
    },
    matchMedia: (q) => ({
      matches: q.includes("prefers-color-scheme: dark")
        ? (docEl.dataset.theme === "dark")
        : (q.includes("display-mode: standalone") ? iosStandalone : false),
      addEventListener() {},
    }),
    localStorage: {
      getItem: (k) => (k === "calico.lang" ? JSON.stringify(lang) : null),
      setItem() {},
    },
    addEventListener(type, fn) {
      if (!docElListeners.has(type)) docElListeners.set(type, []);
      docElListeners.get(type).push(fn);
    },
    dispatchEvent(ev) {
      for (const fn of docElListeners.get(ev.type) || []) fn(ev);
    },
    document: {
      documentElement: docEl,
      body,
      querySelector(sel) {
        if (sel === "#share-card-modal") return modal;
        return queryOne(body, sel);
      },
      querySelectorAll(sel) { return queryAll(body, sel); },
      createElement(tag) {
        if (String(tag).toLowerCase() === "canvas") return makeCanvas();
        return makeNode(tag);
      },
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInNewContext(shareSrc, ctx, { filename: "web/share-card.js" });

  return {
    ctx,
    api: ctx.window.__calicoShareCard,
    i18n: ctx.window.CalicoI18n,
    modal,
    byId,
    docEl,
    toasts,
    downloads,
    revokedUrls,
    clipboardCalls,
    canvasDrawLogs,
    imageLoads,
    setPendingBlobAsync(v) { pendingBlobAsync = v; },
    flushBlobCallbacks() {
      const list = blobCallbacks.slice();
      blobCallbacks = [];
      for (const fn of list) fn();
    },
    flushTimers() {
      const entries = [...timers.entries()];
      timers.clear();
      for (const [, t] of entries) t.fn();
    },
    pendingTimerCount() { return timers.size; },
  };
}

// ─── 3. ISO/IEC 18004 QR Code independent round-trip decoder verification ───
{
  const env = createShareEnv();
  const { buildQrMatrix, qrToSvg, REPO_URL } = env.api._test;
  const mat = buildQrMatrix(REPO_URL);
  const N = mat.length;
  assert.equal(N, 29, "https://github.com/bibibox/calico encodes as QR Version 3-L (29x29)");

  // Verify 3 finder patterns (7x7 outer ring, 5x5 white ring, 3x3 dark core)
  for (const [r0, c0] of [[0, 0], [0, N - 7], [N - 7, 0]]) {
    for (let r = 0; r < 7; r++) {
      for (let c = 0; c < 7; c++) {
        const want = (r === 0 || r === 6 || c === 0 || c === 6 || (r >= 2 && r <= 4 && c >= 2 && c <= 4)) ? 1 : 0;
        assert.equal(mat[r0 + r][c0 + c], want, "finder module mismatch at (" + (r0 + r) + "," + (c0 + c) + ")");
      }
    }
  }
  // Verify Version 3 alignment pattern at (22, 22)
  for (let dr = -2; dr <= 2; dr++) {
    for (let dc = -2; dc <= 2; dc++) {
      const want = Math.max(Math.abs(dr), Math.abs(dc)) === 1 ? 0 : 1;
      assert.equal(mat[22 + dr][22 + dc], want, "alignment module mismatch");
    }
  }
  // Verify timing patterns & dark module (4*3+9, 8) = (21, 8)
  for (let i = 8; i < N - 8; i++) {
    assert.equal(mat[6][i], i % 2 === 0 ? 1 : 0, "horizontal timing pattern");
    assert.equal(mat[i][6], i % 2 === 0 ? 1 : 0, "vertical timing pattern");
  }
  assert.equal(mat[21][8], 1, "dark module must be 1");

  // Read both copies of 15-bit format info and verify BCH(15,5) syndrome === 0
  const c1Bits = [
    mat[8][0], mat[8][1], mat[8][2], mat[8][3], mat[8][4], mat[8][5],
    mat[8][7], mat[8][8], mat[7][8],
    mat[5][8], mat[4][8], mat[3][8], mat[2][8], mat[1][8], mat[0][8],
  ];
  const c2Bits = [
    mat[N - 1][8], mat[N - 2][8], mat[N - 3][8], mat[N - 4][8], mat[N - 5][8], mat[N - 6][8], mat[N - 7][8],
    mat[8][N - 8], mat[8][N - 7], mat[8][N - 6], mat[8][N - 5], mat[8][N - 4], mat[8][N - 3], mat[8][N - 2], mat[8][N - 1],
  ];
  let fmt1 = 0, fmt2 = 0;
  for (let i = 0; i < 15; i++) { fmt1 = (fmt1 << 1) | c1Bits[i]; fmt2 = (fmt2 << 1) | c2Bits[i]; }
  assert.equal(fmt1, fmt2, "format info copy 1 and copy 2 must match");
  const unmaskedFmt = fmt1 ^ 0x5412;
  let bch = unmaskedFmt;
  for (let b = 14; b >= 10; b--) if ((bch >> b) & 1) bch ^= (0x537 << (b - 10));
  assert.equal(bch, 0, "format info BCH(15,5) syndrome must be 0");
  const ecLevel = (unmaskedFmt >> 13) & 3;
  const maskId = (unmaskedFmt >> 10) & 7;
  assert.equal(ecLevel, 1, "EC level must be L (01)");

  // Reconstruct reserved mask, unmask data+EC stream, check RS syndromes, and decode UTF-8 payload!
  const isRes = (r, c) => {
    if (r <= 8 && c <= 8) return true;
    if (r <= 8 && c >= N - 8) return true;
    if (r >= N - 8 && c <= 8) return true;
    if (r === 6 || c === 6) return true;
    if (r >= 20 && r <= 24 && c >= 20 && c <= 24) return true;
    return false;
  };
  const maskPred = (m, r, c) => [
    (r + c) % 2 === 0,
    r % 2 === 0,
    c % 3 === 0,
    (r + c) % 3 === 0,
    (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0,
    ((r * c) % 2) + ((r * c) % 3) === 0,
    (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
    (((r + c) % 2) + ((r * c) % 3)) % 2 === 0,
  ][m];

  const streamBits = [];
  let dir = -1;
  for (let col = N - 1; col > 0; col -= 2) {
    if (col === 6) col--;
    for (let step = 0; step < N; step++) {
      const r = dir === -1 ? (N - 1 - step) : step;
      for (let d = 0; d < 2; d++) {
        const c = col - d;
        if (isRes(r, c)) continue;
        const bit = mat[r][c] ^ (maskPred(maskId, r, c) ? 1 : 0);
        streamBits.push(bit);
      }
    }
    dir = -dir;
  }
  const cw = [];
  for (let i = 0; i + 8 <= streamBits.length && cw.length < 70; i += 8) {
    let b = 0;
    for (let k = 0; k < 8; k++) b = (b << 1) | streamBits[i + k];
    cw.push(b);
  }
  assert.equal(cw.length, 70, "Version 3-L has 70 total codewords (55 data + 15 EC)");

  // Verify all 15 Reed-Solomon syndromes === 0 over GF(256)
  const exp = new Uint8Array(512), log = new Uint8Array(256);
  for (let i = 0, x = 1; i < 255; i++) { exp[i] = x; log[x] = i; x <<= 1; if (x & 0x100) x ^= 0x11d; }
  for (let i = 255; i < 512; i++) exp[i] = exp[i - 255];
  const mul = (a, b) => (a === 0 || b === 0 ? 0 : exp[log[a] + log[b]]);
  for (let root = 0; root < 15; root++) {
    let syn = 0;
    for (let i = 0; i < cw.length; i++) syn = mul(syn, exp[root]) ^ cw[i];
    assert.equal(syn, 0, "RS syndrome at alpha^" + root + " must be 0");
  }

  // Decode Byte mode payload back to string
  const mode = (cw[0] >> 4) & 0xf;
  const byteLen = ((cw[0] & 0xf) << 4) | ((cw[1] >> 4) & 0xf);
  assert.equal(mode, 4, "Byte mode indicator (0100)");
  assert.equal(byteLen, REPO_URL.length, "decoded payload length matches REPO_URL");
  const decodedBytes = [];
  for (let i = 0; i < byteLen; i++) {
    decodedBytes.push(((cw[1 + i] & 0xf) << 4) | ((cw[2 + i] >> 4) & 0xf));
  }
  assert.equal(Buffer.from(decodedBytes).toString("utf8"), REPO_URL, "QR code decodes identically back to REPO_URL");
  const svgStr = qrToSvg(REPO_URL);
  assert.equal(svgStr.includes('viewBox="0 0 33 33"'), true, "qrToSvg includes 2-module quiet zone");
  assert.equal(svgStr.includes('width="66" height="66"'), true, "qrToSvg declares integer 2x module pixel size (66x66 for 33x33)");
  assert.equal(svgStr.includes('shape-rendering="crispEdges"'), true, "qrToSvg sets crispEdges");
  assert.equal(svgStr.includes('stroke="none"') && svgStr.includes('stroke-width="0"'), true, "qrToSvg disables inherited SVG stroke");
  assert.equal(svgStr.includes('class="sc-qr-bg" x="0" y="0" width="33" height="33"'), true, "qrToSvg includes explicit full quiet-zone background rect");

  // Reconstruct 29x29 QR matrix directly from qrToSvg <path d="..."> runs to prove zero distortion
  const pathM = svgStr.match(/<path class="sc-qr-fg" d="([^"]+)"/);
  assert.equal(Boolean(pathM), true, "qrToSvg emits merged crisp <path class=\"sc-qr-fg\">");
  const svgMat = Array.from({ length: N }, () => new Uint8Array(N));
  const segRe = /M(\d+),(\d+)h(\d+)v1h-\d+z/g;
  let segM;
  while ((segM = segRe.exec(pathM[1])) !== null) {
    const x = Number(segM[1]) - 2;
    const y = Number(segM[2]) - 2;
    const run = Number(segM[3]);
    assert.equal(x >= 0 && y >= 0 && x + run <= N && y < N, true, "SVG QR run stays inside 29x29 module bounds");
    for (let k = 0; k < run; k++) svgMat[y][x + k] = 1;
  }
  for (let r = 0; r < N; r++) {
    for (let c = 0; c < N; c++) {
      assert.equal(svgMat[r][c], mat[r][c], "SVG QR module mismatch at (" + r + "," + c + ")");
    }
  }

  // Verify CSS defeats global svg { fill:none; stroke:currentColor; stroke-width:1.6 } and reserves colophon QR spacing
  const qrSvgCssStart = shareCss.indexOf(".sc-qr-box svg");
  assert.equal(qrSvgCssStart >= 0, true, "share-card.css styles .sc-qr-box svg");
  const qrSvgCssBlock = shareCss.slice(qrSvgCssStart, qrSvgCssStart + 520);
  assert.equal(qrSvgCssBlock.includes("fill: currentColor;"), true, ".sc-qr-box svg restores fill: currentColor");
  assert.equal(qrSvgCssBlock.includes("stroke: none;"), true, ".sc-qr-box svg zeroes global SVG stroke");
  assert.equal(qrSvgCssBlock.includes("stroke-width: 0;"), true, ".sc-qr-box svg zeroes global SVG stroke-width");
  assert.equal(qrSvgCssBlock.includes("shape-rendering: crispEdges;"), true, ".sc-qr-box svg sets crispEdges");
  assert.equal(qrSvgCssBlock.includes("image-rendering: pixelated;"), true, ".sc-qr-box svg sets pixelated rendering");
  const qrBoxCssStart = shareCss.indexOf(".sc-qr-box {");
  const qrBoxCssBlock = shareCss.slice(qrBoxCssStart, shareCss.indexOf("}", qrBoxCssStart) + 1);
  assert.equal(qrBoxCssBlock.includes("flex-shrink: 0;"), true, ".sc-qr-box enforces flex-shrink: 0");
  assert.equal(qrBoxCssBlock.includes("width: 48px;") && qrBoxCssBlock.includes("height: 48px;") && qrBoxCssBlock.includes("border-radius: 6px;"), true, ".sc-qr-box reserves 48px micro-rounded (6px) scannable QR frame");
  const colRightStart = shareCss.indexOf(".sc-colophon-right {");
  const colRightBlock = shareCss.slice(colRightStart, shareCss.indexOf("}", colRightStart) + 1);
  assert.equal(colRightBlock.includes("flex-shrink: 0;") && /gap:\s*1[2-9]px;/.test(colRightBlock), true, ".sc-colophon-right sets flex-shrink: 0 and >=12px gap to prevent QR/URL overlap");
}

// ─── 4. Rich Markdown AST, Context Modes (with-q / reply-only / multi), Redaction & Auto-Sanitize ───
{
  const env = createShareEnv({ lang: "zh", theme: "light", coat: "shiba" });
  const { parseMessageBlocks, resolveContextBundle, buildRenderModel, buildDomCardHtml, renderShareCanvas } = env.api._test;

  const BT = "\x60";
  const FENCE = BT + BT + BT;
  const sampleReplyText = [
    "## 排查结论",
    "已完成采样定位：根因在 " + BT + "src/orders/repo.go:142" + BT + "，访问 " + BT + "10.0.0.42:8080" + BT + " 使用密钥 " + BT + "sk-testsecret1234567890" + BT + "。",
    "",
    FENCE + "metrics",
    "P99 耗时 | 42 ms | +99% 提速",
    "扫描行数 | 240 | -98% 降低",
    FENCE,
    "",
    FENCE + "steps",
    "[x] 定位退化 | 捕获全表扫描",
    "[~] 在线建索 | CONCURRENTLY 执行中",
    "[!] 告警复查 | 已消除",
    "[ ] 清理旧索引",
    FENCE,
    "",
    FENCE + "sql",
    "CREATE INDEX CONCURRENTLY idx_orders ON public.orders (tenant_id);",
    "SET API_TOKEN=xyz987654321;",
    FENCE,
    "",
    "| 指标 | 变更前 | 变更后 |",
    "| --- | --- | --- |",
    "| P99 | 4820ms | 42ms |",
    "",
    "> 建议观察 24 小时后清理旧索引，联系人 alex@example.com。",
    "",
    "- 保持主库零锁表",
    "- 回滚分支 " + BT + "feat/secret-branch" + BT + " 已验证",
  ].join("\n");

  const entries = [
    { id: "e1", role: "user", at: "2026-12-07T06:26:00.000Z", text: "Attached files:\n- /Users/alex/private/secret.env\n\n帮忙查下 " + BT + "src/orders/repo.go:142" + BT + " 慢 SQL 根因" },
    { id: "e2", role: "calico", at: "2026-12-07T06:27:00.000Z", re: { entry: "e1" }, text: sampleReplyText },
    { id: "e3", role: "user", at: "2026-12-07T06:28:00.000Z", re: { entry: "e2" }, text: "写入 TPS 会不会明显下降？" },
    { id: "e4", role: "calico", at: "2026-12-07T06:29:00.000Z", re: { entry: "e3" }, text: "写入开销增加不到 2.4%，无需额外限流。" },
  ];

  // Parse blocks check
  const blocks = parseMessageBlocks(entries[1], "me2");
  const types = blocks.map((b) => b.type);
  assert.equal(types.includes("heading"), true, "parses heading");
  assert.equal(types.includes("paragraph"), true, "parses paragraph");
  assert.equal(types.includes("metrics"), true, "parses Calico metrics block");
  assert.equal(types.includes("steps"), true, "parses Calico steps block");
  assert.equal(types.includes("code"), true, "parses fenced code block");
  assert.equal(types.includes("table"), true, "parses GFM pipe table");
  assert.equal(types.includes("quote"), true, "parses blockquote");
  assert.equal(types.includes("list"), true, "parses bullet list");

  const userBlocks = parseMessageBlocks(entries[0], "me1");
  assert.equal(userBlocks.some((b) => b.type === "attach" && b.count === 1), true, "strips attachment header into clean attach chip");

  // Context resolution checks
  const bundle = resolveContextBundle({
    target: entries[1],
    entries,
    thread: { title: "排查订单慢查询", list: entries },
    assistantName: "Calico",
  });
  assert.equal(bundle.withQIds.join(","), "e1,e2", "with-q pairs preceding question with reply");
  assert.equal(bundle.replyOnlyIds.join(","), "e2", "reply-only isolates clicked reply");
  assert.equal(bundle.defaultMultiIds.join(","), "e1,e2,e3,e4", "multi defaults to full 4-msg conversation");

  // Clicking share on user message pairs its reply in with-q
  const userBundle = resolveContextBundle({ target: entries[0], entries, thread: { list: entries } });
  assert.equal(userBundle.withQIds.join(","), "e1,e2", "user message with-q pairs following Calico reply");

  // TRUE PIXEL REDACTION + AUTO-SANITIZATION verification on Canvas 2D
  const headingBlock = blocks.find((b) => b.type === "heading");
  const codeBlock = blocks.find((b) => b.type === "code");
  const redactedSet = new Set(["topic", headingBlock.rid, codeBlock.lines[0].rid]);

  const model = buildRenderModel(bundle, {
    contextMode: "multi",
    multiSelectedIds: new Set(["e1", "e2", "e3", "e4"]),
    showEyebrow: true,
    hideUser: false,
    sanitize: true,
    showStamp: true,
    redactedIds: redactedSet,
  });

  const domHtml = buildDomCardHtml(model);
  assert.equal(domHtml.includes("Calico · 你的个人 Super Agent"), true, "DOM colophon renders ZH Super Agent title");
  assert.equal(domHtml.includes("开源 · 本地优先"), true, "DOM colophon renders ZH subtitle");
  assert.equal(domHtml.includes("is-redacted"), true, "DOM marks redacted blocks");

  env.canvasDrawLogs.length = 0;
  const rendered = renderShareCanvas(model);
  assert.equal(rendered.scale, 3, "normal card renders at 3x HD");
  assert.equal(rendered.width === 760 * 3 && rendered.height > 1200, true, "3x HD canvas dimensions are 2280px wide");

  const paintLog = env.canvasDrawLogs[env.canvasDrawLogs.length - 1];
  const allCanvasText = paintLog.texts.join("\n");

  // Redacted blocks MUST NEVER appear in Canvas fillText calls!
  assert.equal(allCanvasText.includes("排查订单慢查询"), false, "redacted topic never drawn to canvas");
  assert.equal(allCanvasText.includes("排查结论"), false, "redacted heading never drawn to canvas");
  assert.equal(allCanvasText.includes("CREATE INDEX CONCURRENTLY"), false, "redacted code line never drawn to canvas");
  assert.equal(allCanvasText.includes("REDACTED · 已隐私打码"), true, "redacted blocks render explicit REDACTED stamp");
  assert.equal(paintLog.clips >= 3, true, "redacted blocks clip diagonal hatch strokes");

  // Auto-sanitized secrets MUST NEVER appear in DOM OR Canvas fillText!
  for (const secret of [
    "sk-testsecret1234567890",
    "10.0.0.42:8080",
    "alex@example.com",
    "src/orders/repo.go:142",
    "public.orders",
    "feat/secret-branch",
    "API_TOKEN=xyz987654321",
    "/Users/alex/private/secret.env",
  ]) {
    assert.equal(domHtml.includes(secret), false, "auto-sanitize masks " + secret + " in DOM");
    assert.equal(allCanvasText.includes(secret), false, "auto-sanitize masks " + secret + " on Canvas 2D");
  }

  // Brand colophon text rendered on Canvas 2D & QR integer-pixel alignment + anti-overlap clearance
  assert.equal(allCanvasText.includes("Calico · 你的个人 Super Agent"), true, "Canvas renders ZH brand title");
  assert.equal(allCanvasText.includes("开源 · 本地优先"), true, "Canvas renders ZH brand subtitle");
  assert.equal(allCanvasText.includes("github.com/bibibox/calico"), true, "Canvas renders public release URL");
  {
    const { buildQrMatrix, REPO_URL, REPO_DISPLAY, resolvePalette } = env.api._test;
    const shibaPal = resolvePalette();
    const expectedQr = buildQrMatrix(REPO_URL);
    const N = expectedQr.length;
    const scale = rendered.scale;
    const qrFillColor = shibaPal.qrFg;
    const urlCall = paintLog.textCalls.find((t) => t.text === REPO_DISPLAY && t.align === "right");
    assert.equal(Boolean(urlCall), true, "Canvas draws right-aligned repo URL");
    const qrRects = paintLog.rectCalls.filter((rc) => rc.fillStyle === qrFillColor && rc.x > urlCall.x && rc.h <= 2 && rc.w >= 1);
    assert.equal(qrRects.length > 50, true, "Canvas draws crisp QR foreground runs to the right of repo URL");
    const minQrX = Math.min(...qrRects.map((rc) => rc.x));
    const minQrY = Math.min(...qrRects.map((rc) => rc.y));
    const modH = qrRects[0].h;
    // Left edge of 52px QR frame is ~4.25px left of minQrX (quiet zone + 1px border); URL right edge must stay >=12px clear of frame
    const qrFrameLeft = minQrX - 4.5;
    assert.equal(qrFrameLeft - urlCall.x >= 12, true, "Canvas repo URL leaves >=12px clearance before QR frame (actual: " + (qrFrameLeft - urlCall.x) + "px)");
    const canvasQrMat = Array.from({ length: N }, () => new Uint8Array(N));
    for (const rc of qrRects) {
      assert.equal(Math.abs(rc.x * scale - Math.round(rc.x * scale)) < 1e-6, true, "Canvas QR x snaps to exact integer device pixel");
      assert.equal(Math.abs(rc.y * scale - Math.round(rc.y * scale)) < 1e-6, true, "Canvas QR y snaps to exact integer device pixel");
      assert.equal(Math.abs(rc.w * scale - Math.round(rc.w * scale)) < 1e-6, true, "Canvas QR width snaps to exact integer device pixel");
      assert.equal(Math.abs(rc.h * scale - Math.round(rc.h * scale)) < 1e-6, true, "Canvas QR height snaps to exact integer device pixel");
      assert.equal(Math.abs(rc.h - modH) < 1e-6, true, "Canvas QR module height is uniform across all runs");
      const r = Math.round((rc.y - minQrY) / modH);
      const c0 = Math.round((rc.x - minQrX) / modH);
      const run = Math.round(rc.w / modH);
      for (let k = 0; k < run; k++) canvasQrMat[r][c0 + k] = 1;
    }
    for (let r = 0; r < N; r++) {
      for (let c = 0; c < N; c++) {
        assert.equal(canvasQrMat[r][c], expectedQr[r][c], "Canvas 2x PNG QR module mismatch at (" + r + "," + c + ")");
      }
    }
  }

  // Bold wrapping inline code (**code**) must never emit raw backticks in DOM or Canvas
  {
    const { tokenizeInline } = env.api._test;
    const boldCodeRaw = "修复 **" + BT + "share-card.js" + BT + "**、**前缀 " + BT + "reply_to" + BT + " 与 " + BT + "with-q" + BT + "** 以及 **" + BT + "a*b" + BT + "** 渲染";
    const toks = tokenizeInline(boldCodeRaw, false);
    assert.equal(toks.some((t) => t.kind === "code" && t.text === "share-card.js" && t.bold === true), true, "bold-wrapped code parses as bold inline code token");
    assert.equal(toks.some((t) => t.kind === "code" && t.text === "reply_to" && t.bold === true), true, "bold span wrapping inline code splits out reply_to as bold code");
    assert.equal(toks.some((t) => t.kind === "code" && t.text === "with-q" && t.bold === true), true, "bold span wrapping multiple inline codes parses every code span");
    assert.equal(toks.some((t) => t.kind === "code" && t.text === "a*b" && t.bold === true), true, "bold-wrapped a*b with asterisk inside backticks parses cleanly");
    assert.equal(toks.every((t) => !t.text.includes(BT)), true, "tokenizeInline leaves zero raw backticks inside bold code tokens");

    const sensBoldCode = tokenizeInline("接口 **" + BT + "GET /admin/users" + BT + "** 已受控", true);
    assert.equal(sensBoldCode.some((t) => t.kind === "masked"), true, "auto-sanitize still masks sensitive inline code inside bold");
    assert.equal(sensBoldCode.every((t) => !t.text.includes("/admin/users") && !t.text.includes(BT)), true, "sensitive bold inline code never leaks raw path or backticks");

    const bcEntry = { id: "bc1", role: "calico", at: "2026-12-07T06:30:00.000Z", text: boldCodeRaw };
    const bcBundle = resolveContextBundle({ target: bcEntry, entries: [bcEntry] });
    const bcModel = buildRenderModel(bcBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
    });
    const bcDom = buildDomCardHtml(bcModel);
    assert.equal(bcDom.includes('<strong><code class="sc-inline-code">share-card.js</code></strong>'), true, "DOM renders bold inline code as <strong><code class=\"sc-inline-code\">");
    assert.equal(bcDom.includes(BT), false, "DOM card contains zero raw backticks for bold inline code");
    env.canvasDrawLogs.length = 0;
    renderShareCanvas(bcModel);
    const bcCanvasTexts = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
    assert.equal(bcCanvasTexts.includes("share-card.js") && bcCanvasTexts.includes("reply_to") && bcCanvasTexts.includes("a*b"), true, "Canvas draws bold inline code labels");
    assert.equal(bcCanvasTexts.includes(BT), false, "Canvas 2D draw calls contain zero raw backticks for bold inline code");

    // Real-world nested inline Markdown + rich blocks audit: bold-wrapped inline code, links/italic/strike inside bold,
    // GFM callouts (> [!WARNING]), table headers with markdown/secrets, steps with bold + code, metrics, task lists, h5
    const richAuditText = [
      "##### 详细档位与规则",
      "- **" + BT + "0.98" + BT + " 档**：留存 **4,071 万本**（详见 **[文档](https://example.com/guide_(v2))** 与 **保留 *关键* 字段**、***强提示***、~~旧版 " + BT + "v1" + BT + "~~、<kbd>⌘K</kbd>）",
      "- [x] 已验证 [share-card.js](web/share-card.js) 与 ![预览图](docs/preview.png)",
      "- [ ] 待清理历史草稿",
      "",
      "> [!WARNING] 切换阈值前请先核对",
      "> 仅打标记，不物理删 **" + BT + "0.98" + BT + " 档** 记录。",
      "",
      FENCE + "metrics",
      "**留存量** | " + BT + "4,071 万" + BT + " | +12%",
      "告警节点 | " + BT + "10.0.0.42:8080" + BT + " | -2",
      FENCE,
      "",
      FENCE + "steps",
      "[x] **定位退化** | 核查 " + BT + "share-card.js" + BT,
      "[~] 更新 " + BT + "tokenizeInline" + BT + " | 支持嵌套语法",
      FENCE,
      "",
      "| **档位** | " + BT + "留存数" + BT + " | 路径 |",
      "| --- | --- | --- |",
      "| **" + BT + "0.98" + BT + " 档** | 4,071 万 | " + BT + "src/orders/repo.go:142" + BT + " |",
    ].join("\n");
    const richEntry = { id: "rich-audit-1", role: "calico", at: "2026-12-08T08:47:00.000Z", text: richAuditText };
    const richBlocks = parseMessageBlocks(richEntry, "mra");
    assert.equal(richBlocks.some((b) => b.type === "heading" && b.level === 4 && b.text === "详细档位与规则"), true, "parses h5 heading cleanly without leaking #####");
    assert.equal(richBlocks.some((b) => b.type === "callout" && b.kind === "WARNING" && b.extra === "切换阈值前请先核对"), true, "parses GFM > [!WARNING] callout block");
    const taskListBlk = richBlocks.find((b) => b.type === "list");
    assert.equal(taskListBlk.items.some((it) => it.marker === "☑") && taskListBlk.items.some((it) => it.marker === "☐"), true, "parses GFM task list markers cleanly");

    const richBundle = resolveContextBundle({ target: richEntry, entries: [richEntry] });
    const richModel = buildRenderModel(richBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: true, showStamp: false, redactedIds: new Set(),
    });
    const richDom = buildDomCardHtml(richModel);
    assert.equal(richDom.includes('<strong><code class="sc-inline-code">0.98</code></strong><strong> 档</strong>'), true, "DOM renders bold-wrapped 0.98 code cleanly without raw backticks");
    assert.equal(richDom.includes("sc-callout is-warning"), true, "DOM renders styled GFM callout block");
    assert.equal(richDom.includes("[!WARNING]"), false, "DOM never leaks raw [!WARNING] callout marker");
    assert.equal(richDom.includes("sc-link"), true, "DOM styles markdown links cleanly");
    assert.equal(richDom.includes("<del>"), true, "DOM renders strikethrough cleanly");
    assert.equal(richDom.includes("10.0.0.42:8080"), false, "DOM metrics auto-sanitize masks IP");
    assert.equal(richDom.includes(BT), false, "DOM rich card emits zero raw backticks");
    assert.equal(richDom.includes("**"), false, "DOM rich card emits zero raw ** markers");

    env.canvasDrawLogs.length = 0;
    renderShareCanvas(richModel);
    const richCanvasText = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
    assert.equal(richCanvasText.includes("0.98") && richCanvasText.includes(" 档"), true, "Canvas draws bold-wrapped 0.98 code cleanly");
    assert.equal(richCanvasText.includes("注意 · 切换阈值前请先核对"), true, "Canvas draws localized callout header");
    assert.equal(richCanvasText.includes("定位退化"), true, "Canvas draws bold steps title without **** artifact");
    assert.equal(richCanvasText.includes("档位") && richCanvasText.includes("留存数"), true, "Canvas table headers strip markdown cleanly");
    assert.equal(richCanvasText.includes("⌘K"), true, "Canvas renders <kbd> pill text");
    assert.equal(richCanvasText.includes("[!WARNING]"), false, "Canvas never draws raw [!WARNING]");
    assert.equal(richCanvasText.includes("10.0.0.42:8080") || richCanvasText.includes("src/orders/repo.go:142"), false, "Canvas metrics & table auto-sanitize masks sensitive tokens");
    assert.equal(richCanvasText.includes(BT), false, "Canvas rich card draws zero raw backticks");
    assert.equal(richCanvasText.includes("**"), false, "Canvas rich card draws zero raw ** markers");
  }

  // Toggle showStamp = false removes footer completely
  const noStampModel = buildRenderModel(bundle, {
    contextMode: "reply-only",
    showEyebrow: false,
    hideUser: true,
    sanitize: false,
    showStamp: false,
    redactedIds: new Set(),
  });
  env.canvasDrawLogs.length = 0;
  renderShareCanvas(noStampModel);
  const noStampText = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
  assert.equal(noStampText.includes("github.com/bibibox/calico"), false, "showStamp=false omits brand colophon on Canvas");
}

// ─── 5. All 6 Official Coats × Light / Dark (12 Themes) + English Brand Footer + Safari Max Area Clamp ───
{
  const env = createShareEnv({ lang: "en", theme: "dark", coat: "husky" });
  const { PALETTE_PRESETS, resolvePalette, resolveContextBundle, buildRenderModel, renderShareCanvas } = env.api._test;
  const coats = ["border-calico", "shiba", "husky", "russian-blue", "ragdoll", "black-cat"];
  const seenCardBgs = new Set();

  for (const coat of coats) {
    for (const theme of ["light", "dark"]) {
      env.docEl.dataset.coat = coat;
      env.docEl.dataset.theme = theme;
      const pal = resolvePalette();
      assert.equal(pal.coat, coat, "resolvePalette tracks coat " + coat);
      assert.equal(pal.theme, theme, "resolvePalette tracks theme " + theme);
      assert.equal(pal.cardBg, PALETTE_PRESETS[coat][theme].cardBg, "cardBg matches preset for " + coat + "/" + theme);
      assert.equal(pal.accent, PALETTE_PRESETS[coat][theme].accent, "accent matches preset for " + coat + "/" + theme);
      seenCardBgs.add(pal.cardBg);
    }
  }
  assert.equal(seenCardBgs.size, 12, "all 12 coat x theme presets have distinct calibrated paper surfaces");

  // EN brand footer on Canvas
  const enEntry = { id: "en1", role: "calico", at: "2026-12-07T08:00:00.000Z", text: "All checks passed cleanly." };
  const enBundle = resolveContextBundle({ target: enEntry, entries: [enEntry] });
  const enModel = buildRenderModel(enBundle, {
    contextMode: "reply-only", showEyebrow: true, hideUser: false, sanitize: false, showStamp: true, redactedIds: new Set(),
  });
  env.canvasDrawLogs.length = 0;
  renderShareCanvas(enModel);
  const enPaintLog = env.canvasDrawLogs[env.canvasDrawLogs.length - 1];
  const enCanvasText = enPaintLog.texts.join("\n");
  assert.equal(enCanvasText.includes("Calico · Your Personal Super Agent"), true, "Canvas renders EN brand title");
  assert.equal(enCanvasText.includes("Open-source · Local-first"), true, "Canvas renders EN brand subtitle");
  {
    const enTitleCall = enPaintLog.textCalls.find((t) => t.text === "Calico · Your Personal Super Agent" && t.align === "left");
    const enUrlCall = enPaintLog.textCalls.find((t) => t.text === "github.com/bibibox/calico" && t.align === "right");
    assert.equal(Boolean(enTitleCall && enUrlCall), true, "EN Canvas draws both brand title and repo URL");
    assert.equal(enTitleCall.x < enUrlCall.x, true, "EN brand title stays cleanly to the left of right-aligned repo URL");
  }

  // Safari max-canvas-area clamp safety for very tall multi-message cards
  const hugeEntries = [];
  for (let i = 0; i < 8; i++) {
    hugeEntries.push({
      id: "h" + i,
      role: i % 2 === 0 ? "user" : "calico",
      at: "2026-12-07T08:00:00.000Z",
      text: Array.from({ length: 28 }, (_, k) => "Long line #" + k + " with enough prose content to wrap across multiple lines on the card canvas.").join("\n\n"),
    });
  }
  const hugeBundle = resolveContextBundle({ target: hugeEntries[1], entries: hugeEntries, thread: { list: hugeEntries } });
  const hugeModel = buildRenderModel(hugeBundle, {
    contextMode: "multi",
    multiSelectedIds: new Set(hugeEntries.map((e) => e.id)),
    showEyebrow: true, hideUser: false, sanitize: false, showStamp: true, redactedIds: new Set(),
  });
  const hugeRes = renderShareCanvas(hugeModel);
  assert.equal(hugeRes.width * hugeRes.height <= 16000000, true, "Safari canvas pixel area clamp stays <= 16M px");
  assert.equal(hugeRes.scale < 2, true, "scale smoothly steps down when card is extremely tall");
}

// ─── 6. Safari-Safe Synchronous ClipboardItem & Fallback Preview + Download Flows ───
(async () => {
  // 6a. Default real 2x PNG <img> preview + Safari sync ClipboardItem + ok toast with data-copied button state
  {
    const env = createShareEnv({ lang: "zh", clipboardMode: "ok", secureContext: true });
    const entry = { id: "c1", role: "calico", at: "2026-12-07T09:00:00.000Z", text: "测试剪贴板同步管线" };
    env.api.init({
      getContext: () => ({ target: entry, entries: [entry], assistantName: "Calico" }),
      toast: (msg, tone) => env.toasts.push({ msg, tone }),
    });
    const flushMicrotasks = async () => {
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    };
    assert.equal(env.api.open("c1"), true, "open() returns true and opens modal");
    assert.equal(env.modal.open, true, "modal.open is true");
    assert.equal(env.api._test.state.pngMode, true, "modal opens directly in real 2x PNG <img> preview mode");
    assert.equal(env.byId.get("sc-png-view").hidden, false, "real <img> preview container is visible on open");
    assert.equal(env.byId.get("sc-live-card").hidden, true, "DOM redact card stays hidden by default");
    await flushMicrotasks();
    assert.equal(env.byId.get("sc-png-img").src.startsWith("blob:share-"), true, "default preview <img> receives rendered 3x HD PNG blob URL");
    assert.equal(env.byId.get("sc-png-meta").textContent.includes("3× HD"), true, "PNG metadata displays 3x HD dimensions");
    assert.equal(env.byId.get("sc-png-notice").hidden, true, "no fallback notice is shown before any clipboard failure");

    // Standalone single message disables with-q and multi
    const withQBtn = env.modal.querySelector('[data-sc-ctx="with-q"]');
    const multiBtn = env.modal.querySelector('[data-sc-ctx="multi"]');
    assert.equal(withQBtn.disabled, true, "standalone message disables with-q");
    assert.equal(multiBtn.disabled, true, "standalone message disables multi");

    env.setPendingBlobAsync(true);
    const ok = env.api.copyImage();
    assert.equal(ok, true, "copyImage() returns true on supported clipboard");
    assert.equal(env.clipboardCalls.length, 1, "clipboard.write called once");
    assert.equal(env.clipboardCalls[0].syncBeforeBlobResolve, true, "Safari requirement: clipboard.write invoked synchronously BEFORE toBlob resolves");
    assert.equal(env.clipboardCalls[0].hasPngType && env.clipboardCalls[0].hasPromiseValue, true, "ClipboardItem wraps image/png Promise<Blob>");
    env.flushBlobCallbacks();
    await Promise.resolve();
    await Promise.resolve();
    const copiedToasts = env.toasts.filter((t) => t.msg.includes("已复制"));
    assert.equal(copiedToasts.length, 1, "exactly one success toast displayed after clipboard write resolves");
    assert.equal(copiedToasts[0].msg, "已复制高清 PNG 到剪贴板", "success toast copy");
    assert.equal(copiedToasts[0].tone, "ok", "success toast uses ok tone for auto-dismiss check mark");
    assert.equal(env.byId.get("sc-copy-btn").hasAttribute("data-copied"), true, "copy button marks data-copied feedback state on success");
    assert.equal(env.byId.get("sc-copy-btn").disabled, false, "copy button stays enabled during feedback so focus is preserved and repeat clicks work");
    assert.equal(env.byId.get("sc-copy-btn-label").textContent, "复制图片", "copy button keeps 复制图片 label instead of duplicating the toast text");
    assert.equal(env.pendingTimerCount(), 1, "single auto-reset timer is scheduled for copy feedback");

    // Repeat copy cancels prior timer instead of stacking
    env.setPendingBlobAsync(false);
    assert.equal(env.api.copyImage(), true, "repeat copyImage() succeeds while feedback is visible");
    await Promise.resolve();
    await Promise.resolve();
    assert.equal(env.pendingTimerCount(), 1, "repeat click replaces previous timer without stacking");

    // Auto-reset removes data-copied and the label stays 复制图片
    env.flushTimers();
    assert.equal(env.byId.get("sc-copy-btn").hasAttribute("data-copied"), false, "data-copied clears after feedback timeout");
    assert.equal(env.byId.get("sc-copy-btn-label").textContent, "复制图片", "copy button text remains 复制图片 after reset");
  }

  // 6b. HTTP non-secure context & clipboard rejection/throw degrade cleanly with concise 1-line notice and real <img> preview
  {
    const expectedHttpHint = "当前为 HTTP 链接，浏览器限制写入剪贴板，可右键预览图复制或点下载 PNG";
    const httpEnv = createShareEnv({
      lang: "zh",
      clipboardMode: "unsupported",
      secureContext: false,
      locationObj: { protocol: "http:", hostname: "192.168.1.42" },
    });
    const entry = { id: "c2", role: "calico", at: "2026-12-07T09:00:00.000Z", text: "测试 HTTP 局域网降级提示" };
    httpEnv.api.init({
      getContext: () => ({ target: entry, entries: [entry] }),
      toast: (msg, tone) => httpEnv.toasts.push({ msg, tone }),
    });
    assert.equal(httpEnv.api.open("c2"), true, "opens modal cleanly in HTTP non-secure context");
    assert.equal(httpEnv.api.copyImage(), false, "copyImage returns false cleanly in non-secure HTTP context without throwing");
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(httpEnv.byId.get("sc-png-view").hidden, false, "real <img> PNG preview remains visible on HTTP fallback");
    assert.equal(httpEnv.byId.get("sc-png-img").src.startsWith("blob:share-"), true, "HTTP fallback keeps rendered 2x PNG <img> blob URL");
    assert.equal(httpEnv.byId.get("sc-png-notice").hidden, false, "HTTP fallback displays inline 1-line notice");
    assert.equal(httpEnv.byId.get("sc-png-notice").textContent, expectedHttpHint, "HTTP fallback shows exact concise 1-line hint");
    assert.equal(httpEnv.byId.get("sc-copy-btn").hasAttribute("data-copied"), false, "copy button does not show copied state on HTTP fallback");
    assert.equal(httpEnv.toasts.some((t) => t.tone === "attn" && t.msg === expectedHttpHint), true, "HTTP fallback triggers attn toast with matching 1-line hint");

    // Non-secure HTTP with clipboard object that throws still never crashes
    const httpThrowEnv = createShareEnv({
      lang: "zh",
      clipboardMode: "throw",
      secureContext: false,
      locationObj: { protocol: "http:", hostname: "10.0.0.15" },
    });
    httpThrowEnv.api.init({
      getContext: () => ({ target: entry, entries: [entry] }),
      toast: (msg, tone) => httpThrowEnv.toasts.push({ msg, tone }),
    });
    httpThrowEnv.api.open("c2");
    assert.equal(httpThrowEnv.api.copyImage(), false, "HTTP context skips unsafe clipboard call and degrades cleanly");
    assert.equal(httpThrowEnv.clipboardCalls.length, 0, "non-secure context does not call clipboard.write");
    assert.equal(httpThrowEnv.byId.get("sc-png-notice").textContent, expectedHttpHint, "HTTP throw guard shows exact 1-line hint");

    // Secure context clipboard rejection & sync throw both degrade without crashing
    const rejEnv = createShareEnv({ lang: "zh", clipboardMode: "reject", secureContext: true });
    rejEnv.api.init({
      getContext: () => ({ target: entry, entries: [entry] }),
      toast: (msg, tone) => rejEnv.toasts.push({ msg, tone }),
    });
    rejEnv.api.open("c2");
    rejEnv.api.copyImage();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(rejEnv.byId.get("sc-png-view").hidden, false, "rejected clipboard keeps PNG preview visible");
    assert.equal(rejEnv.byId.get("sc-png-img").src.startsWith("blob:share-"), true, "rejected clipboard PNG <img> gets real blob URL");
    assert.equal(rejEnv.byId.get("sc-png-notice").hidden, false, "rejected clipboard shows fallback notice");
    assert.equal(rejEnv.toasts.some((t) => t.tone === "attn"), true, "rejected clipboard triggers attn toast");

    // Closing modal releases blob URL cleanly
    rejEnv.api.close();
    assert.equal(rejEnv.revokedUrls.length >= 1, true, "closing modal revokes blob ObjectURL");

    const syncThrowEnv = createShareEnv({ lang: "zh", clipboardMode: "throw", secureContext: true });
    syncThrowEnv.api.init({
      getContext: () => ({ target: entry, entries: [entry] }),
      toast: (msg, tone) => syncThrowEnv.toasts.push({ msg, tone }),
    });
    syncThrowEnv.api.open("c2");
    assert.equal(syncThrowEnv.api.copyImage(), false, "synchronous clipboard.write throw is caught without crashing");
    assert.equal(syncThrowEnv.byId.get("sc-png-notice").hidden, false, "sync clipboard throw surfaces inline fallback notice");
  }

  // 6c. Desktop download & iOS standalone preview fallback
  {
    const desk = createShareEnv({ lang: "zh", iosStandalone: false });
    const entry = { id: "d1", role: "calico", at: "2026-12-07T09:00:00.000Z", text: "桌面下载" };
    desk.api.init({
      getContext: () => ({ target: entry, entries: [entry] }),
      toast: (msg, tone) => desk.toasts.push({ msg, tone }),
    });
    desk.api.open("d1");
    desk.api.downloadImage();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(desk.downloads.length, 1, "desktop triggers <a download> click");
    assert.equal(/^calico-share-\d{8}-\d{4}-calico-light\.png$/.test(desk.downloads[0].download), true, "download filename includes timestamp, cat coat slug, and theme");
    for (const [coat, slug] of [["shiba", "ginger"], ["husky", "silver-shaded"], ["ragdoll", "ragdoll"]]) {
      desk.docEl.dataset.coat = coat;
      desk.api.downloadImage();
      await new Promise((r) => setTimeout(r, 10));
      const name = desk.downloads[desk.downloads.length - 1].download;
      assert.equal(new RegExp("^calico-share-\\d{8}-\\d{4}-" + slug + "-light\\.png$").test(name), true, "legacy coat " + coat + " downloads as " + slug + ": " + name);
    }

    const ios = createShareEnv({ lang: "zh", iosStandalone: true });
    ios.api.init({
      getContext: () => ({ target: entry, entries: [entry] }),
      toast: (msg, tone) => ios.toasts.push({ msg, tone }),
    });
    ios.api.open("d1");
    ios.api.downloadImage();
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(ios.byId.get("sc-png-view").hidden, false, "iOS standalone opens long-pressable PNG preview");
    assert.equal(ios.byId.get("sc-png-notice").textContent.includes("长按"), true, "iOS standalone displays long-press save hint");
  }

  // 6d. Real <img> live updates, redact-mode toggle, reset, multi-select guard, and live lang/theme sync
  {
    const env = createShareEnv({ lang: "zh", theme: "light", coat: "border-calico" });
    const entries = [
      { id: "m1", role: "user", at: "2026-12-07T09:00:00.000Z", text: "第一轮提问" },
      { id: "m2", role: "calico", at: "2026-12-07T09:01:00.000Z", re: { entry: "m1" }, text: "第一轮回复正文" },
      { id: "m3", role: "user", at: "2026-12-07T09:02:00.000Z", re: { entry: "m2" }, text: "第二轮追问" },
    ];
    env.api.init({
      getContext: () => ({ target: entries[1], entries, thread: { title: "交互测试", list: entries }, assistantName: "Calico" }),
      toast: (msg, tone) => env.toasts.push({ msg, tone }),
    });
    assert.equal(env.api.open("m2"), true, "opens modal on multi-turn thread");
    assert.equal(env.api._test.state.contextMode, "with-q", "defaults to with-q when paired prompt exists");
    assert.equal(env.byId.get("sc-png-view").hidden, false, "default preview shows real <img> PNG view");
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
    const initialPngSrc = env.byId.get("sc-png-img").src;
    assert.equal(initialPngSrc.startsWith("blob:share-"), true, "initial preview <img> src is a real blob URL");

    // Toggle into click-to-redact mode, click a paragraph block, then click reset, then back to PNG preview
    env.byId.get("sc-preview-toggle").click();
    assert.equal(env.api._test.state.pngMode, false, "clicking redact toggle switches to DOM redact mode");
    assert.equal(env.byId.get("sc-live-card").hidden, false, "DOM live card becomes visible in redact mode");
    assert.equal(env.byId.get("sc-live-card").getAttribute("style").includes(env.api._test.resolvePalette().bodyFont), true, "live card is set in the PNG's font, whose widths its columns take");
    assert.equal(env.byId.get("sc-png-view").hidden, true, "PNG view hides while in redact mode");

    const fakeBlock = { dataset: { rid: "mm2-b0" }, closest(sel) { return sel === "#sc-live-card [data-rid]" ? this : null; } };
    env.modal.dispatchEvent({ type: "click", target: fakeBlock });
    assert.equal(env.api._test.state.redactedIds.has("mm2-b0"), true, "clicking [data-rid] adds block to redactedIds");
    assert.equal(env.byId.get("sc-redact-reset").disabled, false, "reset button enables after redaction");
    assert.equal(env.byId.get("sc-redact-reset").hidden, false, "reset button becomes visible after redaction");
    assert.equal(env.byId.get("sc-live-card").innerHTML.includes("is-redacted"), true, "live card updates with is-redacted class");

    env.byId.get("sc-redact-reset").click();
    assert.equal(env.api._test.state.redactedIds.size, 0, "reset button clears all manual redactions");
    assert.equal(env.byId.get("sc-redact-reset").disabled, true, "reset button disables again when empty");
    assert.equal(env.byId.get("sc-redact-reset").hidden, true, "reset button hides again when empty");

    // Return to real 2x PNG <img> preview
    env.byId.get("sc-preview-toggle").click();
    assert.equal(env.api._test.state.pngMode, true, "clicking preview toggle returns to real <img> PNG mode");
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
    const refreshedPngSrc = env.byId.get("sc-png-img").src;
    assert.equal(refreshedPngSrc.startsWith("blob:share-") && refreshedPngSrc !== initialPngSrc, true, "returning to PNG mode renders a fresh blob URL");
    assert.equal(env.revokedUrls.includes(initialPngSrc), true, "previous PNG preview blob URL is revoked after swap");

    // Switch to multi mode (stays in real <img> preview) and verify cannot uncheck last remaining message
    const multiBtn = env.modal.querySelector('[data-sc-ctx="multi"]');
    multiBtn.click();
    assert.equal(env.api._test.state.contextMode, "multi", "clicking multi switches contextMode");
    assert.equal(env.api._test.state.pngMode, true, "switching context mode keeps real <img> PNG preview active");
    assert.equal(env.byId.get("sc-multi-box").hidden, false, "multi checklist becomes visible");
    assert.equal(env.api._test.state.multiSelectedIds.size, 3, "multi selects all 3 turns by default");

    const mkPick = (id, checked) => ({
      checked,
      dataset: { scPick: id },
      closest(sel) { return sel === "[data-sc-pick]" ? this : null; },
    });
    env.modal.dispatchEvent({ type: "change", target: mkPick("m1", false) });
    env.modal.dispatchEvent({ type: "change", target: mkPick("m3", false) });
    assert.equal(env.api._test.state.multiSelectedIds.size, 1, "unchecking 2 of 3 leaves 1 message selected");
    const lastPick = mkPick("m2", false);
    env.modal.dispatchEvent({ type: "change", target: lastPick });
    assert.equal(env.api._test.state.multiSelectedIds.size, 1, "refuses to uncheck the final remaining message");
    assert.equal(lastPick.checked, true, "restores checkbox to checked when trying to empty selection");

    // Live theme + coat switch & language switch re-render the real 2x PNG <img>
    env.docEl.dataset.coat = "ragdoll";
    env.docEl.dataset.theme = "dark";
    env.ctx.dispatchEvent({ type: "calico:theme" });
    assert.equal(env.byId.get("sc-theme-pill").textContent.includes("布偶") && env.byId.get("sc-theme-pill").textContent.includes("深色"), true, "theme event updates coat/theme badge");

    env.canvasDrawLogs.length = 0;
    env.i18n.setLang("en", { persist: false, notify: false });
    env.api.onLangChange();
    await Promise.resolve();
    assert.equal(env.byId.get("sc-theme-pill").textContent.includes("Ragdoll") && env.byId.get("sc-theme-pill").textContent.includes("Dark"), true, "onLangChange updates badge to English");
    for (const [coat, label] of [["border-calico", "Calico"], ["shiba", "Ginger"], ["husky", "Silver Shaded"]]) {
      env.docEl.dataset.coat = coat;
      env.ctx.dispatchEvent({ type: "calico:theme" });
      assert.equal(env.byId.get("sc-theme-pill").textContent, label + " · Dark", "legacy coat " + coat + " shows cat name in share badge");
    }
    const enLiveCanvasText = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
    assert.equal(enLiveCanvasText.includes("Calico · Your Personal Super Agent"), true, "onLangChange re-renders 2x PNG preview footer in English");
    assert.equal(env.byId.get("sc-copy-btn-label").textContent, "Copy image", "onLangChange updates copy button label to English");
  }

  // ─── 7. Verify app.js entry wiring (Calico-only share button in msgActs & thread drawer; hidden on human messages) ───
  assert.equal(appSrc.includes("const ICON_SHARE ="), true, "app.js defines monochrome ICON_SHARE");
  assert.equal(appSrc.includes('class="share-btn" data-share="'), true, "msgActs renders restrained .share-btn");
  assert.equal(appSrc.includes("window.__calicoShareCard?.open?.("), true, "click delegate dispatches [data-share] to __calicoShareCard.open");
  assert.equal(appSrc.includes("window.__calicoShareCard?.init?.({ getContext: resolveShareCardContext, toast })"), true, "lazy loader initializes __calicoShareCard bridge on demand");
  assert.equal(appSrc.includes("window.__calicoShareCard?.onLangChange?.()"), true, "language switch notifies __calicoShareCard");
  assert.equal(appSrc.includes('.share-btn[data-share]'), true, "in-place action bar patchers manage .share-btn");
  assert.equal(allAppSrc.includes('class="td-act" data-share="'), true, "thread drawer exposes restrained share action for Calico replies");

  // ─── 7a. Behavioral unit test: human messages NEVER render share button; Calico replies ALWAYS render & work ───
  {
    const extractBlock = (startMarker, endMarker, src = appSrc) => {
      const s = src.indexOf(startMarker);
      assert.equal(s >= 0, true, "found marker: " + startMarker);
      const e = src.indexOf(endMarker, s);
      assert.equal(e > s, true, "found end marker: " + endMarker);
      return src.slice(s, e);
    };

    // Execute real shareActBtn / msgActs / mineActs extracted from assembled app.js
    const actsSrc = extractBlock("const shareActBtn =", "function copyTextSync(");
    const actsSandbox = {
      esc: (v) => String(v ?? ""),
      tx: (_k, zh) => zh,
      sepTime: () => "19:00",
      ICON_SHARE: "<svg>share</svg>",
      ICON_COPY: "<svg>copy</svg>",
      ICON_COPY_OK: "<svg>ok</svg>",
      ICON_QUOTE: "<svg>quote</svg>",
      ICON_TOPIC: "<svg>topic</svg>",
      clapActBtn: () => "<button class=\"clap-btn\"></button>",
      downvoteActBtn: () => "<button class=\"downvote-btn\"></button>",
      downvoteNoteBtn: () => "<button class=\"dv-note-btn\" hidden></button>",
      pinActBtn: (id) => "<button class=\"pin-btn\" data-pin=\"" + id + "\"></button>",
      renderCopyOpenBtnHtml: () => "",
    };
    const actsFns = vm.runInNewContext(actsSrc + "\n;({ shareActBtn, msgActs, mineActs });", actsSandbox);

    const humanHtml = actsFns.mineActs({ id: "u-101", role: "user", text: "你好" }, 1765105200000, false, "root-1");
    assert.equal(humanHtml.includes('class="msg-acts"'), true, "human message still renders action bar");
    assert.equal(humanHtml.includes('data-copy="u-101"'), true, "human message keeps copy button");
    assert.equal(humanHtml.includes('data-pin="u-101"'), true, "human message keeps pin button");
    assert.equal(humanHtml.includes('data-open-thread="root-1"'), true, "human message keeps focus-thread button");
    assert.equal(humanHtml.includes("data-share"), false, "human message action bar must NOT render data-share");
    assert.equal(humanHtml.includes("share-btn"), false, "human message action bar must NOT render .share-btn");

    const calicoHtml = actsFns.msgActs({ id: "c-202", role: "calico", text: "收到" }, 1765105200000, false, "root-1");
    assert.equal(calicoHtml.includes('class="share-btn" data-share="c-202"'), true, "Calico reply action bar renders .share-btn with entry id");
    assert.equal(calicoHtml.includes('data-copy="c-202"'), true, "Calico reply keeps copy button");
    assert.equal(calicoHtml.includes('data-re="c-202"'), true, "Calico reply keeps quote button");
    assert.equal(calicoHtml.includes('data-pin="c-202"'), true, "Calico reply keeps pin button");

    // Verify thread drawer renderActs hides share on user messages and keeps share on Calico messages
    const tdActsSrc = extractBlock("const renderActs = () => m.id", "items.push({", threadSrc);
    const evalTdActs = (mObj) => vm.runInNewContext(
      tdActsSrc + "\n;renderActs();",
      {
        m: mObj,
        copyOpenTarget: null,
        hasCoCheck: false,
        renderCopyOpenBtnHtml: () => "",
        esc: (v) => String(v ?? ""),
        tx: (_k, zh) => zh,
        ICON_TD_REPLY: "<svg>re</svg>",
        ICON_SHARE: "<svg>share</svg>",
        ICON_TD_LOCATE: "<svg>loc</svg>",
      }
    );
    const tdUserHtml = evalTdActs({ id: "u-301", role: "user", text: "抽屉里的用户消息" });
    assert.equal(tdUserHtml.includes('data-td-reply="u-301"'), true, "thread drawer user message keeps reply button");
    assert.equal(tdUserHtml.includes('data-td-locate="u-301"'), true, "thread drawer user message keeps locate button");
    assert.equal(tdUserHtml.includes("data-share"), false, "thread drawer user message must NOT render share button");

    const tdCalicoHtml = evalTdActs({ id: "c-302", role: "calico", text: "抽屉里的 Calico 回复" });
    assert.equal(tdCalicoHtml.includes('class="td-act" data-share="c-302"'), true, "thread drawer Calico reply renders share button");
    assert.equal(tdCalicoHtml.includes('data-td-reply="c-302"'), true, "thread drawer Calico reply keeps reply button");
    assert.equal(tdCalicoHtml.includes('data-td-locate="c-302"'), true, "thread drawer Calico reply keeps locate button");

    // Verify promoteUserNodeInPlace strips any stale .share-btn from existing user DOM nodes
    const promoteSrc = extractBlock("function promoteUserNodeInPlace(", "function findCalicoFootEl(");
    const makeSimpleEl = (cls = "", attrs = {}) => {
      const aMap = new Map(Object.entries(attrs));
      const chList = [];
      const node = {
        className: cls,
        dataset: {},
        children: chList,
        classList: {
          contains: (c) => cls.split(/\s+/).includes(c),
          toggle: () => {},
        },
        setAttribute(k, v) { aMap.set(k, String(v)); },
        getAttribute(k) { return aMap.has(k) ? aMap.get(k) : null; },
        removeAttribute(k) { aMap.delete(k); },
        appendChild(c) {
          Object.defineProperty(c, "parentNode", { value: node, configurable: true, enumerable: false, writable: true });
          chList.push(c);
          return c;
        },
        removeChild(c) {
          const i = chList.indexOf(c);
          if (i >= 0) chList.splice(i, 1);
          Object.defineProperty(c, "parentNode", { value: null, configurable: true, enumerable: false, writable: true });
          return c;
        },
        insertBefore(c) { return node.appendChild(c); },
        querySelector(sel) {
          if (sel === ".share-btn[data-share]") return chList.find((x) => x.className.includes("share-btn")) || null;
          if (sel === ".pin-btn[data-pin]") return chList.find((x) => x.className.includes("pin-btn")) || null;
          if (sel === "[data-copy]") return chList.find((x) => x.className.includes("copy-btn")) || null;
          if (sel === ".focus-btn") return chList.find((x) => x.className.includes("focus-btn")) || null;
          if (sel === ":scope > .msg-acts") return chList.find((x) => x.className.includes("msg-acts")) || null;
          if (sel === ".msg.user") return chList.find((x) => x.className.includes("msg user")) || null;
          return null;
        },
      };
      Object.defineProperty(node, "parentNode", { value: null, configurable: true, enumerable: false, writable: true });
      return node;
    };

    const userRow = makeSimpleEl("mine");
    userRow._calicoEntryId = "u-101";
    const userMsg = makeSimpleEl("msg user");
    userMsg.dataset.id = "u-101";
    const userActs = makeSimpleEl("msg-acts");
    const staleShare = makeSimpleEl("share-btn", { "data-share": "u-101" });
    const userCopy = makeSimpleEl("copy-btn", { "data-copy": "u-101" });
    const userPin = makeSimpleEl("pin-btn", { "data-pin": "u-101" });
    userActs.appendChild(userCopy);
    userActs.appendChild(staleShare);
    userActs.appendChild(userPin);
    userRow.appendChild(userMsg);
    userRow.appendChild(userActs);

    const promoteFn = vm.runInNewContext(promoteSrc + "\n;promoteUserNodeInPlace;", {
      String,
      userHasBelowStateBar: () => false,
      fullTime: () => "2026-12-07 19:00",
      patchPinEyebrowInPlace: () => ({ layoutChanged: false }),
      patchUserBelowStateBarInPlace: () => ({ layoutChanged: false }),
      patchUserReplyRowInPlace: () => ({ layoutChanged: false }),
      parseSuperNode: () => null,
      focusActBtn: () => "",
      tx: (_k, zh) => zh,
    });
    promoteFn(userRow, { entryId: "u-101", key: "u-101", sig: "s1", pinned: false, rootId: "", at: 1765105200000, msgState: null });
    assert.equal(userActs.querySelector(".share-btn[data-share]") === null, true, "promoteUserNodeInPlace removes any stale .share-btn on user messages");
    assert.equal(userActs.querySelector("[data-copy]") !== null, true, "promoteUserNodeInPlace keeps user copy button");
    assert.equal(userActs.querySelector(".pin-btn[data-pin]") !== null, true, "promoteUserNodeInPlace keeps user pin button");

    // Verify patchCalicoActsInPlace preserves and updates .share-btn on Calico messages
    const patchCalicoSrc = extractBlock("function patchCalicoActsInPlace(", "function patchCalicoFootInPlace(");
    const calicoActs = makeSimpleEl("msg-acts");
    const cRe = makeSimpleEl("re-btn"); cRe.dataset.re = "c-202";
    const cCopy = makeSimpleEl("copy-btn");
    const cClap = makeSimpleEl("clap-btn");
    const cDv = makeSimpleEl("downvote-btn");
    const cDvNote = makeSimpleEl("dv-note-btn");
    const cShare = makeSimpleEl("share-btn", { title: "old" });
    const cPin = makeSimpleEl("pin-btn");
    for (const child of [cClap, cDv, cDvNote, cCopy, cRe, cShare, cPin]) calicoActs.appendChild(child);
    calicoActs.querySelector = (sel) => {
      if (sel === ".re-btn[data-re]") return cRe;
      if (sel === "[data-copy]") return cCopy;
      if (sel === ".clap-btn[data-clap]") return cClap;
      if (sel === ".downvote-btn[data-downvote]") return cDv;
      if (sel === ".dv-note-btn[data-dv-note]") return cDvNote;
      if (sel === ".share-btn[data-share]") return cShare;
      if (sel === ".pin-btn[data-pin]") return cPin;
      return null;
    };
    const patchCalicoFn = vm.runInNewContext(patchCalicoSrc + "\n;patchCalicoActsInPlace;", {
      String,
      applyClapBtnState: () => {},
      applyDownvoteBtnState: () => {},
      tx: (k, zh) => (k === "share.btnTitle" ? "Share as image" : zh),
      parseSuperNode: () => null,
      pinActBtn: () => "",
      focusActBtn: () => "",
      sepTime: () => "19:00",
      esc: (v) => String(v ?? ""),
    });
    const patchedOk = patchCalicoFn(calicoActs, { entryId: "c-202", pinned: false, claps: 0, downvoted: false, dvNote: false, rootId: "" });
    assert.equal(patchedOk, true, "patchCalicoActsInPlace succeeds on Calico action bar");
    assert.equal(cShare.getAttribute("title"), "Share as image", "patchCalicoActsInPlace updates Calico .share-btn title");
    assert.equal(cShare.getAttribute("aria-label"), "Share as image", "patchCalicoActsInPlace updates Calico .share-btn aria-label");
  }

  // ─── 7b. Regression guard: lazy on-demand init, lazy DOM mount & resolveShareCardContext symbol resolution in assembled app.js ───
  {
    // Boot/SWR paths stay zero-cost; openShareCardForEntry/ensureShareCardLoaded wire __calicoShareCard.init on demand.
    const cacheStart = appSrc.indexOf("let paintedFromCache = false;");
    const cacheEnd = appSrc.indexOf("paintedFromCache = true;", cacheStart);
    assert.equal(cacheStart >= 0 && cacheEnd > cacheStart, true, "app.js contains SWR paintedFromCache boot block");
    assert.equal(
      appSrc.slice(cacheStart, cacheEnd).includes("__calicoShareCard"),
      false,
      "paintedFromCache boot path must not eagerly touch __calicoShareCard"
    );
    const loaderIdx = appSrc.indexOf("function ensureShareCardLoaded()");
    assert.equal(loaderIdx >= 0, true, "assembled app.js defines ensureShareCardLoaded");
    const loaderSlice = appSrc.slice(loaderIdx, loaderIdx + 1200);
    assert.equal(
      loaderSlice.includes("sc.init?.({ getContext: resolveShareCardContext, toast })"),
      true,
      "ensureShareCardLoaded wires __calicoShareCard.init right after lazy load"
    );

    // Verify ensureModalMounted lazily creates #share-card-modal into document.body & merges SHARE_I18N into CalicoI18n.D
    {
      const bodyChildren = [];
      let mountedModal = null;
      const zhDict = {};
      const enDict = {};
      const lazyDoc = {
        documentElement: { dataset: {}, lang: "en" },
        body: {
          appendChild(node) {
            bodyChildren.push(node);
            if (node.id === "share-card-modal") mountedModal = node;
            return node;
          },
        },
        createElement(tag) {
          const el = {
            tagName: String(tag).toUpperCase(),
            _innerHTML: "",
            children: [],
            get firstElementChild() { return this.children[0] || null; },
            set innerHTML(v) {
              this._innerHTML = String(v);
              if (this._innerHTML.includes('id="share-card-modal"')) {
                this.children = [{
                  id: "share-card-modal",
                  tagName: "DIALOG",
                  open: false,
                  querySelector() { return null; },
                  querySelectorAll() { return []; },
                  addEventListener() {},
                }];
              }
            },
            get innerHTML() { return this._innerHTML; },
          };
          return el;
        },
        querySelector(sel) { return sel === "#share-card-modal" ? mountedModal : null; },
        querySelectorAll() { return []; },
      };
      let appliedRoot = null;
      const lazyCtx = {
        window: null,
        globalThis: null,
        document: lazyDoc,
        navigator: { userAgent: "Mozilla/5.0" },
        CalicoI18n: {
          D: { zh: zhDict, en: enDict },
          getLang: () => "en",
          t: (k, _v, fb) => enDict[k] || fb || k,
          applyDOM: (r) => { appliedRoot = r; },
        },
        URL, Blob, Uint8Array, Math, Date, JSON, Set, Map, RegExp, Promise,
        setTimeout, clearTimeout,
      };
      lazyCtx.window = lazyCtx;
      lazyCtx.globalThis = lazyCtx;
      vm.runInNewContext(shareSrc, lazyCtx, { filename: "web/share-card.js" });
      assert.equal(Object.keys(zhDict).length > 50 && Object.keys(enDict).length === Object.keys(zhDict).length, true, "share-card.js registers full bilingual SHARE_I18N into CalicoI18n.D on load");
      assert.equal(zhDict["share.brandTitle"], "Calico · 你的个人 Super Agent", "registered ZH brandTitle matches");
      assert.equal(enDict["share.brandTitle"], "Calico · Your Personal Super Agent", "registered EN brandTitle matches");
      assert.equal(mountedModal, null, "evaluating share-card.js does not mount dialog until init/open");
      lazyCtx.__calicoShareCard.init({});
      assert.equal(bodyChildren.length, 1, "init() lazily appends #share-card-modal once");
      assert.equal(mountedModal?.id, "share-card-modal", "mounted element has id share-card-modal");
      assert.equal(appliedRoot === mountedModal, true, "CalicoI18n.applyDOM translates lazily mounted dialog");
      lazyCtx.__calicoShareCard.init({});
      assert.equal(bodyChildren.length, 1, "repeated init() never duplicates #share-card-modal");
    }

    // Extract full resolveShareCardContext(...) function source from assembled app.js
    const sigIdx = appSrc.indexOf("function resolveShareCardContext(");
    assert.equal(sigIdx >= 0, true, "assembled app.js defines resolveShareCardContext");
    const bodyOpen = appSrc.indexOf("{", sigIdx);
    assert.equal(bodyOpen > sigIdx, true, "resolveShareCardContext has opening brace");
    let depth = 0;
    let bodyClose = -1;
    let quote = "";
    for (let i = bodyOpen; i < appSrc.length; i++) {
      const ch = appSrc[i];
      if (quote) {
        if (ch === "\\") { i++; continue; }
        if (ch === quote) quote = "";
        continue;
      }
      if (ch === '"' || ch === "'" || ch === "\x60") { quote = ch; continue; }
      if (ch === "{") depth++;
      else if (ch === "}") {
        depth--;
        if (depth === 0) { bodyClose = i; break; }
      }
    }
    assert.equal(bodyClose > bodyOpen, true, "resolveShareCardContext has balanced closing brace");
    const fnSrc = appSrc.slice(sigIdx, bodyClose + 1);
    const fnBody = appSrc.slice(bodyOpen + 1, bodyClose);

    assert.equal(fnBody.includes("assistantDisplayName"), false, "resolveShareCardContext must not call non-existent assistantDisplayName");
    assert.equal(fnBody.includes("identityDisplayName()"), true, "resolveShareCardContext uses identityDisplayName()");
    assert.equal(fnBody.includes("allKnownEntries()"), true, "resolveShareCardContext reads allKnownEntries() to preserve thread-drawer history context");
    assert.equal(fnBody.includes("chatEntries()"), false, "resolveShareCardContext does not rely on viewport-only chatEntries()");

    const isDefinedInApp = (name) => {
      const escName = name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      const fnDeclRe = new RegExp("\\b(?:async\\s+)?function\\s+" + escName + "\\s*\\(");
      const varDeclRe = new RegExp("\\b(?:const|let|var)\\s+" + escName + "\\s*=");
      return fnDeclRe.test(appSrc) || varDeclRe.test(appSrc);
    };

    const requiredHelpers = [
      "allKnownEntries",
      "findChatEntryById",
      "isHiddenSuperEntry",
      "computeReplyThreads",
      "entryKey",
      "threadTitleFromText",
      "threadEntryPlainText",
      "identityDisplayName",
    ];
    for (const helper of requiredHelpers) {
      assert.equal(fnBody.includes(helper + "("), true, "resolveShareCardContext references " + helper + "()");
      assert.equal(isDefinedInApp(helper), true, "assembled app.js defines " + helper + " referenced by resolveShareCardContext");
    }

    // Catch any future bare callee inside resolveShareCardContext that lacks a definition in assembled app.js
    const strippedBody = fnBody
      .replace(/\/\*[\s\S]*?\*\//g, " ")
      .replace(/\/\/[^\n]*/g, " ")
      .replace(/(["'\x60])(?:\\.|(?!\1)[^\\\n])*\1/g, '""');
    const jsBuiltinsAndKeywords = new Set([
      "if", "for", "while", "switch", "catch", "return", "function", "typeof",
      "String", "Number", "Boolean", "Array", "Object", "Map", "Set", "Math", "Date", "JSON", "RegExp", "Error", "Promise",
      "parseInt", "parseFloat", "isNaN", "isFinite", "encodeURIComponent", "decodeURIComponent",
    ]);
    const calleeRe = /(?:^|[^.\w$])([A-Za-z_$][\w$]*)\s*\(/g;
    let m;
    while ((m = calleeRe.exec(strippedBody)) !== null) {
      const callee = m[1];
      if (jsBuiltinsAndKeywords.has(callee)) continue;
      assert.equal(isDefinedInApp(callee), true, "bare callee " + callee + "() inside resolveShareCardContext must be defined in assembled app.js");
    }

    // Smoke-execute extracted resolveShareCardContext with a tdEntries-only historical thread
    const tdHistory = [
      { id: "td-1", role: "user", at: "2026-12-07T01:00:00.000Z", text: "历史话题抽屉里的原始提问" },
      { id: "td-2", role: "calico", at: "2026-12-07T01:01:00.000Z", re: { entry: "td-1" }, text: "仅存在于 tdEntries 的历史回复" },
    ];
    const resolvedCtx = vm.runInNewContext(
      fnSrc + "; resolveShareCardContext('td-2');",
      {
        String,
        allKnownEntries: () => tdHistory,
        findChatEntryById: (id) => tdHistory.find((x) => x.id === id) || null,
        isHiddenSuperEntry: () => false,
        computeReplyThreads: (list) => ({
          allMsgToRoot: new Map(list.map((e) => [e.id, "td-1"])),
          allThreads: new Map([["td-1", { title: "历史抽屉话题", list }]]),
        }),
        entryKey: (e) => e.id,
        threadTitleFromText: (s, fb) => s || fb,
        threadEntryPlainText: (e) => e.text || "",
        identityDisplayName: () => "Buddy",
        tx: (_k, zh) => zh,
      }
    );
    assert.equal(resolvedCtx !== null, true, "resolveShareCardContext resolves tdEntries-only entry");
    assert.equal(resolvedCtx.target.id, "td-2", "resolved target matches clicked entry");
    assert.equal(resolvedCtx.entries.length, 2, "resolved entries include paired history from allKnownEntries()");
    assert.equal(resolvedCtx.thread?.title, "历史抽屉话题", "resolved thread preserves drawer thread context");
    assert.equal(resolvedCtx.assistantName, "Buddy", "resolved assistantName comes from identityDisplayName()");

    // Verify share-card modal opens cleanly with the resolved context
    const tdEnv = createShareEnv({ lang: "zh" });
    tdEnv.api.init({ getContext: () => resolvedCtx, toast: () => {} });
    assert.equal(tdEnv.api.open("td-2"), true, "share-card opens cleanly with resolveShareCardContext output");
    assert.equal(tdEnv.api._test.state.contextMode, "with-q", "tdEntries-only reply preserves with-q paired question mode");
  }

  // ─── 7c. Three-level precise question pairing (reply_to -> same-topic backtrack -> reply-only fallback) ───
  {
    const env = createShareEnv({ lang: "zh" });
    const { resolveContextBundle, buildRenderModel, buildDomCardHtml } = env.api._test;

    // 1) Priority 1: explicit re.entry or reply_to matches exact human message even across interleaved topics
    const p1Entries = [
      { id: "u-a1", role: "user", topic: "Topic A", at: "2026-12-08T01:00:00.000Z", text: "Topic A 原始提问" },
      { id: "u-b1", role: "user", topic: "Topic B", at: "2026-12-08T01:01:00.000Z", text: "Topic B 中间插话" },
      { id: "c-b1", role: "calico", topic: "Topic B", re: { entry: "u-b1" }, at: "2026-12-08T01:02:00.000Z", text: "Topic B 回复" },
      { id: "c-a-re", role: "calico", topic: "Topic A", re: { entry: "u-a1" }, at: "2026-12-08T01:03:00.000Z", text: "通过 re.entry 精准回复 Topic A" },
      { id: "c-a-rt", role: "calico", topic: "Topic A", reply_to: "u-a1", at: "2026-12-08T01:04:00.000Z", text: "通过 reply_to 精准回复 Topic A" },
      { id: "c-a-chain", role: "calico", topic: "Topic A", re: { entry: "c-a-re" }, at: "2026-12-08T01:05:00.000Z", text: "链式回复 c-a-re -> u-a1" },
      { id: "c-missing", role: "calico", topic: "Topic A", reply_to: "u-trimmed-999", at: "2026-12-08T01:06:00.000Z", text: "显式 reply_to 指向已裁切历史消息" },
    ];
    assert.equal(resolveContextBundle({ target: p1Entries[3], entries: p1Entries }).withQIds.join(","), "u-a1,c-a-re", "Priority 1: re.entry matches exact human question across interleaved topic");
    assert.equal(resolveContextBundle({ target: p1Entries[4], entries: p1Entries }).withQIds.join(","), "u-a1,c-a-rt", "Priority 1: reply_to alias matches exact human question across interleaved topic");
    assert.equal(resolveContextBundle({ target: p1Entries[5], entries: p1Entries }).withQIds.join(","), "u-a1,c-a-chain", "Priority 1: chained Calico reply walks re.entry back to human question");
    assert.equal(resolveContextBundle({ target: p1Entries[6], entries: p1Entries }).withQIds.join(","), "c-missing", "Priority 1: missing explicit reply_to does NOT mis-grab another user message");

    // 2) Priority 2: no reply_to + explicit topic backtracks ONLY within the exact same topic (most recent human msg)
    const p2Entries = [
      { id: "u-a1", role: "user", topic: "顶栏优化", at: "2026-12-08T02:00:00.000Z", text: "顶栏第一问" },
      { id: "c-a1", role: "calico", topic: "顶栏优化", re: { entry: "u-a1" }, at: "2026-12-08T02:01:00.000Z", text: "顶栏第一答" },
      { id: "u-a2", role: "user", topic: "顶栏优化", at: "2026-12-08T02:02:00.000Z", text: "顶栏追问：再查下 Safari" },
      { id: "u-b1", role: "user", topic: "日常巡检", at: "2026-12-08T02:03:00.000Z", text: "今天天气怎么样" },
      { id: "c-b1", role: "calico", topic: "日常巡检", re: { entry: "u-b1" }, at: "2026-12-08T02:04:00.000Z", text: "今天晴" },
      { id: "c-a-async", role: "calico", topic: "  顶栏优化 ", at: "2026-12-08T02:05:00.000Z", text: "异步后台汇报：Safari 顶栏已修好" },
      { id: "c-a-worker", role: "calico", topic: "顶栏优化", re: { entry: "ev-worker-7", worker: "wk-topbar", who: "wk-topbar" }, at: "2026-12-08T02:06:00.000Z", text: "worker 完工汇报" },
    ];
    const p2AsyncBundle = resolveContextBundle({ target: p2Entries[5], entries: p2Entries });
    assert.equal(p2AsyncBundle.withQIds.join(","), "u-a2,c-a-async", "Priority 2: async reply without reply_to skips Topic B and matches latest same-topic human question");
    const p2WorkerBundle = resolveContextBundle({ target: p2Entries[6], entries: p2Entries });
    assert.equal(p2WorkerBundle.withQIds.join(","), "u-a2,c-a-worker", "Priority 2: worker-event quote falls through to same-topic human question");

    // Priority 2 also handles backbound user topic when user entry lacks direct .topic
    const p2BackboundEntries = [
      { id: "u-orig", role: "user", at: "2026-12-08T02:10:00.000Z", text: "帮我重构缓存层" },
      { id: "c-ack", role: "calico", re: { entry: "u-orig" }, topic: "Cache Refactor", at: "2026-12-08T02:11:00.000Z", text: "收到，派 worker 执行" },
      { id: "u-other", role: "user", topic: "Other Topic", at: "2026-12-08T02:12:00.000Z", text: "不相关的话题提问" },
      { id: "c-done", role: "calico", topic: "cache refactor", at: "2026-12-08T02:13:00.000Z", text: "缓存层重构完成" },
    ];
    assert.equal(resolveContextBundle({ target: p2BackboundEntries[3], entries: p2BackboundEntries }).withQIds.join(","), "u-orig,c-done", "Priority 2: case-insensitive match finds backbound same-topic user question and skips Other Topic");

    // 3) Priority 3a: cross-topic async broadcast / scheduled check with no same-topic user msg -> NEVER grabs other topic, defaults to reply-only
    const p3CrossEntries = [
      { id: "u-other", role: "user", topic: "发版讨论", at: "2026-12-08T03:00:00.000Z", text: "帮我准备明天发版清单" },
      { id: "c-other", role: "calico", topic: "发版讨论", re: { entry: "u-other" }, at: "2026-12-08T03:01:00.000Z", text: "好的" },
      { id: "u-prev", role: "user", topic: "午饭", at: "2026-12-08T03:02:00.000Z", text: "中午吃什么" },
      { id: "c-cron", role: "calico", topic: "定时巡检", at: "2026-12-08T03:03:00.000Z", text: "每小时定时巡检：所有服务健康。" },
    ];
    const p3CrossBundle = resolveContextBundle({
      target: p3CrossEntries[3],
      entries: p3CrossEntries,
      thread: { topic: "定时巡检", title: "定时巡检", list: [p3CrossEntries[3]] },
    });
    assert.equal(p3CrossBundle.withQIds.join(","), "c-cron", "Priority 3: cross-topic async report without matching user question never grabs previous topic's human message");

    // Open modal on cross-topic async broadcast -> smoothly defaults to reply-only with disabled with-q & helpful title
    const crossEnv = createShareEnv({ lang: "zh" });
    crossEnv.api.init({
      getContext: () => ({ target: p3CrossEntries[3], entries: p3CrossEntries, thread: { topic: "定时巡检", title: "定时巡检", list: [p3CrossEntries[3]] } }),
      toast: () => {},
    });
    assert.equal(crossEnv.api.open("c-cron"), true, "modal opens smoothly for cross-topic async broadcast");
    assert.equal(crossEnv.api._test.state.contextMode, "reply-only", "no-match async broadcast defaults automatically to reply-only");
    const crossWithQBtn = crossEnv.modal.querySelector('[data-sc-ctx="with-q"]');
    const crossReplyOnlyBtn = crossEnv.modal.querySelector('[data-sc-ctx="reply-only"]');
    assert.equal(crossWithQBtn.disabled, true, "with-q button is cleanly disabled when no paired question exists");
    assert.equal(crossWithQBtn.getAttribute("aria-pressed"), "false", "with-q button is not pressed");
    assert.equal(crossWithQBtn.getAttribute("title"), "当前消息无关联提问", "disabled with-q button exposes helpful tooltip");
    assert.equal(crossReplyOnlyBtn.getAttribute("aria-pressed"), "true", "reply-only button is active");
    const crossDomHtml = buildDomCardHtml(buildRenderModel(p3CrossBundle, {
      contextMode: "with-q", showEyebrow: true, hideUser: false, sanitize: false, showStamp: true, redactedIds: new Set(),
    }));
    assert.equal(crossDomHtml.includes("中午吃什么"), false, "unrelated previous human message never leaks into rendered card");
    assert.equal(crossDomHtml.includes("帮我准备明天发版清单"), false, "earlier unrelated topic human message never leaks into rendered card");
    assert.equal(crossDomHtml.includes("每小时定时巡检"), true, "target broadcast content renders cleanly");

    // 4) Priority 3b: untopic scenarios (no reply_to, no topic)
    const p3UntopicEntries = [
      { id: "u-old-plain", role: "user", at: "2026-12-08T04:00:00.000Z", text: "很早的无话题消息" },
      { id: "u-tagged", role: "user", topic: "架构评审", at: "2026-12-08T04:01:00.000Z", text: "架构评审的提问" },
      { id: "c-no-topic-after-tagged", role: "calico", at: "2026-12-08T04:02:00.000Z", text: "无话题主动播报（前一条人类消息属于架构评审）" },
      { id: "u-plain-qa", role: "user", at: "2026-12-08T04:03:00.000Z", text: "帮我算下 2+2" },
      { id: "c-plain-qa", role: "calico", at: "2026-12-08T04:04:00.000Z", text: "等于 4" },
      { id: "c-proactive-after-calico", role: "calico", at: "2026-12-08T04:05:00.000Z", text: "主动播报：紧接上一条 Calico 回复后，不应重复抓 u-plain-qa" },
    ];
    // Even if thread carries a display-only title (without thread.topic), must NOT falsely match
    const untopicAfterTagged = resolveContextBundle({
      target: p3UntopicEntries[2],
      entries: p3UntopicEntries,
      thread: { title: "无话题主动播报", list: [p3UntopicEntries[2]] },
    });
    assert.equal(untopicAfterTagged.withQIds.join(","), "c-no-topic-after-tagged", "untopic reply after tagged human message neither grabs tagged msg nor skips to older untopic msg");

    const plainAdjacentQa = resolveContextBundle({
      target: p3UntopicEntries[4],
      entries: p3UntopicEntries,
    });
    assert.equal(plainAdjacentQa.withQIds.join(","), "u-plain-qa,c-plain-qa", "untopic reply immediately following an untopic human message still pairs cleanly");

    const proactiveAfterCalico = resolveContextBundle({
      target: p3UntopicEntries[5],
      entries: p3UntopicEntries,
    });
    assert.equal(proactiveAfterCalico.withQIds.join(","), "c-proactive-after-calico", "untopic proactive broadcast after an already-answered Calico turn falls back to reply-only");

    // Verify modal opens in reply-only for untopic-after-tagged and with-q for adjacent untopic Q&A
    const untopicEnv = createShareEnv({ lang: "en" });
    untopicEnv.api.init({
      getContext: (id) => ({ target: p3UntopicEntries.find((x) => x.id === id), entries: p3UntopicEntries }),
      toast: () => {},
    });
    assert.equal(untopicEnv.api.open("c-no-topic-after-tagged"), true, "opens untopic reply after tagged user msg");
    assert.equal(untopicEnv.api._test.state.contextMode, "reply-only", "untopic reply after tagged user msg defaults to reply-only");
    assert.equal(untopicEnv.modal.querySelector('[data-sc-ctx="with-q"]').getAttribute("title"), "No linked prompt for this message", "EN tooltip set on disabled with-q button");

    assert.equal(untopicEnv.api.open("c-plain-qa"), true, "opens adjacent untopic Q&A reply");
    assert.equal(untopicEnv.api._test.state.contextMode, "with-q", "adjacent untopic Q&A defaults to with-q");
    assert.equal(untopicEnv.modal.querySelector('[data-sc-ctx="with-q"]').disabled, false, "with-q re-enables for paired Q&A");
    assert.equal(untopicEnv.modal.querySelector('[data-sc-ctx="with-q"]').hasAttribute("title"), false, "disabled tooltip clears when with-q is enabled");
  }

  // ─── 7d. Visual alignment: word wrapping & Kinsoku, rich table inline pills, <details>, and static svg blocks ───
  {
    const env = createShareEnv({ lang: "zh", theme: "light", coat: "border-calico" });
    const {
      layoutInlineLines,
      parseMessageBlocks,
      resolveContextBundle,
      buildRenderModel,
      buildDomCardHtml,
      layoutCardCanvas,
      renderShareCanvas,
      sanitizeAndThemeSvg,
      calicoSvgThemeVars,
      resolvePalette,
    } = env.api._test;
    const pal = resolvePalette();
    const mCtx = env.ctx.document.createElement("canvas").getContext("2d");
    const BT = "\x60";
    const FENCE = BT + BT + BT;

    // 1) Atomic word wrapping & CJK Kinsoku across multiple tight column widths
    const noStartRe = /^[）)\]】》」』〕〉｝〗”’、。，：；！？·・…—～％‰℃℉°,.:;!?%]/;
    const proseSamples = [
      "修复核心 Bug 后通过率达 100%（含 14-18K 与 31-97K 档位），耗时由 41.0s 降至 9.0s，用例 3/3 全部通过。",
      "无空格混排验证：修复Bug并提升100%稳定性，区间14-18K与31-97K，耗时9.0s/41.0s，比例3/3。",
      "行内代码与避头跨 token：引擎 " + BT + "runner" + BT + "）、" + BT + "claude-runner" + BT + "，以及 **Bug**）与指标 · 汇总。",
    ];
    const atomicWords = ["Bug", "100%", "14-18K", "31-97K", "9.0s", "41.0s", "3/3"];
    for (const width of [66, 74, 82, 92, 106, 128, 160]) {
      for (const sample of proseSamples) {
        const lines = layoutInlineLines(mCtx, sample, width, 11.5, pal, false, 400);
        const lineTexts = lines.map((ln) => ln.map((seg) => seg.text).join(""));
        for (let li = 1; li < lineTexts.length; li++) {
          assert.equal(
            noStartRe.test(lineTexts[li]),
            false,
            "width=" + width + " must never orphan kinsoku char at line start: " + JSON.stringify(lineTexts)
          );
        }
        const joined = lineTexts.join("\n");
        for (const atom of atomicWords) {
          if (sample.includes(atom)) {
            assert.equal(
              lineTexts.some((lt) => lt.includes(atom)),
              true,
              "width=" + width + " must keep atomic token " + atom + " unbroken: " + JSON.stringify(lineTexts)
            );
          }
        }
        // Explicitly verify no broken fragments from known regression cases
        assert.equal(joined.includes("14-1\n8K") || joined.includes("100\n%") || joined.includes("B\nug") || joined.includes("3\n1-97K"), false, "no broken fragments at width=" + width);
      }
    }

    // Overlong single token > maxW breaks cleanly without stranding trailing '）'
    const overlongLines = layoutInlineLines(mCtx, "superlongidentifiernamewithoutspaces）", 62, 11.5, pal, false, 400);
    const overlongTexts = overlongLines.map((ln) => ln.map((s) => s.text).join(""));
    assert.equal(overlongTexts.length >= 3, true, "overlong token wraps across multiple lines");
    assert.equal(noStartRe.test(overlongTexts[overlongTexts.length - 1]), false, "trailing ） never lands alone even after overlong token: " + JSON.stringify(overlongTexts));

    // 2) Rich table headers & data cells (inline code pills, bold/italic/strike/link, proportional widths, DOM + Canvas parity)
    const tableMd = [
      "| 方案（" + BT + "engine" + BT + "） | 耗时 | Token 消耗 | 通过率 | 核心说明 |",
      "| --- | ---: | ---: | :---: | --- |",
      "| " + BT + "claude-runner" + BT + " | **9.0s** | 14-18K | 3/3（100%） | 修复 *Bug*，详见 [报告](https://example.com) 与 ~~旧版~~ " + BT + "runner" + BT + "） |",
      "| baseline | 41.0s | 31-97K | 2/3（67%） | 敏感路径 " + BT + "src/orders/repo.go:142" + BT + " |",
    ].join("\n");
    const tEntry = { id: "tbl-1", role: "calico", at: "2026-12-08T09:00:00.000Z", text: tableMd };
    const tBundle = resolveContextBundle({ target: tEntry, entries: [tEntry] });
    const tModel = buildRenderModel(tBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
    });
    const tDom = buildDomCardHtml(tModel, pal);
    assert.equal(tDom.includes('<th>方案（<code class="sc-inline-code">engine</code>）</th>'), true, "DOM table header renders inline code pill");
    assert.equal(tDom.includes('<code class="sc-inline-code">claude-runner</code>'), true, "DOM table cell renders claude-runner code pill");
    assert.equal(tDom.includes('<code class="sc-inline-code">runner</code>'), true, "DOM table cell renders runner code pill");
    assert.equal(tDom.includes("<strong>9.0s</strong>") && tDom.includes("<em>Bug</em>") && tDom.includes("<del>旧版</del>") && tDom.includes("sc-link"), true, "DOM table renders bold, italic, strike, and link");

    const tLayout = layoutCardCanvas(mCtx, tModel, pal);
    const tOp = tLayout.ops.find((o) => o.kind === "table");
    assert.equal(Boolean(tOp), true, "Canvas layout emits table op");
    assert.equal(tOp.colWidths[4] > tOp.colWidths[1], true, "proportional table widths allocate wider space to prose column than short metric column");
    const headerSegs = tOp.headers.flatMap((cellLines) => cellLines.flat());
    assert.equal(headerSegs.some((s) => s.kind === "code" && s.text === "engine"), true, "Canvas table header keeps inline code segment");
    const bodySegs = tOp.rows.flatMap((r) => r.cells.flatMap((cl) => cl.flat()));
    assert.equal(bodySegs.some((s) => s.kind === "code" && s.text === "claude-runner"), true, "Canvas table cell keeps claude-runner inline code pill");
    assert.equal(bodySegs.some((s) => s.kind === "code" && s.text === "runner"), true, "Canvas table cell keeps runner inline code pill");
    assert.equal(bodySegs.some((s) => s.bold === true && s.text.includes("9.0s")), true, "Canvas table cell keeps bold styling");
    assert.equal(bodySegs.some((s) => s.italic === true && s.text.includes("Bug")), true, "Canvas table cell keeps italic styling");
    assert.equal(bodySegs.some((s) => s.strike === true && s.text.includes("旧版")), true, "Canvas table cell keeps strikethrough styling");
    assert.equal(bodySegs.some((s) => s.link === true && s.text.includes("报告")), true, "Canvas table cell keeps link styling");

    // Verify zero word splitting and zero orphan punctuation across every table cell line
    for (const row of tOp.rows) {
      for (const cellLines of row.cells) {
        const cellLineTexts = cellLines.map((ln) => ln.map((s) => s.text).join(""));
        for (let li = 1; li < cellLineTexts.length; li++) {
          assert.equal(noStartRe.test(cellLineTexts[li]), false, "table cell line must not start with forbidden punctuation: " + JSON.stringify(cellLineTexts));
        }
        const joinedCell = cellLineTexts.join("\n");
        assert.equal(joinedCell.includes("B\nug") || joinedCell.includes("100\n%") || joinedCell.includes("14-1\n8K") || joinedCell.includes("3\n1-97K"), false, "table cell keeps words & numbers unbroken");
      }
    }

    env.canvasDrawLogs.length = 0;
    renderShareCanvas(tModel, pal);
    const tPaint = env.canvasDrawLogs[env.canvasDrawLogs.length - 1];
    assert.equal(tPaint.textCalls.some((tc) => tc.text === "claude-runner" && tc.font.includes("monospace")), true, "Canvas paints claude-runner cell with monospace pill font");
    assert.equal(tPaint.textCalls.some((tc) => tc.text === "engine" && tc.font.includes("monospace")), true, "Canvas paints table header inline code with monospace pill font");

    // Table auto-sanitize masks sensitive inline code as masked pill in both DOM and Canvas
    const tSanModel = buildRenderModel(tBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: true, showStamp: false, redactedIds: new Set(),
    });
    const tSanDom = buildDomCardHtml(tSanModel, pal);
    assert.equal(tSanDom.includes("src/orders/repo.go:142"), false, "sanitized DOM table masks sensitive path");
    env.canvasDrawLogs.length = 0;
    renderShareCanvas(tSanModel, pal);
    assert.equal(env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n").includes("src/orders/repo.go:142"), false, "sanitized Canvas table masks sensitive path");

    // 3) <details><summary>...</summary>...</details> collapsible block support
    const detailsMd = [
      "主体结论如下：",
      "<details><summary>展开查看 **基准明细**（" + BT + "v2" + BT + "）</summary>",
      "",
      "- 子项一：修复 Bug 后通过率 100%",
      "- 子项二：范围 14-18K",
      "",
      FENCE + "html",
      "<!-- literal </details> inside code fence must not close outer details -->",
      FENCE,
      "</details>",
      "",
      "<details open><summary>单行折叠</summary>一行正文内容</details>",
      "",
      "<details>",
      "无 summary 时的默认标题内容",
      "</details>",
    ].join("\n");
    const dEntry = { id: "det-1", role: "calico", at: "2026-12-08T09:05:00.000Z", text: detailsMd };
    const dBlocks = parseMessageBlocks(dEntry, "mdet-1");
    const detBlocks = dBlocks.filter((b) => b.type === "details");
    assert.equal(detBlocks.length, 3, "parses multi-line, inline, and summary-less <details> blocks");
    assert.equal(detBlocks[0].summary.includes("基准明细"), true, "preserves details summary text");
    assert.equal(detBlocks[0].blocks.some((b) => b.type === "list") && detBlocks[0].blocks.some((b) => b.type === "code"), true, "recursively parses nested list and fenced code inside <details>");
    assert.equal(detBlocks[1].summary, "单行折叠", "parses inline <details><summary>");
    assert.equal(detBlocks[2].summary, "", "handles missing <summary> cleanly");

    const dBundle = resolveContextBundle({ target: dEntry, entries: [dEntry] });
    const dModel = buildRenderModel(dBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
    });
    const dDom = buildDomCardHtml(dModel, pal);
    assert.equal(dDom.includes('class="sc-details '), true, "DOM renders styled .sc-details block");
    assert.equal(dDom.includes("展开详情"), true, "DOM uses localized default summary when <summary> omitted");
    assert.equal(dDom.includes("&lt;details") || dDom.includes("&lt;summary") || dDom.includes("<details") || dDom.includes("<summary"), false, "DOM never leaks raw <details>/<summary> tags");

    env.canvasDrawLogs.length = 0;
    renderShareCanvas(dModel, pal);
    const dCanvasText = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
    assert.equal(dCanvasText.includes("基准明细") && dCanvasText.includes("子项一") && dCanvasText.includes("单行折叠") && dCanvasText.includes("展开详情"), true, "Canvas expands and draws details headers and nested content");
    assert.equal(dCanvasText.includes("<details") || dCanvasText.includes("<summary"), false, "Canvas never draws raw <details>/<summary> tags");

    // Redacting a <details> block masks both its summary and nested body on Canvas
    const dRedModel = buildRenderModel(dBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set([detBlocks[0].rid]),
    });
    env.canvasDrawLogs.length = 0;
    renderShareCanvas(dRedModel, pal);
    const dRedCanvasText = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
    assert.equal(dRedCanvasText.includes("基准明细") || dRedCanvasText.includes("子项一"), false, "redacted <details> never draws summary or children to Canvas");

    // 4) Inline svg fenced blocks: sanitization, --calico-* theme resolution, DOM inline SVG, Canvas Image data-URL + fallbacks
    const hostileAndThemedSvg = [
      "<?xml version=\"1.0\"?>",
      "<!DOCTYPE svg [<!ENTITY xxe SYSTEM \"file:///etc/passwd\">]>",
      "<svg viewBox=\"0 0 320 140\" onload=\"alert(1)\">",
      "  <title>延迟对比图 alex@example.com</title>",
      "  <style>",
      "    @import url(https://evil.test/steal.css);",
      "    @keyframes spin { from { opacity: 0 } to { opacity: 1 } }",
      "    .bar { fill: var(--calico-accent); animation: spin 1s infinite; }",
      "    .lbl { fill: var(--calico-fg-2, #666); font-family: var(--calico-font); }",
      "  </style>",
      "  <defs>",
      "    <linearGradient id=\"g1\" x1=\"0\" y1=\"0\" x2=\"1\" y2=\"0\">",
      "      <stop offset=\"0%\" stop-color=\"var(--calico-ok)\"/>",
      "      <stop offset=\"100%\" stop-color=\"var(--calico-attn)\"/>",
      "    </linearGradient>",
      "  </defs>",
      "  <script>if (1 < 2) alert('xss');</script>",
      "  <foreignObject width=\"100\" height=\"50\"><div xmlns=\"http://www.w3.org/1999/xhtml\">evil</div></foreignObject>",
      "  <image href=\"https://evil.test/tracker.png\" width=\"10\" height=\"10\"/>",
      "  <rect x=\"10\" y=\"10\" width=\"300\" height=\"120\" rx=\"8\" fill=\"var(--calico-surface)\" stroke=\"var(--calico-line)\" onclick=\"evil()\"/>",
      "  <rect class=\"bar\" x=\"24\" y=\"40\" width=\"180\" height=\"24\" rx=\"4\"/>",
      "  <rect x=\"24\" y=\"76\" width=\"120\" height=\"24\" rx=\"4\" fill=\"url(#g1)\"/>",
      "  <rect x=\"24\" y=\"106\" width=\"40\" height=\"10\" fill=\"url(https://evil.test/g#x)\"/>",
      "  <a href=\"https://evil.test/phish\"><text class=\"lbl\" x=\"24\" y=\"30\">9.0s vs 41.0s</text></a>",
      "  <use href=\"https://evil.test/sprite.svg#bad\"/>",
      "  <animate attributeName=\"opacity\" from=\"0\" to=\"1\" dur=\"1s\"/>",
      "</svg>",
    ].join("\n");

    // Check theme substitution across both border-calico/light and shiba/dark
    const lightPrep = sanitizeAndThemeSvg(hostileAndThemedSvg, pal, true);
    assert.equal(Boolean(lightPrep), true, "sanitizes valid static parts of SVG cleanly");
    assert.equal(lightPrep.vbW === 320 && lightPrep.vbH === 140, true, "extracts viewBox dimensions");
    assert.equal(lightPrep.svgHtml.includes("--calico-"), false, "replaces every --calico-* variable with concrete theme values");
    assert.equal(lightPrep.svgHtml.includes(calicoSvgThemeVars(pal)["--calico-surface"]), true, "substitutes --calico-surface for light theme");
    assert.equal(lightPrep.svgHtml.includes(calicoSvgThemeVars(pal)["--calico-ok"]), true, "substitutes --calico-ok inside <linearGradient>");
    assert.equal(lightPrep.svgHtml.includes("<linearGradient") && lightPrep.svgHtml.includes("viewBox="), true, "preserves canonical XML camelCase tags and attributes");
    assert.equal(lightPrep.svgHtml.includes("url(#" + lightPrep.scopeId + "_g1)"), true, "scopes local gradient id references safely");
    assert.equal(lightPrep.svgHtml.includes("9.0s vs 41.0s"), true, "preserves safe vector text content");
    assert.equal(lightPrep.svgHtml.includes("alex@example.com"), false, "auto-sanitize masks email inside SVG text/title");

    // Verify ALL unsafe tags, events, animations, external URLs, and foreignObject are stripped
    for (const forbidden of [
      "<script", "alert(", "<foreignObject", "<image", "evil.test", "onclick", "onload",
      "@import", "@keyframes", "animation:", "<animate", "<!DOCTYPE", "<!ENTITY", "href=\"https:",
    ]) {
      assert.equal(lightPrep.svgHtml.toLowerCase().includes(forbidden.toLowerCase()), false, "SVG sanitizer strips " + forbidden);
    }

    // Dark coat theme substitution uses exact shiba dark colors
    env.docEl.dataset.coat = "shiba";
    env.docEl.dataset.theme = "dark";
    const shibaDarkPal = resolvePalette();
    const darkPrep = sanitizeAndThemeSvg(hostileAndThemedSvg, shibaDarkPal, false);
    assert.equal(darkPrep.svgHtml.includes(shibaDarkPal.accent), true, "substitutes shiba dark --calico-accent (#d88354)");
    assert.equal(darkPrep.svgHtml.includes(shibaDarkPal.bg2), true, "substitutes shiba dark --calico-surface");
    assert.equal(darkPrep.svgHtml.includes("--calico-"), false, "zero unresolved --calico-* vars in dark mode");
    const canvasXml = darkPrep.toCanvasXml(320, 140, 2);
    assert.equal(canvasXml.includes('width="640"') && canvasXml.includes('height="280"'), true, "Canvas SVG serialization sets explicit 2x numeric width/height for Safari Retina");

    // Pure-script SVG with zero drawable shapes degrades safely to null
    assert.equal(sanitizeAndThemeSvg("<svg><script>alert(1)</script></svg>", pal, false), null, "SVG with zero surviving shapes degrades cleanly to null");

    // Canvas Image data-URL drawing, Safari sync ClipboardItem with SVG, error fallback, taint-probe fallback, and redaction
    const svgMsg = { id: "svg-1", role: "calico", at: "2026-12-08T09:10:00.000Z", text: "图表如下：\n\n" + FENCE + "svg\n" + hostileAndThemedSvg + "\n" + FENCE };
    const svgEnvOk = createShareEnv({ lang: "zh", theme: "light", coat: "border-calico", mockImageMode: "ok" });
    svgEnvOk.api.init({
      getContext: () => ({ target: svgMsg, entries: [svgMsg], assistantName: "Calico" }),
      toast: (msg, tone) => svgEnvOk.toasts.push({ msg, tone }),
    });
    const svgBundle = svgEnvOk.api._test.resolveContextBundle({ target: svgMsg, entries: [svgMsg] });
    const svgModel = svgEnvOk.api._test.buildRenderModel(svgBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: true, redactedIds: new Set(),
    });
    const svgDom = svgEnvOk.api._test.buildDomCardHtml(svgModel);
    assert.equal(svgDom.includes('class="sc-svg-card ') && svgDom.includes("<svg "), true, "DOM preview renders inline sanitized SVG inside .sc-svg-card");
    assert.equal(svgDom.includes("<script") || svgDom.includes("evil.test"), false, "DOM SVG preview contains zero scripts or external URLs");
    const svgHasMascotImg = (cls) => new RegExp('class="[^"]*\\b' + cls + '\\b[^"]*"[^>]*>[\\s\\S]{0,240}?<img\\b[^>]*\\ssrc="icon\\.svg"').test(svgDom);
    assert.equal(svgHasMascotImg("sc-ai-avatar"), true, "DOM preview renders .sc-ai-avatar img from trusted same-origin icon.svg");
    assert.equal(svgHasMascotImg("sc-colophon-emblem"), true, "DOM preview renders .sc-colophon-emblem img from trusted same-origin icon.svg");

    svgEnvOk.canvasDrawLogs.length = 0;
    const svgRendered = svgEnvOk.api._test.renderShareCanvas(svgModel);
    assert.equal(Boolean(svgRendered.ready && typeof svgRendered.ready.then === "function"), true, "Canvas render returns ready Promise when loading uncached SVG Image");
    await svgRendered.ready;
    // Order-independent: exactly one shared icon.svg load for both marks + exactly one sanitized chart data URL, nothing else
    const svgDataUrlPrefix = "data:image/svg+xml;charset=utf-8,";
    const svgOkLoads = svgEnvOk.imageLoads.map(String);
    const svgIconLoads = svgOkLoads.filter((u) => u === "icon.svg");
    const svgChartLoads = svgOkLoads.filter((u) => u.startsWith(svgDataUrlPrefix));
    assert.equal(svgIconLoads.length, 1, "byline + stamp mascots share exactly one cached same-origin icon.svg load");
    assert.equal(svgChartLoads.length, 1, "chart SVG loads exactly once via safe UTF-8 data URL");
    assert.equal(svgOkLoads.filter((u) => u !== "icon.svg" && !u.startsWith(svgDataUrlPrefix)).length, 0, "no image URLs load beyond icon.svg and the sanitized SVG data URL");
    const svgChartUrl = svgChartLoads.length ? svgChartLoads[0] : "";
    const svgChartXml = (() => { try { return decodeURIComponent(svgChartUrl.slice(svgDataUrlPrefix.length)); } catch (_) { return svgChartUrl; } })();
    assert.equal(svgChartXml.includes("<script") || svgChartXml.includes("evil.test") || svgChartUrl.includes("evil.test"), false, "chart data URL carries only sanitized SVG (no scripts or external URLs)");

    const svgDrawSrc = (d) => String((d && d.src) || "");
    const mainSvgLog = svgEnvOk.canvasDrawLogs.find((l) => l.scales.length > 0 && l.drawImages.some((d) => svgChartUrl && svgDrawSrc(d) === svgChartUrl));
    assert.equal(Boolean(mainSvgLog), true, "draws decoded sanitized SVG chart Image onto main card Canvas");
    const svgMainDraws = mainSvgLog ? mainSvgLog.drawImages : [];
    const svgChartDraw = svgMainDraws.find((d) => svgDrawSrc(d) === svgChartUrl);
    assert.equal(Boolean(svgChartDraw) && svgChartDraw.w > 0 && svgChartDraw.h > 0, true, "chart drawImage has positive width/height");
    const svgIconDraws = svgMainDraws.filter((d) => svgDrawSrc(d) === "icon.svg");
    const svgMascotBox = (d, px) => d.w === px && d.h === px && Number.isFinite(d.x) && Number.isFinite(d.y);
    assert.equal(svgIconDraws.length, 2, "main canvas paints exactly two mascot draws (byline + stamp) from the shared icon Image");
    assert.equal(svgIconDraws.some((d) => svgMascotBox(d, 18)), true, "byline mascot drawn at 18x18");
    assert.equal(svgIconDraws.some((d) => svgMascotBox(d, 22)), true, "stamp mascot drawn at 22x22");
    assert.equal(svgMainDraws.every((d) => svgDrawSrc(d) === "icon.svg" || svgDrawSrc(d) === svgChartUrl), true, "main canvas draws only the sanitized chart and trusted icon.svg");

    // Safari sync ClipboardItem still fires synchronously even when SVG is present
    svgEnvOk.api._test.svgImageCache.clear();
    svgEnvOk.api.open("svg-1");
    svgEnvOk.setPendingBlobAsync(true);
    svgEnvOk.clipboardCalls.length = 0;
    assert.equal(svgEnvOk.api.copyImage(), true, "copyImage with SVG returns true synchronously");
    assert.equal(svgEnvOk.clipboardCalls.length, 1, "clipboard.write called synchronously before SVG Image/toBlob settle");
    assert.equal(svgEnvOk.clipboardCalls[0].hasPngType && svgEnvOk.clipboardCalls[0].hasPromiseValue, true, "ClipboardItem wraps async SVG->PNG Promise<Blob>");
    await Promise.resolve();
    await Promise.resolve();
    svgEnvOk.flushBlobCallbacks();

    // Error & taint-probe fallbacks draw clean placeholder without throwing or tainting main canvas
    for (const badMode of ["error", "taint"]) {
      const badEnv = createShareEnv({ lang: "zh", mockImageMode: badMode });
      const bBundle = badEnv.api._test.resolveContextBundle({ target: svgMsg, entries: [svgMsg] });
      const bModel = badEnv.api._test.buildRenderModel(bBundle, {
        contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
      });
      badEnv.canvasDrawLogs.length = 0;
      const bRes = badEnv.api._test.renderShareCanvas(bModel);
      if (bRes.ready) await bRes.ready;
      const cardLog = badEnv.canvasDrawLogs.find((l) => l.scales.length > 0);
      assert.equal(cardLog.drawImages.length, 0, badMode + " mode never calls drawImage on main card canvas");
      assert.equal(cardLog.texts.some((t) => t.includes("SVG 图表")), true, badMode + " mode draws safe SVG placeholder fallback");
    }

    // Redacted SVG block never loads its payload Image or paints SVG; only the trusted mascot may load/draw
    const redSvgEnv = createShareEnv({ lang: "zh", mockImageMode: "ok" });
    const rBundle = redSvgEnv.api._test.resolveContextBundle({ target: svgMsg, entries: [svgMsg] });
    const svgBlk = redSvgEnv.api._test.parseMessageBlocks(svgMsg, "msvg-1").find((b) => b.type === "svg");
    const rModel = redSvgEnv.api._test.buildRenderModel(rBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set([svgBlk.rid]),
    });
    redSvgEnv.canvasDrawLogs.length = 0;
    const rRes = redSvgEnv.api._test.renderShareCanvas(rModel);
    if (rRes.ready) await rRes.ready;
    const redLoads = redSvgEnv.imageLoads.map(String);
    assert.equal(redLoads.filter((u) => u.startsWith("data:")).length, 0, "redacted SVG never initiates a data-URL Image decode");
    assert.equal(redLoads.every((u) => u === "icon.svg"), true, "redacted card loads only trusted icon.svg, never private payload image URLs");
    assert.equal(redLoads.length <= 1, true, "mascot icon.svg loads at most once (shared cached Image)");
    if (redLoads.length === 0) assert.equal(rRes.ready, null, "with no mascot load, redacted SVG never initiates async Image decode");
    const redDraws = redSvgEnv.canvasDrawLogs.reduce((acc, l) => acc.concat(l.drawImages), []);
    assert.equal(redDraws.every((d) => svgDrawSrc(d) === "icon.svg"), true, "redacted card paints no SVG chart Image, only the trusted mascot");
  }

  // ─── 7e. Plan A Native HD Card: Calico native colors, 3x HD, 760px width, micro-rounded UI, amber WARNING & WCAG >=4.5:1 ───
  {
    assert.equal(shareCss.includes(".sc-q-seal {") && shareCss.includes("border-radius: 6px;"), true, "share-card.css styles micro-rounded neutral .sc-q-seal");
    assert.equal(shareCss.includes(".sc-callout.is-warning { border-left-color: var(--sc-attn); }"), true, "CSS WARNING callout uses amber --sc-attn");
    assert.equal(shareCss.includes(".sc-callout.is-warning .sc-callout-head { color: var(--sc-attn); }"), true, "CSS WARNING callout head uses amber --sc-attn");
    assert.equal(shareCss.includes(".sc-pullquote {"), true, "share-card.css styles short-quote .sc-pullquote monograph mode");
    const scCardStart = shareCss.indexOf(".sc-card {");
    const scCardBlock = shareCss.slice(scCardStart, shareCss.indexOf("}", scCardStart) + 1);
    assert.equal(scCardBlock.includes("border-radius: 10px;"), true, ".sc-card uses restrained 10px micro-rounded corners");
    const pngImgStart = shareCss.indexOf(".sc-png-img {");
    const pngImgBlock = shareCss.slice(pngImgStart, shareCss.indexOf("}", pngImgStart) + 1);
    assert.equal(pngImgBlock.includes("border: 0;") && pngImgBlock.includes("outline: 1px solid var(--sc-line);"), true, ".sc-png-img uses border:0 + outline to prevent border-box resampling blur");

    const env = createShareEnv({ lang: "zh", theme: "light", coat: "border-calico" });
    const {
      resolveContextBundle, buildRenderModel, buildDomCardHtml,
      layoutCardCanvas, renderShareCanvas, resolvePalette, PALETTE_PRESETS, roundRectPath,
    } = env.api._test;
    const lightPal = resolvePalette();
    const mCtx = env.ctx.document.createElement("canvas").getContext("2d");
    assert.equal(lightPal.cardBg, "#ffffff", "border-calico light uses Calico pure white #ffffff");
    assert.equal(lightPal.accent, "#111111", "border-calico light uses Calico ink #111111");

    const BT = "\x60";
    const FENCE = BT + BT + BT;
    const qaUser = { id: "u-qa", role: "user", at: "2026-12-12T06:22:00.000Z", text: "帮我看下网关 P99 突然飙到 480ms 是什么原因？" };
    const qaReply = {
      id: "c-qa", role: "calico", at: "2026-12-12T06:23:00.000Z", re: { entry: "u-qa" },
      text: [
        "已定位根因：连接池耗尽触发了短连接重试风暴。",
        "",
        FENCE + "steps",
        "[x] 定位退化 | 捕获短连接风暴",
        "[~] 调大连接池 | 扩容至 256",
        FENCE,
        "",
        "> [!WARNING] 切换前核对连接上限",
        "> 同步确认上游 max_conns 配置。",
      ].join("\n"),
    };
    const qaBundle = resolveContextBundle({ target: qaReply, entries: [qaUser, qaReply], topic: "排查网关 P99 延迟", assistantName: "Calico" });
    const qaModel = buildRenderModel(qaBundle, {
      contextMode: "with-q", showEyebrow: true, hideUser: false, sanitize: false, showStamp: true, redactedIds: new Set(),
    });
    assert.equal(qaModel.shortMode, false, "Q&A conversation does not enter short pullquote mode");
    assert.equal(qaModel.eyebrowMeta.includes("已连选"), false, "masthead dateline never leaks 已连选 N 条");
    assert.equal(qaModel.eyebrowMeta.endsWith("· 问答"), true, "ZH Q&A masthead dateline ends with · 问答");

    const qaLayout = layoutCardCanvas(mCtx, qaModel, lightPal);
    assert.equal(qaLayout.outerPad, 0, "full-bleed native card has outerPad === 0");
    assert.equal(qaLayout.totalW, 760, "standard logical width is 760px");
    assert.equal(qaLayout.scale, 3, "default export scale is 3x HD");
    assert.equal(qaLayout.ops.some((o) => o.kind === "masthead"), true, "emits single-rule masthead op");
    assert.equal(qaLayout.ops.some((o) => o.kind === "editorial-q"), true, "emits rounded question block op");
    assert.equal(qaLayout.ops.some((o) => o.kind === "broadsheet-byline"), true, "emits 24px avatar byline op");

    env.canvasDrawLogs.length = 0;
    renderShareCanvas(qaModel, lightPal);
    const qaPaint = env.canvasDrawLogs[env.canvasDrawLogs.length - 1];
    const qaText = qaPaint.texts.join("\n");
    assert.equal(qaPaint.rectCalls[0].x === 0 && qaPaint.rectCalls[0].y === 0 && qaPaint.rectCalls[0].w === 760 && qaPaint.rectCalls[0].fillStyle === "#ffffff", true, "first paint op fills full-bleed #ffffff sheet");
    assert.equal(qaPaint.texts.includes("问"), true, "Canvas renders question badge");
    assert.equal(qaPaint.texts.includes("答"), true, "Canvas renders Calico · 答 micro-tag");
    assert.equal(qaText.includes("已连选"), false, "Canvas never renders 已连选 N 条");
    const expectedHHMM = new Date(qaUser.at).toTimeString().slice(0, 5);
    assert.equal(qaPaint.texts.filter((t) => t.includes(expectedHHMM)).length, 1, "timestamp appears once in top masthead dateline");
    assert.equal(Boolean(qaPaint.rectCalls.find((rc) => rc.w === 3 && rc.fillStyle === lightPal.attn)), true, "WARNING callout draws amber left bar");
    assert.equal(qaText.includes(" ："), false, "steps block never emits stray space before colon");
    assert.equal(qaText.includes("：捕获短连接风暴"), true, "steps block joins title and note directly with colon");

    env.docEl.dataset.theme = "dark";
    const darkPal = resolvePalette();
    assert.equal(darkPal.cardBg, "#111113", "border-calico dark uses #111113");
    assert.equal(darkPal.bg2 !== darkPal.cardBg && darkPal.tableHead !== darkPal.cardBg && darkPal.codeHead !== darkPal.codeBg, true, "dark mode lifts surfaces above cardBg");
    assert.equal(darkPal.qrBg, "#f7f7f6", "dark mode QR uses soft pure-white inner pad #f7f7f6");
    env.canvasDrawLogs.length = 0;
    renderShareCanvas(qaModel, darkPal);
    const darkPaint = env.canvasDrawLogs[env.canvasDrawLogs.length - 1];
    assert.equal(darkPaint.rectCalls[0].fillStyle === "#111113", true, "dark card fills full-bleed #111113");
    assert.equal(Boolean(darkPaint.rectCalls.find((rc) => rc.w === 3 && rc.fillStyle === darkPal.attn)), true, "dark WARNING callout uses warm amber pal.attn");
    env.docEl.dataset.theme = "light";

    // 4) Short quote automatic monograph pull-quote mode (20.5px/36px, 84% measure, golden-ratio breath, attribution)
    const shortEntry = { id: "s-quote", role: "calico", at: "2026-12-12T01:40:00.000Z", text: "好的工具不应该把复杂性伪装成配置项交给用户，而应该把判断留在系统里，把安静还给界面。" };
    const sqBundle = resolveContextBundle({ target: shortEntry, entries: [shortEntry], topic: "关于架构克制的共识", assistantName: "Calico" });
    const sqModel = buildRenderModel(sqBundle, {
      contextMode: "reply-only", showEyebrow: true, hideUser: false, sanitize: false, showStamp: true, redactedIds: new Set(),
    });
    assert.equal(sqModel.shortMode, true, "single short Calico quote automatically activates shortMode");
    assert.equal(sqModel.eyebrowMeta.endsWith("· 摘录"), true, "short quote masthead ends with · 摘录");
    const sqLayout = layoutCardCanvas(mCtx, sqModel, lightPal);
    const pqOp = sqLayout.ops.find((o) => o.kind === "pullquote");
    assert.equal(Boolean(pqOp), true, "shortMode emits pullquote op");
    assert.equal(pqOp.fs === 20.5 && pqOp.lh === 36, true, "shortMode uses 20.5px/36px monograph typography");
    assert.equal(pqOp.measure, Math.round(sqLayout.innerW * 0.84), "shortMode uses 84% Swiss asymmetrical editorial measure");
    assert.equal(sqLayout.totalH >= 420, true, "shortMode golden-ratio vertical breath avoids flat receipt proportions (h=" + sqLayout.totalH + ")");
    const sqDom = buildDomCardHtml(sqModel, lightPal);
    assert.equal(sqDom.includes('class="sc-pullquote"'), true, "DOM preview renders .sc-pullquote layout in shortMode");

    // Redaction works in BOTH editorial-q and short pullquote modes without leaking text
    const redQModel = buildRenderModel(qaBundle, {
      contextMode: "with-q", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false,
      redactedIds: new Set(["mu-qa-p0"]),
    });
    env.canvasDrawLogs.length = 0;
    renderShareCanvas(redQModel, lightPal);
    const redQText = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
    assert.equal(redQText.includes("480ms"), false, "redacted editorial-q prompt never leaks text to Canvas");
    assert.equal(redQText.includes("REDACTED"), true, "redacted editorial-q renders REDACTED stamp");

    const redSqModel = buildRenderModel(sqBundle, {
      contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false,
      redactedIds: new Set(["ms-quote-b0"]),
    });
    env.canvasDrawLogs.length = 0;
    renderShareCanvas(redSqModel, lightPal);
    const redSqText = env.canvasDrawLogs[env.canvasDrawLogs.length - 1].texts.join("\n");
    assert.equal(redSqText.includes("好的工具"), false, "redacted pullquote never leaks text to Canvas");
    assert.equal(redSqText.includes("REDACTED"), true, "redacted pullquote renders REDACTED stamp");

    // 5) Strict WCAG >= 4.5:1 contrast audit across all 12 calibrated palettes (6 coats x light/dark)
    const hexLum = (hex) => {
      const m = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(hex);
      assert.equal(Boolean(m), true, "valid 6-digit hex: " + hex);
      const ch = [1, 2, 3].map((i) => {
        const v = parseInt(m[i], 16) / 255;
        return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4);
      });
      return 0.2126 * ch[0] + 0.7152 * ch[1] + 0.0722 * ch[2];
    };
    const contrastOf = (a, b) => {
      const l1 = hexLum(a), l2 = hexLum(b);
      return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
    };
    for (const [coatName, pair] of Object.entries(PALETTE_PRESETS)) {
      for (const [themeName, p] of Object.entries(pair)) {
        for (const [lbl, fg, bg] of [
          ["fg/cardBg", p.fg, p.cardBg],
          ["fg2/cardBg", p.fg2, p.cardBg],
          ["fg3/cardBg", p.fg3, p.cardBg],
          ["fg2/tableHead", p.fg2, p.tableHead],
          ["fg3/bg2", p.fg3, p.bg2],
          ["accent/cardBg", p.accent, p.cardBg],
          ["ok/cardBg", p.ok, p.cardBg],
          ["attn/bg2", p.attn, p.bg2],
          ["danger/bg2", p.danger, p.bg2],
          ["codeFg/codeBg", p.codeFg, p.codeBg],
          ["codeLn/codeBg", p.codeLn, p.codeBg],
          ["redactFg/redactBg", p.redactFg, p.redactBg],
          ["qrFg/qrBg", p.qrFg, p.qrBg],
        ]) {
          const r = contrastOf(fg, bg);
          assert.equal(r >= 4.5, true, coatName + "/" + themeName + " " + lbl + " must meet WCAG AA >=4.5:1 (got " + r.toFixed(2) + ")");
        }
      }
    }

    // 6) roundRectPath proportional CSS clamping on tiny boxes prevents corner overlap
    const tinyCv = env.ctx.document.createElement("canvas");
    const tinyCtx = tinyCv.getContext("2d");
    roundRectPath(tinyCtx, 0, 0, 20, 20, [16, 16, 4, 16]);
    assert.equal(tinyCv._ops.paths.length, 1, "roundRectPath closes path cleanly");
    assert.equal(tinyCv._ops.paths[0].arcTos.map((a) => a.r).join(","), "10,2.5,10,10", "roundRectPath scales overlapping radii proportionally per CSS spec (20/32 = 0.625)");
  }

  // ─── 8. Public-repo hygiene: zero external CDN links or unexpected URLs in share card assets ───
  const allowedShareUrls = new Set([
    "https://github.com/bibibox/calico",
    "http://www.w3.org/2000/svg",
    "http://www.w3.org/1999/xlink",
  ]);
  const urlsInJs = shareSrc.match(/https?:\/\/[^\s"'\x60)]+/g) || [];
  assert.equal(urlsInJs.every((u) => allowedShareUrls.has(u)), true, "share-card.js references only the public repo URL and W3C XML namespace URIs: " + JSON.stringify(urlsInJs));
  const urlsInCss = shareCss.match(/https?:\/\/[^\s"'\x60)]+/g) || [];
  assert.equal(urlsInCss.length, 0, "share-card.css contains zero external URLs / CDNs");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	if out, err := runNodeScript(t, "", script, appJSPath, threadJSPath); err != nil {
		t.Fatalf("share card unit tests failed: %v\n%s", err, string(out))
	}
}

func TestShareCardMetricsOverflowAndWrapping(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const shareSrc = fs.readFileSync(path.join(process.cwd(), "share-card.js"), "utf8");
const shareCss = fs.readFileSync(path.join(process.cwd(), "share-card.css"), "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");

// 1) CSS static contracts for DOM preview (.sc-metrics)
assert.equal(shareCss.includes(".sc-metrics {") && shareCss.includes("container-type: inline-size;"), true, ".sc-metrics establishes inline-size container query context");
assert.equal(shareCss.includes('.sc-metrics[data-cols="2"] .sc-metric:nth-child(2n + 1)') && shareCss.includes('.sc-metrics[data-cols="3"] .sc-metric:nth-child(3n + 1)'), true, ".sc-metrics clears left divider & start padding on row-start cells");
assert.equal(shareCss.includes("@container (max-width: 440px)") && shareCss.includes("@container (max-width: 280px)"), true, ".sc-metrics adapts grid columns on narrow containers");
for (const cls of [".sc-metric-label {", ".sc-metric-val {", ".sc-metric-delta {"]) {
  const idx = shareCss.indexOf(cls);
  assert.equal(idx >= 0, true, "share-card.css defines " + cls);
  const blk = shareCss.slice(idx, shareCss.indexOf("}", idx) + 1);
  assert.equal(blk.includes("overflow-wrap: anywhere;"), true, cls + " enforces overflow-wrap: anywhere");
}

// 2) Lightweight font-size-aware Canvas 2D sandbox for share-card.js
const canvasDrawLogs = [];
function makeFontAwareCanvas() {
  const ops = { texts: [], textCalls: [], strokes: [] };
  canvasDrawLogs.push(ops);
  let curSeg = null;
  const ctx2d = {
    font: "", fillStyle: "", strokeStyle: "", lineWidth: 1, globalAlpha: 1,
    textAlign: "left", textBaseline: "alphabetic",
    shadowColor: "", shadowBlur: 0, shadowOffsetY: 0,
    save() {}, restore() {}, translate() {}, scale() {},
    beginPath() { curSeg = []; },
    closePath() {},
    moveTo(x, y) { if (curSeg) curSeg.push(["M", x, y]); },
    lineTo(x, y) { if (curSeg) curSeg.push(["L", x, y]); },
    arcTo() {}, arc() {}, clip() {}, setLineDash() {},
    fill() {},
    stroke() { if (curSeg && curSeg.length >= 2) ops.strokes.push({ segs: curSeg, strokeStyle: this.strokeStyle, alpha: this.globalAlpha }); },
    fillRect() {},
    fillText(str, x, y) {
      ops.texts.push(String(str));
      ops.textCalls.push({ text: String(str), x, y, align: this.textAlign, font: this.font });
    },
    measureText(str) {
      const fsMatch = String(this.font || "").match(/(\d+(?:\.\d+)?)px/);
      const fs = fsMatch ? parseFloat(fsMatch[1]) : 13.5;
      const boldBoost = /\b(?:600|650|700|bold)\b/.test(String(this.font || "")) ? 1.05 : 1;
      let w = 0;
      for (const ch of String(str || "")) {
        if (ch === " " || ch === "\t") w += fs * 0.30;
        else if (/[\u2e80-\uffff]/.test(ch)) w += fs * 1.0 * boldBoost;
        else w += fs * 0.58 * boldBoost;
      }
      return { width: w };
    },
  };
  return {
    width: 0, height: 0,
    getContext(kind) { return kind === "2d" ? ctx2d : null; },
    toDataURL() { return "data:image/png;base64,AA=="; },
  };
}

const docEl = { lang: "zh-CN", dataset: { theme: "light", coat: "border-calico", font: "sans" }, getAttribute: () => "zh-CN", setAttribute() {} };
const ctx = {
  Math, Number, String, Boolean, Object, Array, Set, Map, Uint8Array, Promise, Date, RegExp, Error,
  TextEncoder, encodeURIComponent, decodeURIComponent,
  setTimeout: () => 1, clearTimeout() {},
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  localStorage: { getItem: () => null, setItem() {} },
  addEventListener() {}, dispatchEvent() {},
  document: {
    documentElement: docEl,
    body: { appendChild() {} },
    querySelector: () => null,
    querySelectorAll: () => [],
    createElement(tag) { return String(tag).toLowerCase() === "canvas" ? makeFontAwareCanvas() : { style: {}, dataset: {} }; },
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInNewContext(shareSrc, ctx, { filename: "web/share-card.js" });

const { resolveContextBundle, buildRenderModel, buildDomCardHtml, layoutCardCanvas, renderShareCanvas, resolvePalette, wrapMetricLines } = ctx.__calicoShareCard._test;
const pal = resolvePalette();
const mCtx = ctx.document.createElement("canvas").getContext("2d");

// 3) Direct unit checks on wrapMetricLines: natural slash/unit breaks + hard width cap on unbroken tokens
const wrapFont16 = "650 16px " + pal.bodyFont;
const zhCompound = wrapMetricLines(mCtx, "1,234.5 万篇 / 98.7 TB", 150, wrapFont16, { bindUnits: true, bindSlashes: true });
assert.equal(zhCompound.length, 2, "wraps compound CJK/unit metric cleanly onto 2 lines: " + JSON.stringify(zhCompound));
assert.equal(zhCompound[0], "1,234.5 万篇 /", "keeps number+CJK unit+slash intact on line 1");
assert.equal(zhCompound[1], "98.7 TB", "keeps trailing number+unit intact on line 2");

const enCompound = wrapMetricLines(mCtx, "407.3K items / 40.1 TB", 150, wrapFont16, { bindUnits: true, bindSlashes: true });
assert.equal(enCompound.length, 2, "wraps compound EN/unit metric cleanly onto 2 lines: " + JSON.stringify(enCompound));
assert.equal(enCompound[0], "407.3K items /", "keeps EN number+unit+slash intact on line 1");
assert.equal(enCompound[1], "40.1 TB", "keeps EN trailing number+unit intact on line 2");

const unbrokenRaw = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789";
const unbrokenLines = wrapMetricLines(mCtx, unbrokenRaw, 120, wrapFont16, { bindUnits: true, bindSlashes: true });
assert.equal(unbrokenLines.length >= 3, true, "breaks long no-space string into multiple bounded lines");
assert.equal(unbrokenLines.join(""), unbrokenRaw, "unbroken wrap preserves every character without truncation");
mCtx.font = wrapFont16;
for (const ln of unbrokenLines) {
  assert.equal(mCtx.measureText(ln).width <= 120.5, true, "every wrapped unbroken line stays <= maxW (" + ln + ")");
}

const BT = "\x60";
const FENCE = BT + BT + BT;

// 4) 3-col long value + long deltas + unbroken token: zero cross-column overflow & dynamic height
const m3Text = [
  FENCE + "metrics",
  "总样本量 | 1,234.5 万篇 / 98.7 TB | 11-13 入库完成，周期已满 20 工作日并完成全量复核",
  "构建标识 | RELEASE_CANDIDATE_20261210_998877 | checksum verified cleanly across all shards",
  "基线档位 | $39.71 万 | 差额 $6.11 万（未含非中英额外扣减与复核项）",
  FENCE,
].join("\n");
const m3Entry = { id: "m-3col", role: "calico", at: "2026-12-10T06:25:00.000Z", text: m3Text };
const m3Bundle = resolveContextBundle({ target: m3Entry, entries: [m3Entry] });
const m3Model = buildRenderModel(m3Bundle, {
  contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
});
const m3Dom = buildDomCardHtml(m3Model);
assert.equal(m3Dom.includes('data-cols="3"') && m3Dom.includes("--sc-mcols:3"), true, "DOM 3-col metrics emits data-cols=3");

const m3Layout = layoutCardCanvas(mCtx, m3Model, pal);
const m3Op = m3Layout.ops.find((o) => o.kind === "metrics");
assert.equal(Boolean(m3Op), true, "layoutCardCanvas emits metrics op");
assert.equal(m3Op.cols, 3, "3 items use 3 columns");
assert.equal(m3Op.rows.length, 1, "3 items occupy 1 row");
const row0 = m3Op.rows[0];
assert.equal(row0.h > 74, true, "row height expands dynamically beyond legacy 74px when values/deltas wrap (got " + row0.h + ")");
assert.equal(row0.dividerBottom > 74 - 12, true, "vertical divider height adapts to expanded row height");

const [c0, c1, c2] = row0.cells;
assert.equal(c0.padLeft === 0 && c0.padRight >= 14, true, "col 0 leaves >=14px breathing room before divider");
assert.equal(c1.padLeft >= 14 && c1.padRight >= 14, true, "middle col leaves >=14px padding on both sides");
assert.equal(c2.padLeft >= 14 && c2.padRight === 0, true, "last col leaves >=14px after divider and aligns flush right");
assert.equal(c0.valueLines.length >= 2 || c0.valueSize < 24, true, "long compound value scales down or wraps instead of overflowing");
assert.equal(c1.valueLines.length >= 2, true, "long unbroken token wraps safely across multiple lines");
assert.equal(c2.valueSize, 24, "short metric value preserves full 24px Swiss editorial numeral hierarchy");
assert.equal(c0.deltaLines.length >= 2 && c2.deltaLines.length >= 2, true, "long deltas wrap cleanly inside column width");

canvasDrawLogs.length = 0;
renderShareCanvas(m3Model, pal);
const m3Paint = canvasDrawLogs[canvasDrawLogs.length - 1];
const baseX = m3Layout.outerPad + m3Layout.padX;
for (const cell of row0.cells) {
  const colLeft = baseX + cell.xOff;
  const colRight = colLeft + cell.cellMaxW;
  const nextDividerX = cell.col < m3Op.cols - 1 ? baseX + (cell.col + 1) * m3Op.colW : baseX + m3Op.availW;
  assert.equal(nextDividerX - colRight >= (cell.col < m3Op.cols - 1 ? 14 : 0) - 1e-6, true, "cell content box keeps >=14px clearance from right divider");
  const allLines = [
    ...cell.labelLines.map((t) => ({ t })),
    ...cell.valueLines.map((t) => ({ t })),
    ...cell.deltaLines.map((t) => ({ t })),
  ];
  for (const item of allLines) {
    const call = m3Paint.textCalls.find((tc) => tc.text === item.t && Math.abs(tc.x - colLeft) < 1e-6);
    assert.equal(Boolean(call), true, "Canvas draws wrapped metrics line inside expected column: " + item.t);
    mCtx.font = call.font;
    const measured = mCtx.measureText(call.text).width;
    assert.equal(call.x + measured <= colRight + 0.5, true, "line width stays strictly inside cellMaxW (text=" + call.text + ", right=" + (call.x + measured).toFixed(1) + ", limit=" + colRight.toFixed(1) + ")");
  }
  const labelLastY = cell.labelY + (cell.labelLines.length - 1) * 15;
  const valLastY = cell.valueY + (cell.valueLines.length - 1) * cell.valueLineH;
  assert.equal(cell.valueY > labelLastY + 8, true, "value baseline clears wrapped label cleanly");
  if (cell.deltaLines.length > 0) {
    assert.equal(cell.deltaY > valLastY + 8, true, "delta baseline clears wrapped value cleanly");
    assert.equal(cell.deltaY + (cell.deltaLines.length - 1) * 15 < row0.h, true, "last delta line fits cleanly above row bottom");
  }
}

// 5) Single-line gentle font-size step-down (24 -> 22/20/18/16/15) before wrapping
const stepText = [
  FENCE + "metrics",
  "Throughput | 407.3K items / 40.1 TB | steady",
  "Errors | 0 | clean",
  "Latency | 42 ms | fast",
  FENCE,
].join("\n");
const stepEntry = { id: "m-step", role: "calico", at: "2026-12-10T06:26:00.000Z", text: stepText };
const stepBundle = resolveContextBundle({ target: stepEntry, entries: [stepEntry] });
const stepModel = buildRenderModel(stepBundle, {
  contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
});
const stepOp = layoutCardCanvas(mCtx, stepModel, pal).ops.find((o) => o.kind === "metrics");
const stepC0 = stepOp.rows[0].cells[0];
assert.equal(stepC0.valueLines.length === 1 && stepC0.valueSize >= 15 && stepC0.valueSize < 24, true, "moderately long value steps down gently (22/20/18/16/15px) on 1 line before wrapping (got size=" + stepC0.valueSize + ", lines=" + stepC0.valueLines.length + ")");

// 6) 4-item single-row 4-col grid at >=688px innerW (+ 2x2 narrow fallback) & 5-item 3-col (2 rows)
const m4Text = [
  FENCE + "metrics",
  "首屏包体积 | 840 KiB | -34.2%",
  "FCP 耗时 | 410 ms | -185 ms",
  "主线程阻塞 | 38 ms | -61%",
  "离线命中 | 98.4% | +6.1%",
  FENCE,
].join("\n");
const m4Entry = { id: "m-4col", role: "calico", at: "2026-12-10T06:27:00.000Z", text: m4Text };
const m4Bundle = resolveContextBundle({ target: m4Entry, entries: [m4Entry] });
const m4Model = buildRenderModel(m4Bundle, {
  contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
});
assert.equal(buildDomCardHtml(m4Model).includes('data-cols="4"'), true, "DOM 4-item metrics emits data-cols=4 for single-row 4-col strip");
const m4Op = layoutCardCanvas(mCtx, m4Model, pal).ops.find((o) => o.kind === "metrics");
assert.equal(m4Op.cols, 4, "4 items lay out on a single 4-col row at 688px inner width");
assert.equal(m4Op.rows.length, 1, "4 items occupy 1 compact row");
assert.equal(m4Op.rows[0].cells.length, 4, "all 4 cells sit side by side on row 1");
assert.equal(m4Op.rows[0].cells[0].tone, "", "'-34.2%' delta uses neutral tone (not red)");
assert.equal(m4Op.rows[0].cells[3].tone, "pos", "'+6.1%' delta uses positive tone");

// Nested inside <details> (availW = 670 < 688), 4-item metrics gracefully folds back to 2x2
const m4NestedText = "<details><summary>展开</summary>\n\n" + m4Text + "\n</details>";
const m4NestedEntry = { id: "m-4col-det", role: "calico", at: "2026-12-10T06:27:30.000Z", text: m4NestedText };
const m4NestedBundle = resolveContextBundle({ target: m4NestedEntry, entries: [m4NestedEntry] });
const m4NestedModel = buildRenderModel(m4NestedBundle, {
  contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
});
const m4NestedDetOp = layoutCardCanvas(mCtx, m4NestedModel, pal).ops.find((o) => o.kind === "details");
const m4NestedOp = m4NestedDetOp.children.find((o) => o.kind === "metrics");
assert.equal(m4NestedOp.cols === 2 && m4NestedOp.rows.length === 2, true, "4-item metrics folds cleanly to 2x2 when availW < 688");
assert.equal(m4NestedOp.rows[0].sepY !== null && m4NestedOp.rows[1].sepY === null, true, "draws row separator only between rows");
assert.equal(m4NestedOp.rows[1].cells[0].col === 0 && m4NestedOp.rows[1].cells[0].xOff === 0, true, "row 2 col 1 starts flush-left with zero stray divider");

const m5Text = [
  FENCE + "metrics",
  "A | 100 | +1%",
  "B | 200 | +2%",
  "C | 300 | +3%",
  "D | 400 | +4%",
  "E | 500 | +5%",
  FENCE,
].join("\n");
const m5Entry = { id: "m-5col", role: "calico", at: "2026-12-10T06:28:00.000Z", text: m5Text };
const m5Bundle = resolveContextBundle({ target: m5Entry, entries: [m5Entry] });
const m5Model = buildRenderModel(m5Bundle, {
  contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
});
const m5Op = layoutCardCanvas(mCtx, m5Model, pal).ops.find((o) => o.kind === "metrics");
assert.equal(m5Op.cols === 3 && m5Op.rows.length === 2, true, "5 items form 2 rows of 3 cols");
assert.equal(m5Op.rows[0].cells.length === 3 && m5Op.rows[1].cells.length === 2, true, "row 2 of 5-item grid renders only 2 populated cells without orphan 3rd divider");
`

	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("share card metrics overflow tests failed: %v\n%s", err, string(out))
	}
}

func TestShareCardPlanANativeHDAndWide(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const shareSrc = fs.readFileSync(path.join(process.cwd(), "share-card.js"), "utf8");
const shareCss = fs.readFileSync(path.join(process.cwd(), "share-card.css"), "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");

// 1) Static CSS/HTML contracts for Plan A
assert.equal(shareCss.includes(".sc-turn-user {") && shareCss.includes("border-radius: 10px;") && shareCss.includes("background: var(--sc-q-bg);"), true, "question section renders as soft micro-gray rounded block");
const pngImgStart = shareCss.indexOf(".sc-png-img {");
const pngImgBlock = shareCss.slice(pngImgStart, shareCss.indexOf("}", pngImgStart) + 1);
assert.equal(pngImgBlock.includes("border: 0;") && pngImgBlock.includes("outline: 1px solid var(--sc-line);") && pngImgBlock.includes("box-sizing: content-box;"), true, ".sc-png-img fixes 2px border-box blur");
const pngMetaStart = shareCss.indexOf(".sc-png-meta {");
const pngMetaBlock = shareCss.slice(pngMetaStart, shareCss.indexOf("}", pngMetaStart) + 1);
assert.equal(pngMetaBlock.includes("position: sticky"), false, ".sc-png-meta no longer overlays preview scroll");
assert.equal(shareSrc.includes('<span class="sc-png-meta" id="sc-png-meta">—</span>'), true, "modal footer hosts #sc-png-meta");
assert.equal(shareSrc.includes('"share.optHideUser": "隐藏时间"') && shareSrc.includes('"share.optHideUser": "Hide timestamp"'), true, "toggle copy accurately reads Hide timestamp");
assert.equal(shareSrc.includes("share.anonUser") || shareSrc.includes("userLabel"), false, "dead userLabel/anonUser code removed");

// 2) Lightweight modal + Canvas sandbox
function makeClassList(el) {
  const s = new Set();
  const sync = () => { el._cls = [...s].join(" "); };
  return {
    add: (...cs) => { cs.forEach((c) => c && s.add(c)); sync(); },
    remove: (...cs) => { cs.forEach((c) => s.delete(c)); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !s.has(c) : !!f; if (on) s.add(c); else s.delete(c); sync(); return on; },
    contains: (c) => s.has(c),
  };
}
function makeNode(tag, id = "") {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    tagName: tag.toUpperCase(), id, children: [], dataset: {}, style: {}, hidden: false, disabled: false, checked: false, open: false, src: "",
    textContent: "", innerHTML: "",
    setAttribute(k, v) {
      attrs.set(k, String(v));
      if (k.startsWith("data-")) {
        const camel = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
        this.dataset[camel] = String(v);
      }
    },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    dispatchEvent(ev) {
      for (const fn of listeners.get(ev.type) || []) fn(ev);
      if (ev.bubbles && this.parentNode) this.parentNode.dispatchEvent(ev);
    },
    appendChild(c) {
      Object.defineProperty(c, "parentNode", { value: this, configurable: true, enumerable: false, writable: true });
      this.children.push(c);
      return c;
    },
    click() { this.dispatchEvent({ type: "click", target: this, bubbles: true, preventDefault() {} }); },
    showModal() { this.open = true; },
    close() { if (!this.open) return; this.open = false; this.dispatchEvent({ type: "close", target: this }); },
    closest(sel) {
      if (sel === "[data-sc-ctx]" && this.dataset.scCtx) return this;
      if (sel === "button[data-sc-width]" && this.tagName === "BUTTON" && this.dataset.scWidth) return this;
      if (sel === "#sc-theme-toggle" && this.id === "sc-theme-toggle") return this;
      return null;
    },
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; },
    querySelectorAll(sel) {
      const out = [];
      const walk = (n) => {
        for (const ch of n.children || []) {
          const hit = (sel.startsWith("#") && ch.id === sel.slice(1))
            || (sel === ".sc-stage" && ch.classList.contains("sc-stage"))
            || (sel === "[data-sc-ctx]" && Boolean(ch.dataset.scCtx))
            || (sel === "[data-sc-width]" && Boolean(ch.dataset.scWidth))
            || (sel.startsWith('[data-sc-width="') && ch.dataset.scWidth === sel.slice(16, -2))
            || (sel.startsWith('[data-sc-ctx="') && ch.dataset.scCtx === sel.slice(14, -2));
          if (hit) out.push(ch);
          walk(ch);
        }
      };
      walk(this);
      return out;
    },
  };
  Object.defineProperty(el, "parentNode", { value: null, configurable: true, enumerable: false, writable: true });
  el.classList = makeClassList(el);
  return el;
}

const modal = makeNode("DIALOG", "share-card-modal");
const byId = new Map([["share-card-modal", modal]]);
for (const [tag, id] of [
  ["SPAN", "sc-theme-pill"], ["BUTTON", "sc-theme-toggle"], ["BUTTON", "sc-modal-close"],
  ["DIV", "sc-stage"], ["DIV", "sc-multi-box"], ["P", "sc-multi-hint"], ["DIV", "sc-multi-list"],
  ["INPUT", "sc-opt-eyebrow"], ["INPUT", "sc-opt-hide-user"], ["INPUT", "sc-opt-sanitize"], ["INPUT", "sc-opt-stamp"],
  ["SPAN", "sc-redact-counter"], ["BUTTON", "sc-redact-reset"], ["SPAN", "sc-stage-tip-text"],
  ["ARTICLE", "sc-live-card"], ["DIV", "sc-png-view"], ["P", "sc-png-notice"], ["IMG", "sc-png-img"],
  ["SPAN", "sc-png-meta"], ["BUTTON", "sc-preview-toggle"], ["BUTTON", "sc-copy-btn"], ["BUTTON", "sc-download-btn"],
]) {
  const n = makeNode(tag, id);
  if (id === "sc-stage") n.classList.add("sc-stage");
  modal.appendChild(n);
  byId.set(id, n);
}
for (const m of ["with-q", "reply-only", "multi"]) {
  const b = makeNode("BUTTON"); b.setAttribute("data-sc-ctx", m); modal.appendChild(b);
}
for (const w of ["standard", "wide"]) {
  const b = makeNode("BUTTON"); b.setAttribute("data-sc-width", w); modal.appendChild(b);
}

const drawLogs = [];
function makeCanvas() {
  const ops = { fillStyles: [], rectCalls: [], texts: [] };
  drawLogs.push(ops);
  const ctx2d = {
    font: "", fillStyle: "", strokeStyle: "", lineWidth: 1, lineCap: "butt", lineJoin: "miter",
    globalAlpha: 1, textAlign: "left", textBaseline: "alphabetic",
    save() {}, restore() {}, translate() {}, scale() {}, rotate() {},
    beginPath() {}, closePath() {}, moveTo() {}, lineTo() {}, arcTo() {}, arc() {}, ellipse() {},
    bezierCurveTo() {}, quadraticCurveTo() {}, clip() {}, stroke() {},
    fill() { ops.fillStyles.push(this.fillStyle); },
    fillRect(x, y, w, h) { ops.fillStyles.push(this.fillStyle); ops.rectCalls.push({ x, y, w, h, fillStyle: this.fillStyle }); },
    fillText(s) { ops.texts.push(String(s)); ops.fillStyles.push(this.fillStyle); },
    measureText(s) {
      let w = 0;
      for (const ch of String(s || "")) w += /[\u2e80-\uffff]/.test(ch) ? 13 : 7;
      return { width: w };
    },
  };
  return {
    width: 0, height: 0,
    getContext: () => ctx2d,
    toBlob: (cb) => Promise.resolve().then(() => cb({ size: 64 * 1024, type: "image/png" })),
    toDataURL: () => "data:image/png;base64,AA==",
  };
}

const docEl = { lang: "zh-CN", dataset: { theme: "dark", coat: "border-calico", font: "sans" }, getAttribute: () => "zh-CN", setAttribute() {} };
const downloads = [];
const ctx = {
  Math, Number, String, Boolean, Object, Array, Set, Map, Uint8Array, Promise, Date, RegExp, Error,
  TextEncoder, encodeURIComponent, decodeURIComponent,
  setTimeout: () => 1, clearTimeout() {},
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0", platform: "Linux" },
  matchMedia: (q) => ({ matches: q.includes("dark") ? docEl.dataset.theme === "dark" : false, addEventListener() {} }),
  localStorage: { getItem: () => null, setItem() {} },
  URL: { createObjectURL: () => "blob:plan-a", revokeObjectURL() {} },
  addEventListener() {}, dispatchEvent() {},
  document: {
    documentElement: docEl,
    body: { appendChild(el) { if (el.tagName === "A") downloads.push(el.download); } },
    querySelector: (s) => (s === "#share-card-modal" ? modal : modal.querySelector(s)),
    querySelectorAll: (s) => modal.querySelectorAll(s),
    createElement: (tag) => {
      if (String(tag).toLowerCase() === "canvas") return makeCanvas();
      const a = makeNode(tag);
      a.click = () => { if (a.tagName === "A") downloads.push(a.download); };
      a.remove = () => {};
      return a;
    },
  },
};
ctx.window = ctx; ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInNewContext(shareSrc, ctx, { filename: "web/share-card.js" });

const SC = ctx.__calicoShareCard;
const T = SC._test;
const mCtx = ctx.document.createElement("canvas").getContext("2d");

// 3) Calico native tokens, scale step-down, non-red '-' metrics, table right->left gutter
const lightPal = T.resolvePalette("light");
const darkPal = T.resolvePalette("dark");
assert.equal(lightPal.cardBg === "#ffffff" && lightPal.bg2 === "#f7f7f6" && lightPal.fg === "#111111" && lightPal.line === "#e9e9e6", true, "border-calico light aligns with Calico native palette");
assert.equal(darkPal.cardBg === "#111113" && darkPal.bg2 === "#151518" && darkPal.fg === "#ededeb" && darkPal.line === "#26262b" && darkPal.qrBg === "#f7f7f6", true, "border-calico dark aligns with Calico native palette + white QR pad");
assert.equal(T.pickSafeExportScale(760, 1200), 3, "standard card exports at 3x HD");
assert.equal(T.pickSafeExportScale(920, 1200), 3, "wide card exports at 3x HD");
assert.equal(T.pickSafeExportScale(760, 3200), 2, "tall card steps cleanly to integer 2x");
assert.equal(T.pickSafeExportScale(760, 6200), 1.75, "a card too tall for 2x keeps what the pixel budget allows");
assert.equal(T.pickSafeExportScale(760, 40000), 1, "never below 1x, where the text can no longer be read");

const metrics = T.parseMetricsBlock("首屏包体积 | 840 KiB | -34.2%\nFCP 耗时 | 410 ms | -185 ms\n离线命中 | 98.4% | +6.1%\n错误率 | 3.2% | +2.1% | danger");
assert.equal(metrics[0].tone === "" && metrics[1].tone === "", true, "'-' deltas default to neutral gray instead of red");
assert.equal(metrics[2].tone === "pos" && metrics[3].tone === "neg", true, "'+' and explicit 'danger' keep semantic tones");

const colPads = T.computeTableColPads(4, ["left", "right", "right", "left"]);
assert.equal(colPads[2].right + colPads[3].left, 36, "right-to-left adjacent columns get 36px separation gutter");

// 4) Go code syntax highlighting + word-boundary wrapping
const goLines = [
  "ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)",
  "if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {",
];
const hlGo = T.tokenizeCodeBlock(goLines, "go");
assert.equal(hlGo[1].some((t) => t.text === "if" && t.cls === "k"), true, "Go keyword highlighted");
assert.equal(hlGo[0].some((t) => t.text === "NotifyContext" && t.cls === "fn"), true, "Go function call highlighted");
assert.equal(hlGo[0].some((t) => t.text === "SIGTERM" && t.cls === "ty"), true, "Go type/const highlighted");
const w0 = T.wrapCodeTokenLine(mCtx, hlGo[0], 450, "400 11.5px monospace").map((l) => l.segs.map((s) => s.text).join(""));
assert.equal(w0.length >= 2 && w0.some((ln) => ln.includes("syscall.SIGTERM")) && w0.every((ln) => !/^\s*,/.test(ln)), true, "syscall.SIGTERM stays intact without leading comma: " + JSON.stringify(w0));
const w1 = T.wrapCodeTokenLine(mCtx, hlGo[1], 450, "400 11.5px monospace").map((l) => l.segs.map((s) => s.text).join(""));
assert.equal(w1.some((ln) => ln.includes("http.ErrServerClosed")), true, "http.ErrServerClosed stays intact: " + JSON.stringify(w1));

// 5) Interactive modal: temporary light/dark export toggle + 760/920px width switch + zero 0.5px rules
const BT = "\x60";
const FENCE = BT + BT + BT;
const u1 = { id: "u1", role: "user", at: "2026-12-23T02:05:00Z", text: "Go 优雅退出怎么写？" };
const a1 = { id: "a1", role: "calico", at: "2026-12-23T02:06:00Z", re: { entry: "u1" }, text: FENCE + "go\n" + goLines.join("\n") + "\n" + FENCE };
SC.init({ getContext: () => ({ target: a1, entries: [u1, a1], topic: "Go 优雅退出", assistantName: "Calico" }), toast() {} });
assert.equal(SC.open("a1"), true, "opens modal in dark Calico theme");
assert.equal(docEl.dataset.theme, "dark", "global theme is dark");
assert.equal(byId.get("sc-stage").getAttribute("data-sc-theme"), "dark", "stage starts dark");
assert.equal(drawLogs[drawLogs.length - 1].fillStyles.includes(T.HL_PALETTES.dark.k), true, "dark code block uses dark --hl-k highlight");
assert.equal(drawLogs[drawLogs.length - 1].rectCalls.some((rc) => rc.h === 0.5 || rc.w === 0.5), false, "zero blurry 0.5px lines on canvas");

// Toggle export card temporarily to light -> global theme stays dark!
byId.get("sc-theme-toggle").click();
assert.equal(docEl.dataset.theme, "dark", "global Calico theme NEVER mutated");
assert.equal(T.state.themeOverride, "light", "themeOverride switched to light");
assert.equal(byId.get("sc-theme-pill").textContent.includes("浅色"), true, "header pill updates to light");
assert.equal(byId.get("sc-stage").getAttribute("data-sc-theme"), "light", "stage updates to light");
assert.equal(drawLogs[drawLogs.length - 1].rectCalls[0].fillStyle, "#ffffff", "re-rendered canvas uses pure white #ffffff");
assert.equal(drawLogs[drawLogs.length - 1].fillStyles.includes(T.HL_PALETTES.light.k), true, "light code block uses light --hl-k highlight");

// Toggle width to 920px wide
modal.querySelector('[data-sc-width="wide"]').click();
assert.equal(T.state.widthMode, "wide", "widthMode switches to wide");
assert.equal(modal.getAttribute("data-card-width"), "wide", "modal marks data-card-width=wide");
assert.equal(drawLogs[drawLogs.length - 1].rectCalls[0].w, 920, "canvas widens to 920px");

// Close resets temporary override cleanly
SC.close();
assert.equal(T.state.themeOverride, "", "closing modal clears temporary theme override");

// 6) Table column alignment polish: text phrase columns stay left-aligned even with ---:, numeric columns keep right-align, unspecified stay left
const polishTblMd = [
  "| 优化项 | 改动前 | 改动后 | 收益 | 未标对齐数值 |",
  "| :--- | ---: | ---: | ---: | --- |",
  "| 弹窗与导出组件 | 首屏同步加载 | 点击触发懒加载 | -34.2% | 248 KiB |",
  "| 历史消息列表 | 一次性全量挂载 | 视口分片 + 增量补帧 | -185 ms | 620 |",
  "| 静态图标资源 | 多份内联副本 | 统一单色 SVG 符号 | 98.4% | 0 |",
].join("\n");
const ptEntry = { id: "pt1", role: "calico", at: "2026-12-23T02:06:00Z", text: polishTblMd };
const ptBlocks = T.parseMessageBlocks(ptEntry, "pt");
const ptTbl = ptBlocks.find((b) => b.type === "table");
assert.equal(JSON.stringify(ptTbl.aligns), JSON.stringify(["left", "left", "left", "right", "left"]), "text columns normalize to left, explicit ---: numeric stays right, plain --- stays left");
const ptModel = T.buildRenderModel(T.resolveContextBundle({ target: ptEntry, entries: [ptEntry] }), {
  contextMode: "reply-only", showEyebrow: false, hideUser: true, sanitize: false, showStamp: false, redactedIds: new Set(),
});
const ptDom = T.buildDomCardHtml(ptModel, T.resolvePalette("border-calico", "light"));
assert.equal(ptDom.includes("<th>改动前</th>") && ptDom.includes("<th>改动后</th>"), true, "DOM Chinese comparison columns render left-aligned without inline right style");
assert.equal(ptDom.includes('text-align:right">收益</th>'), true, "DOM numeric column preserves right alignment");

// 7) Redact hint bar stays borderless/background-less and reset button starts hidden when 0 redacted
const rbStart = shareCss.indexOf(".sc-redact-bar {");
const rbBlock = shareCss.slice(rbStart, shareCss.indexOf("}", rbStart) + 1);
assert.equal(!rbBlock.includes("border:") && !rbBlock.includes("background:"), true, ".sc-redact-bar has no border or box background");
assert.equal(SC.open("a1"), true, "reopens modal with 0 redactions");
assert.equal(byId.get("sc-redact-reset").hidden, true, "reset button hidden when redactedIds is empty");
assert.equal(byId.get("sc-redact-reset").disabled, true, "reset button disabled when redactedIds is empty");
SC.close();
`

	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("Plan A native HD & wide tests failed: %v\n%s", err, string(out))
	}
}

// The card draws what the chat renders: status tags, metric tones and SVG charts that carry their own themes.
func TestShareCardDrawsChatTagsTonesAndSVGThemes(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const ctx = { TextEncoder, encodeURIComponent, setTimeout, clearTimeout };
ctx.window = ctx;
vm.runInNewContext(fs.readFileSync("share-card.js", "utf8"), ctx, { filename: "web/share-card.js" });
const T = ctx.__calicoShareCard._test;
const plain = (v) => JSON.parse(JSON.stringify(v));
const light = T.resolvePalette("light"), dark = T.resolvePalette("dark");
const mCtx = { font: "", measureText: (s) => ({ width: [...String(s)].reduce((w, c) => w + (c.charCodeAt(0) > 0x2e80 ? 14 : 7), 0) }) };

// Status tags: one pill with its tone, over-long ones and ones around code left as text, a link after one no part of it.
assert.deepEqual(plain(T.tokenizeInline("状态 [!OK:已上线]。")), [{ kind: "text", text: "状态 " }, { kind: "status", tone: "ok", text: "已上线" }, { kind: "text", text: "。" }]);
assert.deepEqual(plain(T.tokenizeInline("**[!warn:慢]**")), [{ kind: "status", tone: "warn", text: "慢", bold: true }]);
assert.equal(T.tokenizeInline("[!ok:" + "长".repeat(49) + "]")[0].kind, "text");
assert.deepEqual(plain(T.tokenizeInline("[!ok:\x60v1.2\x60 好]").map((t) => t.kind)), ["text", "code", "text"]);
assert.deepEqual(plain(T.tokenizeInline("[!info:PR](https://a.b/1)").map((t) => [t.kind, t.text])), [["status", "PR"], ["text", "(https://a.b/1)"]]);
for (const label of ["!ok:\x60v1\x60", "!ok:" + "长".repeat(49)]) assert.ok(T.tokenizeInline("[" + label + "](https://a.b/1)").every((t) => t.link && !t.text.includes("a.b")), "no tag, so a link: " + label);
for (const w of [60, 80, 100, 120, 140]) {
  const lines = T.layoutInlineLines(mCtx, "发布结果 [!danger:失败]。请回滚", w, 14, light, false);
  assert.ok(lines.every((l) => !l.length || !l[0].text.startsWith("。")), "a tag keeps the punctuation after it: " + w);
  assert.ok(lines.flat().some((s) => s.kind === "status" && s.tone === "danger"));
}

// Metrics: info is a tone, only the chat's own tone words are, and only a number makes a delta good news.
const items = T.parseMetricsBlock("延迟 | 12ms | 持平 | info\n缓存 | 98% | +6.1%\n检查 | 过 | +race 全绿\n体积 | 1MB | -20%\n来源 | A | b | constructor");
assert.deepEqual(plain(items.map((i) => [i.tone, i.delta])), [["info", "持平"], ["pos", "+6.1%"], ["", "+race 全绿"], ["", "-20%"], ["", "b · constructor"]]);

// A right-aligned column of tagged numbers is still numeric.
const tbl = T.parseMessageBlocks({ role: "calico", text: "| 项 | 变化 |\n| --- | ---: |\n| 甲 | [!ok:+3%] |\n| 乙 | [!danger:-4%] |" }, "t").find((b) => b.type === "table");
assert.equal(tbl.aligns[1], "right");

// SVG: own properties keep their case and value, their fallbacks and the colour scheme follow the card's theme.
const svg = '<svg viewBox="0 0 240 80"><style>svg { --Ink: #1c212b; --bad: url(https://evil.example/x.png); --Esc: \\5c 75rl(//evil.example/x.png); }'
  + '@media (prefers-color-scheme: dark) { svg { --Ink: #ededeb; } } @media (prefers-color-scheme: light) { .l { fill: #abcdef; } }'
  + '@media (min-width: 1px) { .m { fill: #fedcba; } } @media (prefers-color-scheme: dark) and (prefers-reduced-motion: reduce) { .r { fill: #aabbcc; } }'
  + '@media (prefers-reduced-motion: no-preference) { .m { fill: #fedcba; } }'
  + '.lbl { fill: var(--Ink); stroke: var(--none, var(--calico-accent)); }</style><text class="lbl" x="12" y="40">Hi</text></svg>';
const l = T.sanitizeAndThemeSvg(svg, light).svgHtml, d = T.sanitizeAndThemeSvg(svg, dark).svgHtml;
assert.ok(l.includes("--Ink:#1c212b") && l.includes("fill:var(--Ink)") && !l.includes("#ededeb") && l.includes("#abcdef"), l);
assert.ok(d.includes("--Ink:#ededeb") && d.indexOf("--Ink:#ededeb") > d.indexOf("--Ink:#1c212b") && d.includes("#aabbcc") && !l.includes("#aabbcc") && !d.includes("#abcdef"), d);
assert.ok(l.includes("stroke:var(--none, " + light.accent + ")"), l);
assert.ok(!/evil|--bad|\\|@media|#fedcba/.test(l + d), l);

// A selection keeps its tags.
const text = (v) => ({ nodeType: 3, nodeValue: v });
const el = (tagName, cls, ...childNodes) => ({
  nodeType: 1, tagName, childNodes, classList: { contains: (c) => cls.split(" ").includes(c) },
  get textContent() { return childNodes.map((n) => n.nodeValue ?? n.textContent).join(""); },
});
const frag = { nodeType: 11, childNodes: [el("P", "", text("结果 "), el("SPAN", "md-nw", el("SPAN", "md-status is-warn", text("待确认")), text("。")))] };
assert.equal(T.extractSelectionMarkdown({ frag, rawText: "" }), "结果 [!warn:待确认]。");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Automatic masking works on the text as it reads: no markup, tag, link or span may split a secret from what gives it away.
func TestShareCardMasksSecretsAcrossMarkup(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const { performance } = require("node:perf_hooks");
const ctx = { TextEncoder, encodeURIComponent, setTimeout, clearTimeout };
ctx.window = ctx;
vm.runInNewContext(fs.readFileSync("share-card.js", "utf8"), ctx, { filename: "web/share-card.js" });
const T = ctx.__calicoShareCard._test;
const pal = T.resolvePalette("light");
const read = (md) => T.tokenizeInline(md, true).map((t) => t.text).join("");
const B = "\x60";
for (const md of [
  "password: [!danger:hunter2]", "secret_key=[!ok:hunter2]", "password: " + B + "hunter2" + B, "password: **hunter2**",
  "**password**: hunter2", "password: [hunter2](https://a.b)", "password: ~~*hunter2*~~", "/home/u/**hunter2**.txt",
]) assert.equal(read("前 " + md + " 后"), "前 ••• 后", md);
assert.equal(read("[!info:发往 me@corp.com] 完成"), "••• 完成", "a pill holding a secret is masked whole");
assert.equal(read(B + "foo" + B + "sk-abcdefgh1234"), "foo•••", "joining tokens must not hide a secret one of them shows alone");
assert.equal(read(B + "xx sk-abcdefgh1234" + B + " sk-abcdefgh1234 a"), "••• ••• a", "one match leaves nothing behind for the next");
assert.equal(read("password: hunter2，password: **hunter2**；改掉"), "•••；改掉", "a value uses up no key, and across markup no prose");
assert.equal(read("password=hunter2、hunter3，_API_KEY=a__password: hunter4 后"), "••• 后", "within plain text a value ends at a space");
for (const [md, want] of [
  ["把 @GOMAXPROCS=4@（默认值）改成 @GOMAXPROCS=8@（推荐）后重测", "把 •••（默认值）改成 •••（推荐）后重测"],
  ["启动前设置@API_KEY=xxx@这个变量，然后重启", "启动前设置•••这个变量，然后重启"],
  ["@TOKEN=abc@/@TOKEN=def@两种", "•••/•••两种"], ["**GOMAXPROCS=4**时吞吐最高", "•••时吞吐最高"],
  ["@TOKEN=abc@password: **hunter2** 后", "••• 后"], ["password: hun**ter2** 后", "••• 后"],
]) assert.equal(read(md.replaceAll("@", B)), want, "a value ends with its markup: " + md);
for (const md of ["db_password=hunter2", "[!ok:__password: x__]", "[!ok:__me@corp.com__]", "ghp_abcdefghij1234_x"]) assert.match(read(md), /^(db_)?•••(_x)?$/, "an underscore hides no secret: " + md);
assert.doesNotMatch(read("a@corp.com-b@corp.com"), /corp/, "joined addresses");
for (const [md, want] of [
  ["[!info:prod]password=[!danger:hunter2]", "prod•••"], ["@prod@password=@hunter2@", "prod•••"], ["**prod**password=**hunter2**", "prod•••"],
  ["先 export GOMAXPROCS=8，@go test@ 就能过", "先 export •••go test 就能过"], ["把 GOMAXPROCS=8，**吞吐最高**，延迟也低", "把 •••吞吐最高，延迟也低"],
  ["设置 GOMAXPROCS=4**（推荐）**后重测", "设置 •••（推荐）后重测"], ["[!ok:a]说明password=中[!ok:abc]", "a说明•••"], ["password=~~中文密码~~后面", "•••后面"],
  ["password=“[!danger:hunter2]”，好", "•••”，好"], ["password=[!danger:“hunter2”]", "•••"], ["password: 「@hunter2@」", "•••」"], ["password: **“hunter2”**", "•••”"],
  ["[!ok:a] password=“[!danger:hunter2]”", "a •••”"], ["[!ok:password=]「hunter2」 好", "•••」 好"], ["password=[中文密码](https://a.b)后面", "•••后面"], ["password: @hunter2 x@", "•••"],
  ["password: /client_secret: @hunter2@", "•••"], ["[!ok:__MY_TOKEN=x__]", "•••"],
  ["password=[!danger:中文密码abc]，好", "•••，好"], ["password=中[!ok:abc]", "•••"], ["password=**中文密码**后面", "•••后面"],
]) assert.equal(read(md.replaceAll("@", B)), want, "markup ends a word, and a value in it is whole: " + md);
for (const unit of ["A_", "../", "C:\\", "/tmp", "sk-", "a.", "a@", "password=", B + "/tmp/a" + B + " ", "**A_**x"]) {
  const text = unit.repeat(60000 / unit.length), t0 = performance.now();
  T.tokenizeInline(text, true);
  assert.ok(performance.now() - t0 < 700, "masking a long run without a break must not freeze the page: " + unit);
}
assert.equal(read("看 " + B + "main.go:42" + B + " 和 " + B + "main.go" + B), "看 ••• 和 main.go", "where a line is, is masked in a pill");
assert.equal(read("见 **web** 目录，[!ok:过]"), "见 web 目录，过");
assert.equal(T.tokenizeInline("password: [!ok:hunter2]").length, 2, "nothing is masked unasked");

const svgText = (body) => T.sanitizeAndThemeSvg('<svg viewBox="0 0 9 9"><path id="p" d="M0 0"/>' + body + "</svg>", pal, true).svgHtml.replace(/<[^>]*>/g, "|").replace(/\|+/g, "|");
assert.equal(svgText("<text><a>/home/u/secret.txt</a> 好</text>"), "|•••| 好|");
assert.equal(svgText('<text><textPath href="#p">sk-abcdefgh1234</textPath></text>'), "|•••|");
assert.equal(svgText("<text>见 /home/u/<tspan>secret.txt</tspan><tspan> 等</tspan></text><text>secret</text>"), "|见 •••| 等|secret|");
for (const at of ['x="0"', 'y="9"', 'dx="8"', 'dy="1.2em"']) {
  const line2 = (a, b) => svgText("<text>" + a + "<tspan " + at + ">" + b + "</tspan></text>");
  assert.equal(line2("See internal/calico", "Restart the hub"), "|See •••|Restart the hub|", "a new line is no part of the value before it: " + at);
  assert.equal(line2("password:", "hunter2 好"), "|•••| 好|");
}
assert.equal(svgText("<text>GOMAXPROCS=4<tspan>（推荐）</tspan></text>"), "|•••|（推荐）|");
assert.equal(svgText("<text>password=“<tspan>hunter2</tspan>”</text>"), "|•••|”|");
assert.equal(svgText("<text>用 <title>k password: hunter2</title>x</text>"), "|用 |k •••|x|");

// Paint attributes are CSS: an escaped address in one must not reach an outside host.
for (const attr of ["mask", "fill", "stroke", "clip-path", "marker-start", "filter"]) for (const v of ["\\75 rl(\\2f\\2f evil.example/x.svg#a)", "u\\rl(//evil.example/x)", "url(/**/https://evil.example/x)"]) {
  const out = T.sanitizeAndThemeSvg('<svg viewBox="0 0 9 9"><rect width="9" height="9" ' + attr + '="' + v + '"/></svg>', pal).svgHtml;
  assert.ok(!/evil|\\/.test(out), attr + ": " + out);
}
assert.match(T.sanitizeAndThemeSvg('<svg viewBox="0 0 9 9"><rect width="9" height="9" fill="url(#g)"/></svg>', pal).svgHtml, /fill="url\(#scs_\w+_g\)"/);
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The preview meant for redacting must show every word the PNG will draw, and a long tag must not starve its neighbours.
func TestShareCardTagsFitPreviewAndPNG(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const css = fs.readFileSync("share-card.css", "utf8");
const mCtx = { font: "", measureText: (s) => ({ width: [...String(s)].reduce((w, c) => w + (c.charCodeAt(0) > 0x2e80 ? 12 : 7), 0) }) };
const ctx = { TextEncoder, encodeURIComponent, setTimeout, clearTimeout, document: { createElement: () => ({ getContext: () => mCtx }) } };
ctx.window = ctx;
vm.runInNewContext(fs.readFileSync("share-card.js", "utf8"), ctx, { filename: "web/share-card.js" });
const T = ctx.__calicoShareCard._test;
const pal = T.resolvePalette("light");
const rule = css.match(/\n\.sc-status \{[^}]*\}/)[0];
assert.ok(rule.includes("max-width: 100%") && rule.includes("overflow-wrap: anywhere") && !rule.includes("nowrap"), rule);

// A broken tag stays within its width, and only its first line carries the dot.
for (const w of [40, 70, 160]) {
  const lines = T.layoutInlineLines(mCtx, "[!warn:等待人工确认后再继续灰度]", w, 12, pal, false);
  assert.ok(lines.length > 1 && lines.every((l) => l.reduce((x, s) => x + s.w, 0) <= w), "within " + w);
  assert.deepEqual(lines.flat().map((s) => !s.cont), lines.flat().map((_, i) => i === 0));
  assert.equal(lines.flat().map((s) => s.text).join(""), "等待人工确认后再继续灰度");
}
const tag = (s) => "[!warn:" + s + "]", long = (n) => tag("长".repeat(n));
const headers = ["任务", "状态", "说明", "备注", "耗时"], cells = ["迁移", long(30), long(30), long(30), "12ms"];
const widths = T.computeTableColWidths(mCtx, headers, [{ cells }], 688, pal, false, []);
assert.ok(widths[0] >= 48 && widths[4] >= 52, "long tags break before short words do: " + widths);
const short = T.computeTableColWidths(mCtx, headers.slice(0, 3), [{ cells: [tag("已完成"), tag("等待审批"), "说明文字".repeat(60)] }], 688, pal, false, []);
assert.ok(short[0] >= 24 + 60 && short[1] >= 24 + 72, "a short tag stays whole beside long prose: " + short);

// Topic line and metrics are words only, in the preview as in the PNG; a callout's title keeps its tags in both.
const model = (text, topic) => {
  const e = { id: "e1", role: "calico", text };
  return T.buildRenderModel(T.resolveContextBundle({ target: e, entries: [e], topic }), { contextMode: "reply-only", showEyebrow: true, redactedIds: new Set() });
};
const F = "\x60".repeat(3);
const m = model(F + "metrics\n[!ok:甲] | **98%** | [!ok:乙] | info\n" + F + "\n\n> [!NOTE] 标题 [!ok:丙]\n> 正文", "话题 [!ok:丁]");
const html = T.buildDomCardHtml(m, pal);
for (const s of [">甲</span>", ">98%</span>", ">乙</span>", ">话题 丁</span>"]) assert.ok(html.includes(s), s + " in " + html);
assert.equal(html.match(/sc-status/g).length, 1);
const callout = T.layoutCardCanvas(mCtx, m, pal).ops.find((op) => op.kind === "callout");
assert.ok(callout.headLines.flat().some((s) => s.kind === "status" && s.text === "丙"), JSON.stringify(callout.headLines));

// The preview's table has the PNG's columns, in the card and in a fold, and no line of it starts with a tag's punctuation.
const strip = F + "metrics\n甲 | 1\n乙 | 2\n丙 | 3\n丁 | 4\n" + F;
for (const [text, cols] of [[strip, 4], ["<details>\n<summary>展开</summary>\n\n" + strip + "\n\n</details>", 2]]) {
  const sm = model(text, ""), op = T.layoutCardCanvas(mCtx, sm, pal).ops.flatMap((op) => [op, ...(op.children || [])]).find((op) => op.kind === "metrics");
  assert.equal(op.cols, cols);
  assert.ok(T.buildDomCardHtml(sm, pal).includes('data-cols="' + cols + '"'), "metrics fold in both views at once");
}
assert.ok(T.buildDomCardHtml(model("前 **[!ok:已完成]**，后面", ""), pal).includes('<span class="sc-nw"><strong><span class="sc-status is-ok">已完成</span></strong>，</span>'), "a bold tag keeps its punctuation too");
const table = "| 状态 | 说明 |\n| --- | --- |\n| [!ok:已完成]，好 | " + "说明文字".repeat(60) + " |";
for (const text of [table, "<details>\n<summary>展开</summary>\n\n" + table + "\n\n</details>"]) {
  const tm = model(text, "");
  const all = (ops) => ops.flatMap((op) => [op, ...all(op.children || [])]);
  const op = all(T.layoutCardCanvas(mCtx, tm, pal).ops).find((op) => op.kind === "table");
  const out = T.buildDomCardHtml(tm, pal);
  assert.deepEqual([...out.matchAll(/<col style="width:([\d.]+)%">/g)].map((c) => Math.round(c[1] * op.availW / 100)), [...op.colWidths]);
  assert.ok(out.includes('已完成</span>，</span>好'), out);
}
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
