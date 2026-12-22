package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestThumbShrinkWrapZeroGrayGap verifies that all single and inline thumbnail
// containers (Calico --file single-image gallery, standalone & inline Markdown
// local/remote images, and thread-drawer / standalone .thumb cards) shrink-wrap
// their exact natural aspect ratio via --thumb-ar / --thumb-nat-w without
// leaving WebKit/Blink gray pillarbox or letterbox gaps, while keeping
// multi-image grids, loading skeletons, and broken fallbacks intact.
func TestThumbShrinkWrapZeroGrayGap(t *testing.T) {
	t.Parallel()

	cssStr := string(AppCSS())

	for _, pair := range []struct {
		label string
		src   string
	}{
		{"web/app.css", cssStr},
	} {
		for _, needle := range []string{
			"--thumb-bx: 0px;",
			"--thumb-bx: 2px;",
			`:is(.thumb, .md-img-btn):not(.gal-tile)[style*="--thumb-ar"]:not(.broken),`,
			`calc(var(--thumb-max-h) * var(--thumb-ar) + var(--thumb-bx, 0px))`,
			`:is(.thumb, .md-img-btn):not(.gal-tile)[style*="--thumb-ar"]:has(img:not([src])):not(.broken)::before`,
			`:is(.thumb, .md-img-btn):not(.gal-tile)[style*="--thumb-ar"]:not(.broken) img`,
			`--gal-max-w: 460px; --gal-max-h: 300px;`,
			`--gal-max-w: 480px;`,
			`--gal-max-h: var(--fg-single-max-h);`,
			`:is(.md-gallery.is-1, .file-gallery.is-1) .gal-tile[style*="--thumb-ar"]:not(.broken)`,
			`calc(var(--gal-max-h) * var(--thumb-ar) + 2px)`,
			`:is(.md-gallery.is-1, .file-gallery.is-1) .gal-tile[style*="--thumb-ar"]:has(img:not([src])):not(.broken)::before`,
			`:is(.md-gallery.is-1, .file-gallery.is-1) .gal-tile[style*="--thumb-ar"]:not(.broken) img`,
		} {
			if !strings.Contains(pair.src, needle) {
				t.Fatalf("%s missing required shrink-wrap CSS rule %q", pair.label, needle)
			}
		}
	}

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "web", "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "web", "cache.js"), "utf8");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
  };
}
function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id, nodeType: 1, tagName: tag, value: "", textContent: "", innerHTML: "", hidden: false, disabled: false, open: false,
    className: "", title: "", dataset: {}, parentElement: null, parentNode: null,
    naturalWidth: 0, naturalHeight: 0, complete: false, width: 0, height: 0,
    style: {
      _p: new Map(),
      setProperty(k, v) { this._p.set(k, String(v)); },
      getPropertyValue(k) { return this._p.get(k) || ""; },
      removeProperty(k) { this._p.delete(k); },
    },
    classList: makeClassList(), children: [], isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) { for (const fn of (listeners.get(type) || [])) fn({ preventDefault() {}, stopPropagation() {}, ...ev }); },
    querySelector(sel) { return sel in el._qs ? el._qs[sel] : (el._qs[sel] = makeEl(id + ":" + sel)); },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k.startsWith("data-")) { const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase()); el.dataset[dk] = String(v); } },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest(sel) { return el._closest ? el._closest(sel) : null; },
    contains() { return false; },
    getBoundingClientRect: () => ({ top: 0, bottom: 400, left: 0, right: 1000, width: 1000, height: 400 }),
    appendChild(child) { child.parentElement = el; child.parentNode = el; el.children.push(child); return child; },
    insertBefore(child) { return el.appendChild(child); },
    remove() {
      if (el.parentElement) {
        const i = el.parentElement.children.indexOf(el);
        if (i >= 0) el.parentElement.children.splice(i, 1);
      }
      el.parentElement = null;
      el.parentNode = null;
    },
    focus() {}, blur() {}, append() {}, after() {},
  };
  return el;
}

