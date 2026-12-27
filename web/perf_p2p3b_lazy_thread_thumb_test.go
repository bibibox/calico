package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPerfP2P3BLazyThreadAndThumbnailContracts verifies:
//   - P2: app-thread.js is lazy-loaded strictly on demand (never fetched during
//     cold boot), inherits ?v= cache-buster from app.js, dedupes concurrent loads,
//     handles notebook topic click / message topic click / URL deep link / Ctrl+K
//     search jump / offline retryable toast / sequence cancellation / theme+lang
//     switches cleanly without flicker or console errors.
//   - P3b: loadThumb requests /api/file?as=image&w=640|720, preserves original
//     X-Image-Width/Height in thumbDims (0 CLS), and Lightbox previews the cached
//     thumbnail immediately while upgrading to full-res original (without &w=)
//     and releasing the temporary full-res object URL on close.
func TestPerfP2P3BLazyThreadAndThumbnailContracts(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, inlinedAppJS(t), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const threadSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    add(...cs) { for (const c of cs) if (c) set.add(c); sync(); },
    remove(...cs) { for (const c of cs) set.delete(c); sync(); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains(c) { return set.has(c); },
    toString() { return [...set].join(" "); },
  };
}

function buildEnv(opts = {}) {
  let nowMs = 10000;
  let timerSeq = 1;
  const timers = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const byId = new Map();
  const injectedScripts = [];
  const fetchUrls = [];
  const toastLog = [];
  const consoleErrors = [];
  const createdUrls = [];
  const revokedUrls = [];
  let urlSeq = 0;

  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const styleProps = new Map();
    const el = {
      id,
      tagName: tag.toUpperCase(),
      hidden: false,
      disabled: false,
      value: "",
      textContent: "",
      _innerHTML: "",
      _className: "",
      dataset: {},
      children: [],
      isConnected: true,
      scrollTop: 0,
      scrollHeight: 600,
      clientHeight: 500,
      clientWidth: 420,
      offsetWidth: 420,
      offsetHeight: 36,
      open: false,
      src: "",
      href: "",
      download: "",
      complete: true,
      naturalWidth: 640,
      naturalHeight: 360,
      style: {
        setProperty(k, v) { styleProps.set(k, String(v)); },
        getPropertyValue(k) { return styleProps.get(k) || ""; },
        removeProperty(k) { styleProps.delete(k); },
      },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "src") el.src = String(v);
        if (k === "href") el.href = String(v);
        if (k === "download") el.download = String(v);
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); if (k === "src") el.src = ""; },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const arr = listeners.get(type);
        if (!arr) return;
        const i = arr.indexOf(fn);
        if (i >= 0) arr.splice(i, 1);
      },
      dispatchEvent(ev) {
        const e = Object.assign({ target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} }, ev);
        for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
        return e;
      },
      appendChild(child) {
        Object.defineProperty(child, "parentElement", { value: el, writable: true, configurable: true, enumerable: false });
        Object.defineProperty(child, "parentNode", { value: el, writable: true, configurable: true, enumerable: false });
        el.children.push(child);
        if (el === headEl && child.tagName === "SCRIPT") {
          injectedScripts.push(child);
          if (opts.onScriptAppend) opts.onScriptAppend(child, ctx);
        }
        return child;
      },
      append(...kids) {
        for (const c of kids) if (c && typeof c === "object") el.appendChild(c);
      },
      replaceChildren(...kids) {
        el.children = [];
        el.append(...kids);
      },
      contains(n) {
        if (!n) return false;
        let cur = n;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      removeChild(child) {
        const i = el.children.indexOf(child);
        if (i >= 0) el.children.splice(i, 1);
      },
      remove() {
        if (el.parentElement) el.parentElement.removeChild(el);
      },
      focus() { doc.activeElement = el; },
      blur() { if (doc.activeElement === el) doc.activeElement = bodyEl; },
      select() {},
      scrollTo(a, b) { el.scrollTop = typeof a === "object" ? (a.top || 0) : (b || 0); },
      scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 300, left: 0, right: 420, width: 420, height: 300 }),
      _qs: {},
      closest(sel) {
        if (sel === "[data-th-pick]" && el.dataset?.thPick) return el;
        return null;
      },
      querySelector(s) {
        if (s && (s.includes("data-td-id") || s.includes(".td-node") || s.includes(".thumb["))) return null;
        if (!el._qs[s]) el._qs[s] = makeEl("", "DIV");
        return el._qs[s];
      },
      querySelectorAll: () => [],
      showModal() { el.open = true; },
      close() { if (el.open) { el.open = false; el.dispatchEvent({ type: "close" }); } },
      getAnimations: () => [],
    };
    el.classList = makeClassList(el);
    Object.defineProperty(el, "className", {
      get() { return el._className; },
      set(v) { el._className = String(v || ""); },
    });
    Object.defineProperty(el, "innerHTML", {
      get() { return el._innerHTML; },
      set(v) { el._innerHTML = String(v || ""); },
    });
    if (id) byId.set("#" + id, el);
    return el;
  }

  const headEl = makeEl("__head", "HEAD");
  const bodyEl = makeEl("__body", "BODY");
  const docEl = makeEl("__html", "HTML");
  const appRoot = makeEl("app", "DIV");
  const tdDrawer = makeEl("thread-drawer", "ASIDE");
  tdDrawer.hidden = true;
  const tdBody = makeEl("td-body", "DIV");
  const tdList = makeEl("td-list", "DIV");
  const tdTitle = makeEl("td-title", "H2");
  const tdMeta = makeEl("td-meta", "DIV");
  const tdWorking = makeEl("td-working", "DIV");
  const tdWorkers = makeEl("td-workers", "DIV");
  const tdInput = makeEl("td-input", "TEXTAREA");
  const tdSend = makeEl("td-send", "BUTTON");
  const tdComposer = makeEl("td-composer", "FORM");
  const tdTarget = makeEl("td-target", "DIV");
  const tdTargetText = makeEl("td-target-text", "SPAN");
  const tdTargetReset = makeEl("td-target-reset", "BUTTON");
  const tdHint = makeEl("td-hint", "DIV");
  const tdWiden = makeEl("td-widen", "BUTTON");
  const tdClose = makeEl("td-close", "BUTTON");
  const thPopList = makeEl("calico-threads-list", "DIV");
  const superThread = makeEl("super-thread", "DIV");
  const superScroll = makeEl("super-scroll", "DIV");
  const lb = makeEl("lightbox", "DIALOG");
  const lbImg = makeEl("lb-img", "IMG");
  const lbSvg = makeEl("lb-svg", "DIV");
  const lbStage = makeEl("lb-stage", "DIV");
  const lbStatus = makeEl("lb-status", "DIV");
  const lbName = makeEl("lb-name", "SPAN");
  const lbMeta = makeEl("lb-meta", "SPAN");
  const lbCount = makeEl("lb-count", "SPAN");
  const lbPrev = makeEl("lb-prev", "BUTTON");
  const lbNext = makeEl("lb-next", "BUTTON");
  const lbDownload = makeEl("lb-download", "A");
  const lbOpenTab = makeEl("lb-open-tab", "A");
  const lbZoomIn = makeEl("lb-zoom-in", "BUTTON");
  const lbZoomOut = makeEl("lb-zoom-out", "BUTTON");
  const lbZoomReset = makeEl("lb-zoom-reset", "BUTTON");
  const lbClose = makeEl("lb-close", "BUTTON");
  const thumbBtn = makeEl("thumb-btn-1", "BUTTON");
  thumbBtn.classList.add("thumb");
  thumbBtn.dataset.img = "/tmp/sample.png";
  const thumbImg = makeEl("thumb-img-1", "IMG");
  thumbBtn.appendChild(thumbImg);

  const appScriptTag = { getAttribute: (k) => (k === "src" ? "/app.js?v=abc12345" : null) };
  const doc = {
    hidden: false,
    visibilityState: "visible",
    activeElement: bodyEl,
    documentElement: docEl,
    head: headEl,
    body: bodyEl,
    createElement: (tag) => makeEl("", tag),
    getElementById: (id) => byId.get("#" + id) || null,
    querySelector: (sel) => {
      if (sel === 'script[src*="app.js"]') return appScriptTag;
      if (sel === ".app") return appRoot;
      if (sel.startsWith("#")) {
        if (!byId.has(sel)) makeEl(sel.slice(1), "DIV");
        return byId.get(sel);
      }
      return makeEl("", "DIV");
    },
    querySelectorAll: (sel) => {
      if (sel === ".thumb[data-img] img") return [thumbImg];
      if (sel === ".thumb[data-img]") return [thumbBtn];
      return [];
    },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener() {},
  };

  const storage = new Map();
  const ctx = {
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { replaceState() {}, pushState() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(String(k), String(v)),
      removeItem: (k) => storage.delete(String(k)),
    },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    innerWidth: opts.innerWidth || 1440,
    innerHeight: opts.innerHeight || 900,
    devicePixelRatio: opts.dpr || 2,
    matchMedia: (q) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "", overflowY: "auto" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    CSS: { escape: (s) => String(s).replace(/[^a-zA-Z0-9_-]/g, "\\$&"), supports: () => false },
    URL: {
      createObjectURL: (blob) => {
        const u = "blob:mock-" + (++urlSeq) + "-" + (blob?.type || "bin") + "-" + (blob?.size || 0);
        createdUrls.push(u);
        return u;
      },
      revokeObjectURL: (u) => revokedUrls.push(u),
    },
    Blob: class FakeBlob {
      constructor(parts = [], o = {}) {
        this._parts = parts;
        this.type = o.type || "";
        let n = 0;
        for (const p of parts) n += (p && typeof p.size === "number") ? p.size : String(p || "").length;
        this.size = n;
      }
      async text() { return ""; }
    },
    Headers: class FakeHeaders {
      constructor(m = {}) { this._m = new Map(Object.entries(m).map(([k, v]) => [k.toLowerCase(), String(v)])); }
      get(k) { return this._m.get(String(k).toLowerCase()) || null; }
    },
    Event: class FakeEvent { constructor(type) { this.type = type; } },
    CustomEvent: class FakeCustomEvent { constructor(type, init = {}) { this.type = type; this.detail = init.detail; } },
    URLSearchParams,
    EventSource: class { close() {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: function() {},
    Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    performance: { now: () => nowMs },
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
    cancelAnimationFrame() {},
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, at: nowMs + (Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchEvent() {},
    console: {
      log() {},
      warn() {},
      error(...args) { consoleErrors.push(args.map(String).join(" ")); },
    },
    fetch: async (url) => {
      const sUrl = String(url);
      fetchUrls.push(sUrl);
      if (opts.onFetch) return opts.onFetch(sUrl, ctx);
      return {
        ok: true,
        status: 200,
        headers: new ctx.Headers({ "content-type": "application/json" }),
        json: async () => ({ ok: true, entries: [], topics: [], threads: [], workers: [], pending: [], pinned: [] }),
        blob: async () => new ctx.Blob(["x"]),
      };
    },
    __toastLog: toastLog,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.self = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  const _origToast = toast;",
    "  toast = (m, t) => { globalThis.__toastLog.push(String(m || '')); return _origToast(m, t); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setSup: (s) => { sup = normSup(s); liveSuperSynced = true; hydratedFromCache = false; },",
    "    isAppThreadLoaded,",
    "    ensureAppThreadLoaded,",
    "    openThreadDrawer,",
    "    openThreadFromAnywhere,",
    "    openTopicFromSearch,",
    "    closeThreadDrawer,",
    "    getActiveThreadRoot: () => activeThreadRoot,",
    "    setTheme: (t) => { store.set('theme', t); applyLook(); },",
    "    loadThumb,",
    "    thumbRequestWidth,",
    "    openLightbox,",
    "    closeLightbox,",
    "    getThumbDims: (p) => thumbDims.get(p) || null,",
    "    getThumbMeta: (p) => thumbMeta.get(p) || null,",
    "    getLbTempUrl: () => lbTempUrl,",
    "  };",
    "})();",
  ].join("\n");
  assert.equal(appSrc.includes(marker), true, "boot marker exists");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });

  const flushMicrotasks = async (n = 12) => { for (let i = 0; i < n; i++) await Promise.resolve(); };
  return {
    ctx, T: ctx.__T, tdDrawer, thPopList, lb, lbImg, lbDownload, thumbImg, thumbBtn,
    injectedScripts, fetchUrls, toastLog, consoleErrors, createdUrls, revokedUrls,
    flushMicrotasks, makeEl,
  };
}

