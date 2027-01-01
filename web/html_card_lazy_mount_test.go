package web

import (
	"strings"
	"testing"
)

// TestHtmlAttachmentCardLazyMountAndLargeDefer verifies P3 HTML attachment
// card lazy mounting:
//   - Fast-scroll fly-by past html-file cards triggers 0 fetches & 0 iframe mounts.
//   - Active scroll holds mounting until scrollend / settle idle, then mounts normal files.
//   - Large HTML attachments (>512 KiB) cancel response stream early via X-File-Size,
//     render a quiet accessible click-to-preview placeholder (.rv-html-defer) without
//     blocking the main thread, survive SSE re-renders via liveAnchorKey / carryRichVisualState,
//     and mount the sandboxed iframe on user click.
func TestHtmlAttachmentCardLazyMountAndLargeDefer(t *testing.T) {
	t.Parallel()

	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");
const bundle = require("./scripts/web-bundle.cjs");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

function verifyBundle(label, appSrc, cssSrc) {
  // 1) Static CSS hygiene for the .rv-html-defer strip
  assert.ok(cssSrc.includes(".rv-html-defer {"), label + ": missing .rv-html-defer rule");
  assert.ok(cssSrc.includes("#v-calico .viewer.chatbg.is-scrolling .rv-html-defer"), label + ": missing .is-scrolling freeze for .rv-html-defer");
  assert.ok(!/\.rv-html-defer[^{]*\{[^}]*(?:translate3d|will-change)/s.test(cssSrc), label + ": .rv-html-defer must not use translate3d or will-change");
  assert.match(cssSrc, /\.rv-html-card\.is-deferred\s+\.rv-html-stage\s*\{[^}]*height:\s*auto[^}]*min-height:\s*0/s, label + ": deferred stage must collapse to auto height with min-height: 0");
  assert.match(cssSrc, /\.rv-html-card\.is-deferred\s+\.rv-html-stage\s*\{[^}]*contain:\s*layout style\s*;/s, label + ": deferred stage must drop paint containment so focus outline is not clipped");
  assert.match(cssSrc, /\.rv-html-card\.is-deferred\s*>\s*\.rv-html-foot\s*\{[^}]*display:\s*none/s, label + ": deferred card must hide duplicate .rv-html-foot");
  const deferRule = cssSrc.match(/\n\.rv-html-defer\s*\{([^}]*)\}/s)?.[1] || "";
  assert.ok(deferRule && !/position:\s*absolute|flex-direction:\s*column|#[0-9a-fA-F]{3,8}\b/.test(deferRule), label + ": .rv-html-defer is one row in the flow, coloured by the theme's tokens");

  const idxEnd = appSrc.lastIndexOf("})();");
  const bootPos = appSrc.lastIndexOf("  boot();\n", idxEnd);
  assert.ok(idxEnd > 0 && bootPos > 0, label + ": missing boot tail");

  const expose = [
    "  globalThis.__H = {",
    "    md, hubs,",
    "    observeRichVisuals, armThreadBottomPin,",
    "    disposeHtmlCard,",
    "    carryRichVisualState,",
    "    patchAssistantBlocksFrom,",
    "    htmlFileCache,",
    "    rvHeightCache,",
    "    rvHeightKey,",
    "  };",
  ].join("\n");
  const injected = appSrc.slice(0, bootPos) + expose + "\n" + appSrc.slice(idxEnd);

  let nowMs = 1000;
  let seq = 1;
  const timers = new Map();
  const ioList = [];
  const fetchCalls = [];
  let bootDone = false;

  function makeClassList(owner) {
    const set = new Set();
    const sync = () => { owner._className = [...set].join(" "); };
    return {
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      setFromString: (s) => { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    };
  }

  function matchesSimple(el, sel) {
    const s = sel.trim();
    if (!s) return false;
    if (s.includes(",")) return s.split(",").some((p) => matchesSimple(el, p));
    let rest = s;
    const tagM = rest.match(/^([a-zA-Z0-9_-]+)/);
    if (tagM) {
      if (el.tagName !== tagM[1].toUpperCase()) return false;
      rest = rest.slice(tagM[0].length);
    }
    for (const im of rest.matchAll(/#([a-zA-Z0-9_-]+)/g)) {
      if (el.id !== im[1]) return false;
    }
    rest = rest.replace(/#[a-zA-Z0-9_-]+/g, "");
    const attrRe = /\[([^\]=]+)(?:="([^"]*)")?\]/g;
    let am;
    while ((am = attrRe.exec(rest)) !== null) {
      if (!el.hasAttribute(am[1])) return false;
      if (am[2] !== undefined && el.getAttribute(am[1]) !== am[2]) return false;
    }
    rest = rest.replace(attrRe, "");
    for (const cm of rest.matchAll(/\.([a-zA-Z0-9_-]+)/g)) {
      if (!el.classList.contains(cm[1])) return false;
    }
    return true;
  }

  const docEl = makeEl("html");
  const headEl = makeEl("head");
  const bodyEl = makeEl("body");
  function makeEl(tag = "div") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      tagName: String(tag).toUpperCase(),
      localName: String(tag).toLowerCase(),
      nodeType: 1,
      id: "",
      hidden: false,
      _className: "",
      _html: "",
      textContent: "",
      children: [],
      dataset: {},
      style: { height: "", minHeight: "", colorScheme: "", setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } },
      get className() { return el._className; },
      set className(v) { el.classList.setFromString(v); },
      get innerHTML() { return el._html; },
      set innerHTML(v) {
        el._html = String(v || "");
        el.children = [];
        if (el._html.includes("data-rv-load-html")) {
          const btn = makeEl("button");
          btn.className = "rv-html-defer";
          btn.setAttribute("data-rv-load-html", "");
          btn._html = el._html;
          el.appendChild(btn);
        } else if (el._html.includes("rv-html-skeleton")) {
          const sk = makeEl("div");
          sk.className = "rv-html-skeleton";
          el.appendChild(sk);
        }
      },
      get firstChild() { return el.children[0] || null; },
      get childElementCount() { return el.children.length; },
      get nextSibling() {
        const p = el.parentNode;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
      },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur === bodyEl || cur === headEl || cur === docEl) return true;
          cur = cur.parentNode;
        }
        return false;
      },
      setAttribute(k, v) {
        const sv = String(v);
        attrs.set(k, sv);
        if (k === "id") el.id = sv;
        if (k === "class") el.className = sv;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id" && el.id) return el.id;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (dk in el.dataset) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      appendChild(c) {
        if (c && c.nodeType === 11) { for (const k of [...c.children]) el.appendChild(k); return c; }
        if (c.parentNode && c.parentNode.removeChild) c.parentNode.removeChild(c);
        c.parentNode = el;
        el.children.push(c);
        return c;
      },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      prepend(...ns) { for (const n of ns.reverse()) if (n && typeof n === "object") el.insertBefore(n, el.firstChild); },
      replaceChildren(...ns) { el.children = []; el.append(...ns); },
      focus() {}, blur() {}, click() {},
      insertBefore(c, ref) {
        if (!ref) return el.appendChild(c);
        if (c.parentNode && c.parentNode.removeChild) c.parentNode.removeChild(c);
        c.parentNode = el;
        const i = el.children.indexOf(ref);
        if (i < 0) el.children.push(c);
        else el.children.splice(i, 0, c);
        return c;
      },
      removeChild(c) {
        const i = el.children.indexOf(c);
        if (i >= 0) { el.children.splice(i, 1); c.parentNode = null; }
        return c;
      },
      remove() { if (el.parentNode) el.parentNode.removeChild(el); },
      contains(other) { let c = other; while (c) { if (c === el) return true; c = c.parentNode; } return false; },
      closest(sel) { let c = el; while (c && c.nodeType === 1) { if (matchesSimple(c, sel)) return c; c = c.parentNode; } return null; },
      querySelectorAll(sel) {
        const out = [];
        const parts = sel.trim().split(/\s+/);
        const leaf = parts[parts.length - 1];
        const walk = (n) => { for (const c of n.children || []) { if (matchesSimple(c, leaf)) out.push(c); walk(c); } };
        walk(el);
        return out;
      },
      querySelector(sel) { return el.querySelectorAll(sel)[0] || (!bootDone ? makeEl("div") : null); },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const a = listeners.get(type); if (a) { const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } },
      dispatch(type, ev = {}) { for (const fn of [...(listeners.get(type) || [])]) fn({ target: el, preventDefault() {}, ...ev }); },
      getBoundingClientRect() { return { top: 0, left: 0, width: 600, height: 240, right: 600, bottom: 240 }; },
    };
    Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
    el.classList = makeClassList(el);
    return el;
  }

  class MockIO {
    constructor(cb, opts = {}) { this.cb = cb; this.opts = opts; this.targets = new Set(); ioList.push(this); }
    observe(el) { this.targets.add(el); }
    unobserve(el) { this.targets.delete(el); }
    disconnect() { this.targets.clear(); }
    emit(el, isIntersecting) { if (this.targets.has(el)) this.cb([{ target: el, isIntersecting }], this); }
  }

  const docListeners = new Map();
  let canceledBodies = 0;
  const ctx = {
    console, Math, Date, JSON, RegExp, Array, Object, String, Number, Boolean, Set, Map, WeakMap, Promise, Error,
    URL, URLSearchParams, Blob, encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
    setTimeout: (fn, ms = 0) => { const id = seq++; timers.set(id, { fn, due: nowMs + ms }); return id; },
    clearTimeout: (id) => timers.delete(id),
    setInterval: () => seq++, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(nowMs); return seq++; }, cancelAnimationFrame() {},
    performance: { now: () => nowMs },
    innerWidth: 1440, innerHeight: 900,
    navigator: { userAgent: "NodeTest", language: "zh-CN", languages: ["zh-CN"] },
    location: { protocol: "http:", host: "127.0.0.1:7788", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hash: "#/calico" },
    history: { replaceState() {}, pushState() {} },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    EventSource: class { addEventListener() {} close() {} },
    ResizeObserver: class { constructor(cb) { this.cb = cb; } observe(el) { el.resize = this.cb; } disconnect() {} },
    IntersectionObserver: MockIO,
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: { closedBy: "any" } },
    HTMLElement: class {}, Element: class {}, Node: class {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    fetch: async (url) => {
      fetchCalls.push(String(url));
      if (String(url).includes("as=image")) return {
        ok: true, status: 200,
        headers: { get: (k) => k === "X-File-Kind" ? "image" : null },
        blob: async () => new Blob(["image"]),
      };
      if (String(url).includes("big-report.html")) {
        return {
          ok: true, status: 200,
          headers: { get: (k) => ({ "X-File-Size": String(2537472), "X-File-Path": "~/reports/big-report.html" })[k] || null },
          body: { cancel: () => { canceledBodies++; } },
          text: async () => "<!doctype html><html><body>Big Report Body</body></html>",
        };
      }
      return {
        ok: true, status: 200,
        headers: { get: (k) => ({ "X-File-Size": "4096", "X-File-Path": "~/reports/small-card.html" })[k] || null },
        body: { cancel: () => { canceledBodies++; } },
        text: async () => "<!doctype html><html><body>Small Card</body></html>",
      };
    },
    document: {
      hidden: false, visibilityState: "visible",
      hasFocus: () => true,
      head: headEl, body: bodyEl, documentElement: docEl,
      addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev) { for (const fn of [...(docListeners.get(t) || [])]) fn({ preventDefault() {}, ...ev }); },
      querySelector(sel) { return !bootDone || sel.startsWith("#lb-") ? makeEl("div") : null; },
      querySelectorAll() { return []; },
      getElementById() { return makeEl("div"); },
      createElement(tag) {
        const e = makeEl(tag);
        if (String(tag).toLowerCase() === "iframe") {
          e.contentWindow = { postMessage() {} };
          e.srcdoc = "";
        }
        return e;
      },
      createDocumentFragment() { const f = makeEl("#frag"); f.nodeType = 11; return f; },
    },
  };
  ctx.window = ctx; ctx.globalThis = ctx; ctx.self = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  vm.runInContext(injected, ctx, { filename: label + "/app.js" });
  bootDone = true;
  const H = ctx.__H;
  const viewerScripts = () => headEl.children.filter((el) => el.src?.includes("app-viewer.js"));
  function loadViewer() {
    const src = bundle.readWebAppViewerJS(".",
      "  Object.assign(globalThis.__H, { mountHtmlCard, htmlCardFrames, handleRichCardMessage });\n");
    vm.runInContext(src, ctx, { filename: label + "/app-viewer.js" });
    viewerScripts()[0].dispatch("load");
  }

  function advance(ms) {
    nowMs += ms;
    let guard = 0;
    while (guard++ < 30) {
      const due = [...timers.entries()].filter(([, t]) => t.due <= nowMs);
      if (!due.length) break;
      for (const [id, t] of due) { timers.delete(id); t.fn(); }
    }
  }

  function makeFileCard(filePath, hash) {
    const card = makeEl("section");
    card.className = "snap-card rv-card rv-html-card is-pending";
    card.setAttribute("data-rv-kind", "html-file");
    card.setAttribute("data-rv-path", filePath);
    card.setAttribute("data-rv-hash", hash);
    const stage = makeEl("div");
    stage.className = "rv-html-stage";
    stage.setAttribute("data-rv-stage", "");
    const sk = makeEl("div");
    sk.className = "rv-html-skeleton";
    stage.appendChild(sk);
    card.appendChild(stage);
    return { card, stage };
  }

  const viewer = makeEl("div");
  viewer.className = "viewer chatbg";
  bodyEl.appendChild(viewer);

  // Case 1: Fast-scroll fly-by past big HTML attachment -> ZERO fetch, ZERO iframe!
  const big1 = makeFileCard("~/reports/big-report.html", "h-big-1");
  viewer.appendChild(big1.card);
  H.observeRichVisuals(viewer);
  const fileIO = ioList.find((io) => io.targets.has(big1.card));
  assert.ok(fileIO, label + ": html-file card observed by dedicated html-file IO");
  assert.equal(fileIO.opts.rootMargin, "80px 0px", label + ": html-file IO uses tight 80px rootMargin");

  viewer.classList.add("is-scrolling");
  viewer.dispatch("scroll");
  fileIO.emit(big1.card, true);
  advance(60);
  viewer.dispatch("scroll");
  fileIO.emit(big1.card, false); // flew past viewport before settling!
  viewer.classList.remove("is-scrolling");
  viewer.dispatch("scrollend");
  advance(300);
  assert.equal(fetchCalls.length, 0, label + ": fast-scroll fly-by must issue 0 /api/file fetches");
  assert.equal(big1.stage.querySelector("iframe"), null, label + ": fast-scroll fly-by must mount 0 iframes");
  assert.equal(viewerScripts().length, 0, label + ": fast-scroll fly-by must not request the viewer");

  return Promise.resolve().then(async () => {
    // Image outputs share the observer, but can paint before the viewer has even been requested.
    ctx.Image = function() { return Object.assign(makeEl("img"), { decode: async () => {} }); };
    const thread = makeEl("div");
    thread.id = "thread";
    thread.className = "thread";
    viewer.appendChild(thread);
    await loadPicture(showPicture("cold-image"));
    assert.match(fetchCalls.shift(), /as=image/);
    assert.equal(viewerScripts().length, 0, label + ": image previews must not request the viewer");
    thread.remove();

    // Case 2: User scrolls back and STOPS on big 2.4 MiB HTML attachment -> early cancel + quiet click placeholder!
    fileIO.emit(big1.card, true);
    advance(200);
    assert.equal(viewerScripts().length, 1, label + ": settled card requests the viewer");
    viewerScripts()[0].dispatch("error");
    await new Promise((r) => setImmediate(r));
    assert.equal(fetchCalls.length, 0, label + ": no file fetch when viewer failed");
    const retry = big1.stage.querySelector("button");
    assert.ok(retry?.textContent, label + ": failed viewer can be retried in place");
    assert.equal(big1.card.classList.contains("is-pending"), false, label + ": a failed load must not block scroll settling");
    retry.dispatch("click");
    const stale = makeFileCard("~/reports/stale.html", "h-stale");
    viewer.appendChild(stale.card);
    H.observeRichVisuals(stale.card);
    fileIO.emit(stale.card, true);
    advance(200);
    assert.equal(viewerScripts().length, 1, label + ": concurrent cards share the retry");
    H.disposeHtmlCard(stale.card);
    loadViewer();
    await new Promise((r) => setImmediate(r));
    assert.equal(stale.stage.querySelector("iframe"), null, label + ": disposed card cannot resume after viewer loads");
    stale.card.remove();
    assert.equal(fetchCalls.length, 1, label + ": settled dwell probes big HTML header once");
    assert.equal(canceledBodies, 1, label + ": large HTML auto-probe cancels response body early via X-File-Size");
    assert.equal(big1.stage.querySelector("iframe"), null, label + ": large HTML (>512 KiB) must NOT auto-mount iframe");
    assert.equal(big1.card.classList.contains("is-deferred"), true, label + ": large HTML transitions to .is-deferred");
    assert.equal(big1.card.classList.contains("is-pending"), false, label + ": deferred card drops .is-pending so jump settle never stalls");
    const deferBtn = big1.stage.querySelector("[data-rv-load-html]");
    assert.ok(deferBtn, label + ": renders accessible click-to-preview button");
    assert.ok(big1.stage.innerHTML.includes("2.4 MB") && big1.stage.innerHTML.includes("big-report.html"), label + ": placeholder shows filename and formatted size");

    // SSE re-render preserves deferred state without re-fetching
    const freshWrap = makeEl("div");
    const freshBig = makeFileCard("~/reports/big-report.html", "h-big-1");
    freshWrap.appendChild(freshBig.card);
    H.carryRichVisualState(viewer, freshWrap);
    assert.equal(freshBig.card.classList.contains("is-deferred"), true, label + ": carryRichVisualState preserves deferred state");

    // Case 2b: Cached height from rvHeightCache must be cleared when remounting into deferred state
    const cachedBig = makeFileCard("~/reports/big-report.html", "h-big-cached");
    const cachedKey = H.rvHeightKey(cachedBig.card);
    assert.ok(cachedKey, label + ": rvHeightKey returns cache key for html-file card");
    H.rvHeightCache.set(cachedKey, 380);
    await H.mountHtmlCard(cachedBig.card, false);
    assert.equal(cachedBig.card.classList.contains("is-deferred"), true, label + ": remounted big HTML returns to .is-deferred");
    assert.equal(cachedBig.stage.style.height, "", label + ": deferLargeHtmlCard clears stale inline stage.style.height from rvHeightCache");

    // Clicking the placeholder force-mounts the sandboxed iframe cleanly
    ctx.document.dispatch("click", { target: deferBtn });
    await new Promise((r) => setImmediate(r));
    assert.equal(fetchCalls.length, 2, label + ": click fetches full HTML body on demand");
    assert.ok(big1.stage.querySelector("iframe"), label + ": click mounts sandboxed iframe");
    assert.equal(big1.card.classList.contains("is-deferred"), false, label + ": click clears .is-deferred");

    // Case 3: Small HTML file (<= 512 KiB) mounts smoothly once scroll settles!
    const small = makeFileCard("~/reports/small-card.html", "h-small-1");
    viewer.appendChild(small.card);
    H.observeRichVisuals(viewer);
    viewer.classList.add("is-scrolling");
    viewer.dispatch("scroll");
    fileIO.emit(small.card, true);
    advance(100);
    assert.equal(small.stage.querySelector("iframe"), null, label + ": active scroll holds even small html-file mount");
    viewer.classList.remove("is-scrolling");
    viewer.dispatch("scrollend");
    await new Promise((r) => setImmediate(r));
    assert.ok(small.stage.querySelector("iframe"), label + ": small html-file mounts automatically on scrollend");

    // Only standalone local links in a completed personal reply become previews.
    const opts = { basePath: "/work/_", output: { machine: "desktop", at: 12345 } };
    const src = "前文\n[**点击打开 HTML，体验六种待处理样式**](/work/report.html)\n[查看六款对比截图](./图%20一.png)\n后文";
    const reply = H.md(src, opts);
    assert.match(reply, /前文.*data-output-path="\/work\/report.html".*>点击打开 HTML，体验六种待处理样式<.*data-output-path="\/work\/图 一.png".*>查看六款对比截图<.*后文/s);
    assert.equal(reply.match(/data-output-at="12345"/g).length, 2);
    assert.equal(reply.match(/data-html-note/g).length, 1, "a page can be annotated, a picture cannot");
    const directHTML = "/api/file?path=%2Fwork%2Freport.html&amp;machine=desktop&amp;as=html&amp;exact=1";
    const directImage = "/api/file?path=%2Fwork%2F%E5%9B%BE%20%E4%B8%80.png&amp;machine=desktop&amp;as=image&amp;inline=1&amp;exact=1";
    for (const href of [directHTML, directImage]) {
      assert.ok(reply.includes('<a class="reply-output-name" href="' + href + '" data-output-open'));
      assert.ok(reply.includes('<a class="rv-ico" href="' + href + '" target="_blank" rel="noopener noreferrer"'));
    }
    assert.doesNotMatch(reply, /#\/file\?|<button [^>]*class="rv-ico"/);
    const prose = H.md("对照[图](./图%20一.png)和[页面](report.html)。", opts);
    assert.ok(prose.includes(directImage) && prose.includes(directHTML));
    assert.equal(prose.match(/data-output-at="12345"/g).length, 2);
    for (const ext of ["md", "markdown", "csv", "tsv", "txt"]) {
      const doc = H.md("看[文件](./report." + ext + ")", opts);
      assert.ok(doc.includes('href="#/file?path=%2Fwork%2Freport.' + ext + '&amp;machine=desktop&amp;exact=1&amp;inline=1"'));
      assert.ok(doc.includes('data-output-open data-output-at="12345" data-output-machine="desktop"'));
    }
    assert.doesNotMatch(H.md("看[源码](./report.go)和[某一行](./report.md#L2)", opts), /data-output-open|data-output-at/);
    const peer = H.md("[页面](report.html)", { ...opts, output: { machine: "dev!peer", at: 1 } });
    assert.match(peer, /#\/file\?path=%2Fwork%2Freport\.html&amp;machine=dev%21peer&amp;exact=1&amp;inline=1/);
    assert.match(H.md(src, { ...opts, output: { machine: "laptop", at: 23456 } }), /data-output-machine="laptop" data-output-at="23456"/);
    assert.doesNotMatch(H.md(src, { basePath: opts.basePath }), /data-output-path/);
    assert.match(H.md("![图](a.png)", opts), /data-output-path="\/work\/a.png"/);
    const separate = "![a](a.png)\n![b](b.png)\n\n![c](c.png)";
    assert.equal(H.md(separate, opts).match(/data-output-machine="desktop"/g).length, 3);
    assert.match(H.md(separate, { basePath: opts.basePath }), /class="md-gallery /);
    assert.match(H.md("![a](a.png) ![b](b.png)", opts), /class="md-gallery /);
    for (const s of [
      "看[图](a.png)", "[图](a.png) 在此", "[文件](x.pdf)", "[站](https://site/a.html)", "[站](//site/a.png)",
      "[行](a.html#L2)", "[行](a.html:4)", "\x60[图](a.png)\x60", "\x60\x60\x60md\n[图](a.png)\n\x60\x60\x60",
      "| 文件 |\n| --- |\n| [图](a.png) |"
    ]) assert.doesNotMatch(H.md(s, opts), /data-output-path/, s);

    // A path-only cache hit on another machine must never supply a reply's HTML.
    const output = makeFileCard("~/reports/small-card.html", "h-peer");
    output.card.dataset.outputMachine = "dev!peer";
    output.stage.clientWidth = 600;
    const foot = makeEl("div");
    foot.className = "reply-output-foot";
    output.card.appendChild(foot);
    H.hubs.push({ key: "pe", url: "https://wrong-hub", token: "wrong" }, { key: "peer", url: "https://peer", token: "test" });
    viewer.appendChild(output.card);
    const before = fetchCalls.length;
    H.observeRichVisuals(viewer);
    assert.equal(fetchCalls.length, before);
    fileIO.emit(output.card, true);
    advance(200);
    await new Promise((r) => setImmediate(r));
    assert.equal(fetchCalls.length, before + 1);
    const request = new URL(fetchCalls.at(-1));
    assert.equal(request.origin, "https://peer");
    assert.equal(request.searchParams.get("machine"), "dev");
    assert.equal(request.searchParams.get("exact"), "1");
    const frame = output.stage.querySelector("iframe");
    assert.equal(frame.getAttribute("sandbox"), "allow-scripts");
    assert.match(frame.srcdoc, /Content-Security-Policy.*default-src 'none'.*Small Card/s);

    // Fit only a real overflow at the column's own width. Do not let content
    // relative to the viewport recursively increase the iframe's layout size.
    const rec = [...H.htmlCardFrames.values()].find((r) => r.iframe === frame);
    const measure = (viewport, width, height, clipped = false) => H.handleRichCardMessage({
      source: frame.contentWindow,
      data: { type: "calico:card-height", id: rec.frameId, token: rec.token, viewport, width, height, clipped },
    });
    measure(601, 603, 960); // fractional zoom and a 2px rounding overflow
    assert.equal(foot.childElementCount, 0);
    assert.equal(output.stage.style.height, "962px"); // CSS caps the stage, never shrink text to fit height
    measure(599, 1200, 640);
    assert.equal(frame.style.transform, "scale(0.5)");
    assert.equal(output.stage.style.height, "322px");
    measure(1200, 2400, 640);
    assert.equal(frame.style.width, "1200px");
    const zoom = foot.querySelector(".reply-output-zoom");
    zoom.onclick();
    assert.equal(frame.style.transform, "");
    zoom.onclick();
    assert.equal(frame.style.transform, "scale(0.5)");
    output.stage.clientWidth = 480;
    output.stage.resize();
    assert.equal(frame.style.transform, "scale(0.4)", "keep fitting while the column is dragged");
    advance(100);
    output.stage.clientWidth = 358;
    output.stage.resize();
    advance(100);
    assert.equal(frame.style.width, "1200px", "the earlier resize timer was cancelled");
    advance(100);
    assert.equal(frame.style.width, "", "recheck the breakpoint at the final column width");
    measure(1200, 2400, 640);
    assert.equal(frame.style.width, "", "ignore a late measurement from before resize");
    measure(358, 358, 720);
    assert.equal(zoom.hidden, true);
    assert.equal(frame.style.width, "", "responsive mobile layout returns to 1:1");
    measure(358, 1074, 720, true);
    assert.equal(frame.style.width, "1074px");
    measure(1074, 3222, 720, true);
    measure(358, 1074, 720, true);
    assert.equal(frame.style.width, "", "a clipped 300vw slide strip stays at 1:1 after remeasurement");
    H.disposeHtmlCard(output.card);
    assert.equal(foot.childElementCount, 0);

    // A hub-like marker in a local image name is never a routing instruction.
    viewer.appendChild(thread);
    function showPicture(hash = "picture") {
      const picture = makeEl("section"), stage = makeEl("button");
      picture.className = "reply-output rv-card is-pending";
      Object.assign(picture.dataset, { rvKind: "image-file", rvHash: hash, outputMachine: "", outputPath: "/work/!peer.png" });
      stage.className = "reply-output-image";
      Object.defineProperty(stage, "offsetHeight", { get: () => parseFloat(stage.style.height) || (stage.querySelector("img") ? 460 : 72) });
      picture.appendChild(stage);
      thread.replaceChildren(picture);
      H.observeRichVisuals(picture);
      return { picture, stage };
    }
    async function loadPicture({ picture, stage }) {
      ioList.find((io) => io.targets.has(picture)).emit(picture, true);
      await new Promise((r) => setImmediate(r));
      assert.ok(stage.querySelector("img"));
    }
    const first = showPicture();
    assert.equal(fetchCalls.length, before + 1);
    // One screen of text plus the preview. At the bottom scrollTop equals the preview height.
    viewer.clientHeight = 600;
    Object.defineProperty(viewer, "scrollHeight", { get: () => viewer.clientHeight + thread.firstChild.firstChild.offsetHeight });
    let top = 72;
    Object.defineProperty(viewer, "scrollTop", {
      get: () => top,
      set: (v) => { top = Math.min(v, viewer.scrollHeight - viewer.clientHeight); },
    });
    H.armThreadBottomPin(thread);
    await loadPicture(first);
    assert.match(fetchCalls.at(-1), /^\/api\/file\?path=%2Fwork%2F!peer.png&as=image&w=\d+&exact=1$/);
    assert.equal(viewer.scrollTop, 460, "stay at the bottom as soon as the decoded image mounts, before the next timer");

    const back = showPicture();
    assert.equal(back.stage.offsetHeight, 460, "reopening reserves the image height before lazy loading");
    assert.equal(fetchCalls.length, before + 2);
    await loadPicture(back);
    assert.equal(back.stage.style.height, "", "a loaded image can resize with the column");

    viewer.dispatch("wheel");
    const reading = showPicture("reading");
    viewer.scrollTop = 42;
    await loadPicture(reading);
    assert.equal(viewer.scrollTop, 42, "respect a small scroll up while waiting for the image");
    const slow = showPicture("slow");
    viewer.scrollTop = 72;
    await loadPicture(slow);
    assert.equal(viewer.scrollTop, 460, "a late image still follows the bottom without a pin");
  });
}

(async () => {
  await verifyBundle("web", bundle.readWebAppJS("."), bundle.readWebAppCSS("."));
  console.log("OK: web HTML card lazy-mount & large-file defer verified");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeScript(t, "..", script)
	if err != nil {
		t.Fatalf("node verification failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK:") {
		t.Fatalf("unexpected node output: %s", string(out))
	}
}