const docListeners = new Map();
const docQueryAll = [];
const bySel = new Map();
const getEl = (sel) => {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    if (sel === "#login" || sel === "#file-view") el.hidden = true;
    bySel.set(sel, el);
  }
  return bySel.get(sel);
};
const doc = {
  hidden: false, visibilityState: "visible",
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  head: makeEl("head", "HEAD"),
  querySelector: (sel) => getEl(sel),
  querySelectorAll: (sel) => docQueryAll.filter((it) => it.sel.includes(sel) || sel.includes(it.sel)).map((it) => it.el),
  createElement: (tag) => makeEl("", tag.toUpperCase()),
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) { for (const fn of (docListeners.get(type) || [])) fn({ preventDefault() {}, stopPropagation() {}, ...ev }); },
};

const ctx = {
  Date, Math, JSON, Number, String, Boolean, Array, Object, Map, Set, RegExp, Error, TypeError, Promise,
  URL, URLSearchParams, encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
  console, document: doc,
  innerWidth: 1440, innerHeight: 900, scrollY: 0, scrollTo() {},
  performance: { now: () => 1000 },
  navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", maxTouchPoints: 0 },
  location: { hash: "#/calico", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/#/calico", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "", lineHeight: "21px" }),
  EventSource: class { close() {} addEventListener() {} },
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  AbortController: globalThis.AbortController,
  Event: globalThis.Event || class Event { constructor(t) { this.type = t; } },
  CustomEvent: globalThis.CustomEvent || class CustomEvent { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  HTMLElement: class {}, HTMLDialogElement: class {}, Element: class {},
  Notification: class { static permission = "default"; },
  CSS: { escape: (s) => String(s) },
  requestAnimationFrame: (fn) => { fn(); return 1; },
  cancelAnimationFrame() {},
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => null }, json: async () => ({}), text: async () => "{}" }),
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker));
const expose = [
  "  globalThis.__T = {",
  "    ingestEntryFileMeta, renderEntryArtifacts, degradeFileGalleryTile, renderMdGallery, md,",
  "    userText, syncThumbAspect, observeThumbs, thumbDims,",
  "  };",
  "})();",
].join("\n");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__T;

// 1. Single --file Calico attachment pre-seeds --thumb-ar / --thumb-nat-w on first paint;
//    2-image gallery omits --thumb-ar to keep 4:3 grid untouched.
const chartPath = "~/shots/chart-2400x2070.png";
const portPath = "~/shots/port-900x1600.png";
const tinyPath = "~/shots/tiny-120x90.png";
T.ingestEntryFileMeta([
  {
    id: "e1", role: "calico", text: "chart", files: [chartPath],
    file_meta: [
      { path: chartPath, w: 2400, h: 2070 },
      { path: portPath, w: 900, h: 1600 },
      { path: tinyPath, w: 120, h: 90 },
    ],
  },
]);
const singleFileHtml = T.renderEntryArtifacts({ id: "e1", role: "calico", text: "chart", files: [chartPath] }, "");
assert.ok(singleFileHtml.includes('class="file-gallery is-1"'), "single --file renders .file-gallery.is-1");
assert.ok(singleFileHtml.includes('style="--thumb-ar:1.15942;--thumb-nat-w:2400px"'), "single --file tile emits exact --thumb-ar & --thumb-nat-w: " + singleFileHtml);
assert.ok(singleFileHtml.includes('width="2400" height="2070"'), "single --file img emits explicit width/height");

const multiFileHtml = T.renderEntryArtifacts({ id: "e2", role: "calico", text: "pair", files: [chartPath, portPath] }, "");
assert.ok(multiFileHtml.includes('class="file-gallery is-2"'), "2-file renders .file-gallery.is-2");
assert.equal(multiFileHtml.includes("--thumb-ar"), false, "multi-image file gallery must not emit single-image --thumb-ar");