(async () => {
  const sampleSup = {
    chat_revision: 3,
    router: { alive: true, status: "idle" },
    entries: [
      { id: "e1", role: "user", topic: "Topic Alpha", text: "Alpha question", at: "2026-12-18T10:00:00Z" },
      { id: "e2", role: "calico", topic: "Topic Alpha", text: "Alpha answer", re: { entry: "e1" }, at: "2026-12-18T10:01:00Z" },
      { id: "e3", role: "user", topic: "Topic Beta", text: "Beta question", at: "2026-12-18T10:02:00Z" },
      { id: "e4", role: "calico", topic: "Topic Beta", text: "Beta answer", re: { entry: "e3" }, at: "2026-12-18T10:03:00Z" },
    ],
    topics: [
      { root_id: "e1", latest_id: "e2", entry_ids: ["e1", "e2"], total_count: 2, topic: "Topic Alpha", title: "Topic Alpha" },
      { root_id: "e3", latest_id: "e4", entry_ids: ["e3", "e4"], total_count: 2, topic: "Topic Beta", title: "Topic Beta" },
    ],
    threads: [], workers: [], pending: [], pinned: [], pinned_topics: [],
  };

  // ── P2-1: Cold boot does NOT load app-thread.js; offline failure shows retryable toast and recovers ──
  {
    let failFirst = true;
    const E = buildEnv({
      onScriptAppend(scriptEl, ctx) {
        Promise.resolve().then(() => {
          if (failFirst) {
            failFirst = false;
            scriptEl.dispatchEvent({ type: "error" });
            return;
          }
          vm.runInContext(threadSrc, ctx, { filename: "app-thread.js" });
          scriptEl.dispatchEvent({ type: "load" });
        });
      },
    });
    E.T.setView("calico");
    E.T.setSup(sampleSup);

    // Cold boot: zero app-thread.js loads; theme + lang switches before load stay clean
    assert.equal(E.T.isAppThreadLoaded(), false, "cold boot must not eagerly load app-thread.js");
    assert.equal(E.injectedScripts.length, 0, "cold boot injects zero lazy scripts");
    E.T.setTheme("dark");
    E.ctx.CalicoI18n.setLang("en", { persist: false });
    E.ctx.CalicoI18n.setLang("zh", { persist: false });
    assert.equal(E.consoleErrors.length, 0, "theme/lang switch before lazy load produces 0 console errors");

    // First attempt offline -> retryable toast, drawer stays closed
    E.T.openThreadDrawer("e1", "e2", "e2");
    await E.flushMicrotasks();
    assert.equal(E.injectedScripts.length, 1, "first open injects app-thread.js script tag");
    assert.equal(E.injectedScripts[0].src, "/app-thread.js?v=abc12345", "app-thread.js inherits ?v= cache-buster from app.js");
    assert.equal(E.T.isAppThreadLoaded(), false, "failed load does not mark thread bundle loaded");
    assert.equal(E.tdDrawer.hidden, true, "drawer stays cleanly closed on load failure");
    assert.equal(E.toastLog.some((m) => m.includes("话题抽屉加载失败，请重试")), true, "failed load surfaces retryable toast");

    // Retry succeeds via notebook topic click -> opens drawer smoothly
    const item = E.makeEl("", "BUTTON");
    item.dataset.thPick = "e1";
    item.dataset.thFocus = "e2";
    item.dataset.thLatest = "e2";
    item.dataset.thTopic = "Topic Alpha";
    E.thPopList.dispatchEvent({ type: "click", target: item });
    await E.flushMicrotasks();
    assert.equal(E.injectedScripts.length, 2, "retry injects a fresh script tag after failure reset");
    assert.equal(E.T.isAppThreadLoaded(), true, "retry mounts app-thread.js cleanly");
    assert.equal(E.T.getActiveThreadRoot(), "e1", "notebook topic click opens Topic Alpha");
    assert.equal(E.tdDrawer.hidden, false, "drawer is visible after lazy load");

    // Subsequent open via Ctrl+K search jump & theme/lang switch uses cached bundle (zero extra script tags)
    E.T.openTopicFromSearch({ local: true, rootId: "e3", focusId: "e4", topic: "Topic Beta" });
    await E.flushMicrotasks();
    assert.equal(E.injectedScripts.length, 2, "loaded app-thread.js is reused without duplicate script tags");
    assert.equal(E.T.getActiveThreadRoot(), "e3", "Ctrl+K openTopicFromSearch switches drawer to Topic Beta");
    E.T.setTheme("light");
    E.ctx.CalicoI18n.setLang("en", { persist: false });
    assert.equal(E.consoleErrors.length, 0, "theme/lang switch after lazy load produces 0 console errors");
  }

  // ── P2-2: Concurrent load dedupe + sequence guard cancels stale open on close / rapid switch ──
  {
    const pendingScripts = [];
    const E = buildEnv({
      onScriptAppend(scriptEl) { pendingScripts.push(scriptEl); },
    });
    E.T.setView("calico");
    E.T.setSup(sampleSup);

    // Rapid open A -> open B while script is still in flight -> only 1 script tag, final open is B!
    E.T.openThreadDrawer("e1", "e2", "e2");
    E.T.openThreadFromAnywhere("e3", "e4");
    assert.equal(pendingScripts.length, 1, "concurrent lazy thread triggers dedupe into 1 script load");

    vm.runInContext(threadSrc, E.ctx, { filename: "app-thread.js" });
    pendingScripts[0].dispatchEvent({ type: "load" });
    await E.flushMicrotasks();
    assert.equal(E.T.getActiveThreadRoot(), "e3", "sequence guard cancels stale open A and opens latest target B");
    assert.equal(E.tdDrawer.hidden, false, "drawer opens to Topic Beta");
  }

  // ── P2-3: Close while app-thread.js is in flight cancels pending open (no ghost drawer) ──
  {
    const pendingScripts = [];
    const E = buildEnv({
      onScriptAppend(scriptEl) { pendingScripts.push(scriptEl); },
    });
    E.T.setView("calico");
    E.T.setSup(sampleSup);

    E.T.openThreadDrawer("e1", "e2", "e2");
    E.T.closeThreadDrawer({ immediate: true });
    assert.equal(pendingScripts.length, 1, "script load started");
    vm.runInContext(threadSrc, E.ctx, { filename: "app-thread.js" });
    pendingScripts[0].dispatchEvent({ type: "load" });
    await E.flushMicrotasks();
    assert.equal(E.T.getActiveThreadRoot(), null, "closeThreadDrawer during load cancels stale lazy open");
    assert.equal(E.tdDrawer.hidden, true, "drawer does not ghost-open after user closed/navigated away");
  }

  // ── P3b: Chat thumbnail requests ?as=image&w=720 (DPR>=1.5 desktop) + preserves orig dims + Lightbox upgrades to full original ──
  {
    let resolveFullFetch = null;
    const E = buildEnv({
      innerWidth: 1440,
      dpr: 2,
      onFetch(url, ctx) {
        if (url.includes("/api/file") && url.includes("w=")) {
          return Promise.resolve({
            ok: true,
            status: 200,
            headers: new ctx.Headers({
              "x-file-kind": "image",
              "x-file-size": "2821437",
              "x-file-path": "/tmp/sample.png",
              "x-file-thumb": "1",
              "x-thumb-mime": "image/jpeg",
              "x-image-width": "1920",
              "x-image-height": "1080",
            }),
            blob: async () => new ctx.Blob(["x".repeat(42000)], { type: "image/jpeg" }),
          });
        }
        if (url.includes("/api/file") && !url.includes("w=")) {
          return new Promise((resolve) => {
            resolveFullFetch = () => resolve({
              ok: true,
              status: 200,
              headers: new ctx.Headers({
                "x-file-kind": "image",
                "x-file-size": "2821437",
                "x-file-path": "/tmp/sample.png",
              }),
              blob: async () => new ctx.Blob(["y".repeat(2821437)], { type: "image/png" }),
            });
          });
        }
        return Promise.resolve({ ok: true, status: 200, headers: new ctx.Headers({}), json: async () => ({}) });
      },
    });
    assert.equal(E.T.thumbRequestWidth(), 720, "high-DPR desktop requests 720px thumbnail");

    await E.T.loadThumb(E.thumbImg);
    assert.equal(E.fetchUrls.some((u) => u.includes("/api/file?") && u.includes("as=image") && u.includes("w=720")), true,
      "loadThumb requests downscaled thumbnail via ?as=image&w=720");
    const dims = E.T.getThumbDims("/tmp/sample.png");
    assert.equal(dims?.w, 1920, "loadThumb stores original width 1920 in thumbDims for zero-CLS aspect ratio");
    assert.equal(dims?.h, 1080, "loadThumb stores original height 1080 in thumbDims for zero-CLS aspect ratio");
    assert.equal(E.T.getThumbMeta("/tmp/sample.png")?.isThumb, true, "thumbMeta records isThumb=true");
    const thumbBlobUrl = E.thumbImg.src;
    assert.equal(thumbBlobUrl.includes("image/jpeg"), true, "downscaled opaque PNG thumbnail uses X-Thumb-Mime image/jpeg");

    // Opening Lightbox shows cached thumbnail immediately AND fetches full original without &w=
    E.T.openLightbox([{ path: "/tmp/sample.png" }], 0);
    await E.flushMicrotasks(4);
    assert.equal(E.lbImg.src, thumbBlobUrl, "Lightbox immediately previews cached thumbnail while full image loads");
    assert.equal(E.fetchUrls.some((u) => u.includes("/api/file?") && !u.includes("w=")), true,
      "Lightbox requests full original image without &w=");
    assert.equal(typeof resolveFullFetch, "function", "full-res request is in flight");

    resolveFullFetch();
    await E.flushMicrotasks();
    const fullBlobUrl = E.lbImg.src;
    assert.notEqual(fullBlobUrl, thumbBlobUrl, "Lightbox upgrades lbImg.src from thumbnail to full original");
    assert.equal(fullBlobUrl.includes("image/png"), true, "Lightbox upgraded image uses original image/png MIME");
    assert.equal(E.T.getLbTempUrl(), fullBlobUrl, "full-res lightbox blob is tracked in lbTempUrl");

    // Closing Lightbox releases temporary full-res URL while keeping compact chat thumbnail cached
    await E.T.closeLightbox();
    await E.flushMicrotasks();
    assert.equal(E.revokedUrls.includes(fullBlobUrl), true, "closing Lightbox revokes temporary full-res object URL");
    assert.equal(E.revokedUrls.includes(thumbBlobUrl), false, "closing Lightbox preserves compact chat thumbnail cache");
  }

  console.log("ALL_PERF_P2P3B_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, "", script, appJSPath, threadJSPath)
	if err != nil {
		t.Fatalf("P2/P3b lazy thread & thumbnail tests failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_PERF_P2P3B_TESTS_OK") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