// 2. Single --file attachment WITHOUT backend file_meta backfills on load AND invalidates artifact cache.
const noMetaPath = "~/shots/nometa-2400x2070.png";
const noMetaEntry = { id: "e3", role: "calico", text: "no meta", files: [noMetaPath] };
const beforeLoadHtml = T.renderEntryArtifacts(noMetaEntry, "");
assert.equal(beforeLoadHtml.includes("--thumb-ar"), false, "no-meta tile omits --thumb-ar before load");

const noMetaBtn = makeEl("nm-btn", "BUTTON");
noMetaBtn.classList.add("gal-tile", "thumb", "file-gal-tile");
noMetaBtn.dataset.img = noMetaPath;
const noMetaImg = makeEl("nm-img", "IMG");
noMetaImg.classList.add("file-gal-img", "is-img-loading");
noMetaImg.naturalWidth = 2400;
noMetaImg.naturalHeight = 2070;
noMetaImg.setAttribute("src", "blob:nometa");
noMetaBtn.appendChild(noMetaImg);
doc.dispatch("load", { target: noMetaImg });
assert.equal(noMetaBtn.style.getPropertyValue("--thumb-ar"), "1.15942", "no-meta tile stamps --thumb-ar on load");
assert.equal(noMetaBtn.style.getPropertyValue("--thumb-nat-w"), "2400px", "no-meta tile stamps --thumb-nat-w on load");
const afterLoadHtml = T.renderEntryArtifacts(noMetaEntry, "");
assert.ok(afterLoadHtml.includes('style="--thumb-ar:1.15942;--thumb-nat-w:2400px"'), "subsequent renderEntryArtifacts refreshes cache with --thumb-ar");

// 3. Degrading a 2-image file-gallery down to 1 surviving tile stamps --thumb-ar on the survivor.
const wrap = makeEl("wrap", "DIV");
wrap.dataset.fileGalleryWrap = "";
wrap._qs[".file-gallery-fallbacks"] = null;
const gal = makeEl("gal", "DIV");
gal.classList.add("file-gallery", "is-2");
wrap.appendChild(gal);
const badTile = makeEl("bad-tile", "BUTTON");
badTile.classList.add("gal-tile", "thumb", "file-gal-tile");
badTile.dataset.img = "~/shots/missing.png";
badTile.dataset.fileName = "missing.png";
badTile.dataset.fileExt = "png";
badTile._closest = (sel) => (sel.includes(".file-gallery") ? gal : null);
const goodTile = makeEl("good-tile", "BUTTON");
goodTile.classList.add("gal-tile", "thumb", "file-gal-tile");
goodTile.dataset.img = portPath;
goodTile.dataset.fileName = "port-900x1600.png";
const goodImg = makeEl("good-img", "IMG");
goodImg.naturalWidth = 900;
goodImg.naturalHeight = 1600;
goodTile.appendChild(goodImg);
goodTile._qs["img"] = goodImg;
gal.appendChild(badTile);
gal.appendChild(goodTile);
gal._closest = (sel) => (sel.includes("data-file-gallery-wrap") ? wrap : null);
gal.querySelectorAll = (sel) => (sel === ".gal-tile" ? gal.children.filter((c) => c.classList.contains("gal-tile")) : []);
T.degradeFileGalleryTile(badTile);
assert.equal(gal.classList.contains("is-1"), true, "degraded 2-image gallery switches to .is-1");
assert.equal(goodTile.style.getPropertyValue("--thumb-ar"), "0.5625", "surviving single tile receives --thumb-ar after degradation");
assert.equal(goodTile.style.getPropertyValue("--thumb-nat-w"), "900px", "surviving single tile receives --thumb-nat-w after degradation");

// 4. Standalone Markdown single local image uses --thumb-ar (not inline aspect-ratio) & multi-image omits it.
const mdSingleLocal = T.renderMdGallery([{ path: chartPath, alt: "Chart" }]);
assert.ok(mdSingleLocal.includes('class="md-gallery is-1"'), "standalone markdown single renders .md-gallery.is-1");
assert.ok(mdSingleLocal.includes('style="--thumb-ar:1.15942;--thumb-nat-w:2400px"'), "md-gallery.is-1 local emits --thumb-ar & --thumb-nat-w");
assert.equal(mdSingleLocal.includes("style=\"aspect-ratio:"), false, "md-gallery.is-1 must not emit legacy inline aspect-ratio");
const mdMultiLocal = T.renderMdGallery([{ path: chartPath, alt: "A" }, { path: portPath, alt: "B" }]);
assert.equal(mdMultiLocal.includes("--thumb-ar"), false, "md-gallery.is-2 must not emit single-image --thumb-ar");

// 5. External HTTP .md-img-btn (both standalone gallery & inline prose) stamps --thumb-ar on load & caches for re-render.
const extUrl = "https://example.com/chart-2400x2070.png";
const mdExtSrc = "![Remote](" + extUrl + ")";
const mdExtBefore = T.md(mdExtSrc);
assert.ok(mdExtBefore.includes('class="gal-tile md-img-btn"'), "standalone external image renders .md-img-btn");
assert.equal(mdExtBefore.includes("--thumb-ar"), false, "unloaded external image omits --thumb-ar before load");

const extBtn = makeEl("ext-btn", "BUTTON");
extBtn.classList.add("gal-tile", "md-img-btn");
extBtn.dataset.imgUrl = extUrl;
const extImg = makeEl("ext-img", "IMG");
extImg.classList.add("md-img", "is-img-loading");
extImg.naturalWidth = 2400;
extImg.naturalHeight = 2070;
extImg.setAttribute("src", extUrl);
extBtn.appendChild(extImg);
doc.dispatch("load", { target: extImg });
assert.equal(extBtn.style.getPropertyValue("--thumb-ar"), "1.15942", "external .md-img-btn stamps --thumb-ar on load");
assert.equal(extBtn.style.getPropertyValue("--thumb-nat-w"), "2400px", "external .md-img-btn stamps --thumb-nat-w on load");
assert.equal(extImg.getAttribute("width"), "2400", "external .md-img-btn img stamps natural width");

const mdExtAfter = T.md(mdExtSrc);
assert.ok(mdExtAfter.includes('style="--thumb-ar:1.15942;--thumb-nat-w:2400px"'), "invalidated mdCache re-renders external gallery with --thumb-ar");
assert.ok(mdExtAfter.includes('width="2400" height="2070"'), "re-rendered external gallery emits width/height");

// 6. Inline Markdown local (.thumb.md-thumb) and remote (.md-img-btn) emit --thumb-ar when known.
const mdInline = T.md("看图 ![p](" + portPath + ") 与 ![r](" + extUrl + ") 还有 ![t](" + tinyPath + ")");
assert.ok(mdInline.includes('class="thumb md-thumb"') && mdInline.includes('style="--thumb-ar:0.5625;--thumb-nat-w:900px"'), "inline local .thumb.md-thumb emits portrait --thumb-ar");
assert.ok(mdInline.includes('class="md-img-btn"') && mdInline.includes('style="--thumb-ar:1.15942;--thumb-nat-w:2400px"'), "inline remote .md-img-btn emits cached --thumb-ar");
assert.ok(mdInline.includes('style="--thumb-ar:1.333333;--thumb-nat-w:120px"'), "inline tiny image emits --thumb-nat-w:120px");

// 7. Thread drawer userText multi-image thumbs emit --thumb-ar cleanly for each image.
const tdUserHtml = T.userText("双图测试\n\n附件：\n" + chartPath + "\n" + portPath);
assert.ok(tdUserHtml.includes('style="--thumb-ar:1.15942;--thumb-nat-w:2400px"'), "userText first thumb emits --thumb-ar");
assert.ok(tdUserHtml.includes('style="--thumb-ar:0.5625;--thumb-nat-w:900px"'), "userText second thumb emits --thumb-ar");

console.log("ALL_THUMB_SHRINKWRAP_CONTRACTS_OK");
`

	if out, err := runNodeScript(t, filepath.Join(".."), script, appJSPath); err != nil {
		t.Fatalf("thumb shrink-wrap JS contract failed: %v\n%s", err, string(out))
	}
}
