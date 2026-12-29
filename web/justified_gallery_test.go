package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJustifiedGalleryLayoutAndZeroCrop verifies the justified equal-height row
// engine across .file-gallery, .md-gallery, and .mine-media:
//   - Desktop 2L+1P (1440x900 + 1440x900 + 390x844) packs into 1 full row with
//     zero holes and 100% uncropped portrait/landscape aspect ratios.
//   - Mobile 390px wraps 2L+1P cleanly into [L] + [L, P] so no portrait tile
//     shrinks unreadable and zero horizontal overflow occurs.
//   - Standard 9:19.5 (390x844, 1179x2556) and 9:20 (1080x2400) screenshots
//     never clamp; extreme long screenshots (>1:2.25) and extreme panoramas
//     (>3.2:1) clamp gently with .is-clamped and top-aligned cover framing.
//   - Multi-image mixes (2, 3, 4, 5, 6+ images) wrap cleanly, cap incomplete
//     portrait tail rows without stretching full width, and preserve DOM node
//     identity across dimension arrival and container resize relayouts.
func TestJustifiedGalleryLayoutAndZeroCrop(t *testing.T) {
	t.Parallel()

	cssStr := string(AppCSS())
	for _, pair := range []struct {
		label string
		src   string
	}{
		{"web/app.css", cssStr},
	} {
		for _, needle := range []string{
			`:is(.md-gallery, .file-gallery)[data-justified="1"] {`,
			`max-inline-size: min(740px, 100%);`,
			`.gal-row {`,
			`inline-size: min(100%, calc(var(--row-max-h, var(--row-max-h-def, 286px)) * var(--row-ar, 2) + var(--row-gap, 0px)));`,
			`block-size: min(var(--row-max-h, var(--row-max-h-def, 286px)), max(0px, calc((100cqi - var(--row-gap, 0px)) / var(--row-ar, 2))));`,
			`[data-justified="1"] .gal-row > :is(.gal-tile, .thumb)::before`,
			`object-fit: cover;`,
			`object-position: top center;`,
			`.mine-group:has(> .mine-media[data-justified="1"]) { width: 100%; pointer-events: none; }`,
			`.mine-group:has(> .mine-media[data-justified="1"]) > * { pointer-events: auto; }`,
			`.mine-media[data-justified="1"] .gal-row { margin-inline-start: auto; --row-max-h-def: 258px; }`,
		} {
			if !strings.Contains(pair.src, needle) {
				t.Fatalf("%s missing required justified gallery CSS rule %q", pair.label, needle)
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

let bootDone = false;
function makeEl(tag = "DIV") {
  const attrs = new Map();
  const classes = new Set();
  const listeners = new Map();
  const styleMap = new Map();
  const rawDataset = {};
  const dataset = new Proxy(rawDataset, {
    get: (t, k) => t[k],
    set: (t, k, v) => { t[k] = String(v); attrs.set("data-" + k.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase()), String(v)); return true; },
    deleteProperty: (t, k) => { delete t[k]; attrs.delete("data-" + k.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase())); return true; },
  });
  const el = {
    nodeType: 1, tagName: tag.toUpperCase(), localName: tag.toLowerCase(),
    children: [], parentElement: null, parentNode: null, isConnected: true, hidden: false,
    clientWidth: 736, naturalWidth: 0, naturalHeight: 0, complete: false, width: 0, height: 0,
    dataset,
    classList: {
      add: (...cs) => cs.forEach((c) => c && classes.add(c)),
      remove: (...cs) => cs.forEach((c) => classes.delete(c)),
      toggle: (c, f) => { const on = f === undefined ? !classes.has(c) : !!f; if (on) classes.add(c); else classes.delete(c); return on; },
      contains: (c) => classes.has(c),
    },
    get className() { return [...classes].join(" "); },
    set className(v) { classes.clear(); String(v || "").split(/\s+/).filter(Boolean).forEach((c) => classes.add(c)); },
    style: {
      gridTemplateColumns: "",
      setProperty(k, v) { styleMap.set(k, String(v)); },
      getPropertyValue(k) { return styleMap.get(k) || ""; },
      removeProperty(k) { styleMap.delete(k); },
    },
    setAttribute(k, v) {
      attrs.set(k, String(v));
      if (k === "class") el.className = v;
      if (k.startsWith("data-")) rawDataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = String(v);
    },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    hasAttribute(k) { return attrs.has(k); },
    removeAttribute(k) {
      attrs.delete(k);
      if (k.startsWith("data-")) delete rawDataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())];
    },
    appendChild(ch) {
      if (ch.parentElement) ch.remove();
      ch.parentElement = el; ch.parentNode = el;
      el.children.push(ch);
      return ch;
    },
    insertBefore(ch, ref) {
      if (ch.parentElement) ch.remove();
      const idx = ref ? el.children.indexOf(ref) : -1;
      ch.parentElement = el; ch.parentNode = el;
      if (idx >= 0) el.children.splice(idx, 0, ch); else el.children.push(ch);
      return ch;
    },
    remove() {
      if (el.parentElement) {
        const i = el.parentElement.children.indexOf(el);
        if (i >= 0) el.parentElement.children.splice(i, 1);
      }
      el.parentElement = null; el.parentNode = null;
    },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener() {},
    closest(sel) {
      for (let cur = el; cur; cur = cur.parentElement) {
        if (sel.includes('[data-justified="1"]') && cur.dataset?.justified === "1") return cur;
        if (sel.includes(".file-gallery") && cur.classList.contains("file-gallery")) return cur;
        if (sel.includes(".mine-media") && cur.classList.contains("mine-media")) return cur;
      }
      return null;
    },
    querySelector(sel) {
      const hit = el.querySelectorAll(sel)[0] || null;
      return hit || (!bootDone ? makeEl("div") : null);
    },
    querySelectorAll(sel) {
      const out = [];
      const match = (n) => sel.split(",").map((s) => s.trim()).some((s) => {
        if (s === "img") return n.tagName === "IMG";
        if (s === ".gal-row") return n.classList.contains("gal-row");
        if (s === ".gal-tile") return n.classList.contains("gal-tile");
        if (s === ".thumb") return n.classList.contains("thumb");
        if (s === ".thumbs") return n.classList.contains("thumbs");
        if (s === ".gal-hidden-item") return n.classList.contains("gal-hidden-item");
        if (s === '[data-justified="1"]') return n.dataset?.justified === "1";
        return false;
      });
      const walk = (node) => {
        for (const ch of node.children) {
          if (match(ch)) out.push(ch);
          walk(ch);
        }
      };
      walk(el);
      return out;
    },
    contains(target) {
      for (let cur = target; cur; cur = cur.parentElement) if (cur === el) return true;
      return false;
    },
    getBoundingClientRect: () => ({ top: 0, bottom: 300, left: 0, right: el.clientWidth, width: el.clientWidth, height: 300 }),
    append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
    after() {}, focus() {}, blur() {},
  };
  return el;
}

const body = makeEl("body");
const docListeners = new Map();
const doc = {
  hidden: false, visibilityState: "visible",
  documentElement: makeEl("html"), body, head: makeEl("head"),
  createElement: (tag) => makeEl(tag),
  querySelector: () => makeEl("div"),
  querySelectorAll: (sel) => body.querySelectorAll(sel),
  addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener() {},
  dispatch(t, ev = {}) { for (const fn of (docListeners.get(t) || [])) fn({ preventDefault() {}, stopPropagation() {}, ...ev }); },
};

const ctx = {
  Date, Math, JSON, Number, String, Boolean, Array, Object, Map, Set, WeakSet, RegExp, Error, TypeError, Promise,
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
vm.runInContext(appSrc.replace(marker, [
  "  globalThis.__JG = {",
  "    ingestEntryFileMeta, galleryItemAspect, layoutJustifiedRows, relayoutJustifiedGallery,",
  "    renderEntryArtifacts, renderMdGallery, renderUserMedia, thumbDims,",
  "  };",
  "})();",
].join("\n")), ctx, { filename: "web/app.js" });
bootDone = true;
const J = ctx.__JG;

// 1. Aspect clamping: 390x844 (0.462), 1179x2556 (0.461), 1080x2400 (0.450) stay 100% uncropped;
//    extreme long (<0.445) & extreme wide (>3.2) clamp gently.
assert.equal(J.galleryItemAspect("", 390, 844).clamped, false, "390x844 mobile screenshot must NOT clamp");
assert.equal(J.galleryItemAspect("", 1179, 2556).clamped, false, "9:19.5 mobile screenshot must NOT clamp");
assert.equal(J.galleryItemAspect("", 1080, 2400).clamped, false, "9:20 mobile screenshot must NOT clamp");
assert.equal(J.galleryItemAspect("", 1440, 900).clamped, false, "1440x900 desktop screenshot must NOT clamp");
assert.equal(J.galleryItemAspect("", 2560, 1080).clamped, false, "21:9 ultrawide must NOT clamp");
const extTall = J.galleryItemAspect("", 390, 2400);
assert.equal(extTall.clamped, true, "extreme long screenshot (>1:2.25) clamps gently");
assert.equal(extTall.ar, 0.445, "extreme long screenshot clamps to 0.445");
const extWide = J.galleryItemAspect("", 2400, 300);
assert.equal(extWide.clamped, true, "extreme panorama (>3.2:1) clamps gently");
assert.equal(extWide.ar, 3.2, "extreme panorama clamps to 3.2");

// 2. Classic 2L + 1P (1440x900, 1440x900, 390x844):
//    - Desktop (W=736): packs all 3 into 1 full justified row, zero hole, ~198px height
//    - Mobile (W=358): wraps cleanly into [0] + [1, 2] so portrait stays >= 75px wide
const L = 1440 / 900, P = 390 / 844;
const desk3 = J.layoutJustifiedRows([L, L, P], 736);
assert.equal(desk3.length, 1, "desktop 2L+1P must fit in 1 justified row");
assert.deepEqual([...desk3[0].indices], [0, 1, 2]);
const deskH = (736 - desk3[0].gapSum) / desk3[0].sumR;
assert.ok(deskH > 180 && deskH < 215, "desktop 2L+1P height should be ~198px, got " + deskH);
assert.ok(deskH * P > 85, "desktop portrait tile width must be readable (>85px), got " + (deskH * P));

const mob3 = J.layoutJustifiedRows([L, L, P], 358);
assert.equal(mob3.length, 2, "mobile 358px 2L+1P must wrap into 2 rows");
assert.deepEqual([...mob3[0].indices], [0], "mobile row 1 shows first landscape full width");
assert.deepEqual([...mob3[1].indices], [1, 2], "mobile row 2 pairs landscape + portrait cleanly");
const mobRow2H = (358 - mob3[1].gapSum) / mob3[1].sumR;
assert.ok(mobRow2H * P >= 74, "mobile portrait width stays readable (>=74px), got " + (mobRow2H * P));

// 3. Portrait pair (2P) caps height cleanly without stretching full width, and scales
//    CSS Grid fr tracks so sum(fr) >= 1 (avoiding CSS Grid's <1fr partial-fill shrink).
const desk2P = J.layoutJustifiedRows([P, P], 736);
assert.equal(desk2P.length, 1);
const used2PW = desk2P[0].capH * desk2P[0].sumR + desk2P[0].gapSum;
assert.ok(used2PW < 340 && desk2P[0].capH <= 290, "2 portraits on desktop cap height and shrink row width cleanly: h=" + desk2P[0].capH + " w=" + used2PW);
const frSum2P = desk2P[0].gridCols.split(/\s+/).reduce((acc, tok) => acc + parseFloat(tok), 0);
assert.ok(frSum2P >= 1, "portrait-only row grid-template-columns fr sum must be >= 1 to fill 100% of row width, got " + desk2P[0].gridCols);
const soloP = J.layoutJustifiedRows([0.445], 736);
const frSumSoloP = soloP[0].gridCols.split(/\s+/).reduce((acc, tok) => acc + parseFloat(tok), 0);
assert.ok(frSumSoloP >= 1, "single clamped portrait row fr sum must be >= 1, got " + soloP[0].gridCols);

// 4. Multi-image mixes (4, 5, 6 images) produce balanced multi-row justified layouts
const mix5 = J.layoutJustifiedRows([L, L, P, 16 / 9, 9 / 20], 736);
assert.equal(mix5.length, 2, "5 mixed images on desktop form 2 rows");
assert.equal(mix5[0].indices.length + mix5[1].indices.length, 5);
const mix6 = J.layoutJustifiedRows([L, P, L, P, 1, 16 / 9], 736);
assert.equal(mix6.length, 2, "6 mixed images on desktop form 2 balanced rows");
assert.equal(mix6[0].indices.length + mix6[1].indices.length, 6);

// 5. HTML rendering (.file-gallery, .md-gallery, .mine-media) emits data-justified="1",
//    .gal-row, exact --tile-ar (never --thumb-ar on multi), and .is-clamped only for extremes.
const pL1 = "~/shots/desk1.png", pL2 = "~/shots/desk2.png", pMob = "~/shots/mob.png", pLong = "~/shots/long.png";
J.ingestEntryFileMeta([{
  id: "e1", role: "calico", text: "ok", files: [pL1, pL2, pMob, pLong],
  file_meta: [
    { path: pL1, w: 1440, h: 900 },
    { path: pL2, w: 1440, h: 900 },
    { path: pMob, w: 390, h: 844 },
    { path: pLong, w: 390, h: 2400 },
  ],
}]);

const fg3 = J.renderEntryArtifacts({ id: "e-fg3", role: "calico", text: "三图", files: [pL1, pL2, pMob] }, "");
assert.ok(fg3.includes('class="file-gallery is-3" data-count="3" data-justified="1"'), "file-gallery multi emits data-justified=1");
assert.equal((fg3.match(/class="gal-row"/g) || []).length, 1, "desktop 2L+1P renders 1 .gal-row on first paint");
assert.equal(fg3.includes("--thumb-ar"), false, "multi-image file-gallery must not emit --thumb-ar");
assert.equal(fg3.includes("is-clamped"), false, "normal 1440x900 + 390x844 must not get is-clamped");
assert.equal(fg3.includes("data-ar-pending"), false, "file_meta pre-seeded tiles have zero pending markers");

const fgLong = J.renderEntryArtifacts({ id: "e-fgl", role: "calico", text: "长图", files: [pL1, pLong] }, "");
assert.ok(fgLong.includes("file-gal-tile is-clamped"), "extreme long screenshot receives is-clamped");

const md3 = J.renderMdGallery([{ path: pL1, alt: "d1" }, { path: pL2, alt: "d2" }, { path: pMob, alt: "m" }]);
assert.ok(md3.includes('class="md-gallery is-3" data-count="3" data-justified="1"'), "md-gallery multi emits data-justified=1");
assert.equal((md3.match(/class="gal-row"/g) || []).length, 1, "md-gallery 2L+1P renders 1 .gal-row");

const user3 = J.renderUserMedia([pL1, pL2, pMob]);
assert.ok(user3.includes('class="mine-media is-grid-3" data-count="3" data-justified="1"'), "mine-media multi emits data-justified=1 while keeping is-grid-3");
assert.equal((user3.match(/class="gal-row"/g) || []).length, 1, "mine-media 2L+1P renders 1 .gal-row");
assert.equal(user3.includes("--thumb-ar"), false, "mine-media multi omits single-image --thumb-ar");

// 6. DOM relayout preserves exact tile & <img> node identity across viewport resize (736px -> 358px -> 736px)
//    and across async dimension arrival (pending -> loaded).
const galEl = makeEl("div");
galEl.className = "file-gallery is-3";
galEl.dataset.justified = "1";
galEl.dataset.galKind = "file";
const row0 = makeEl("div");
row0.className = "gal-row";
const tileEls = [pL1, pL2, pMob].map((p) => {
  const b = makeEl("button");
  b.className = "gal-tile thumb file-gal-tile";
  b.dataset.img = p;
  const im = makeEl("img");
  b.appendChild(im);
  row0.appendChild(b);
  return b;
});
const imgEls = tileEls.map((b) => b.children[0]);
galEl.appendChild(row0);
body.appendChild(galEl);

J.relayoutJustifiedGallery(galEl, 736);
assert.equal(galEl.querySelectorAll(".gal-row").length, 1, "relayout at 736px keeps 1 row");
J.relayoutJustifiedGallery(galEl, 358);
assert.equal(galEl.querySelectorAll(".gal-row").length, 2, "relayout at 358px wraps into 2 rows");
assert.deepEqual(galEl.querySelectorAll(".gal-tile"), tileEls, "relayout preserves exact tile DOM identities");
assert.deepEqual(galEl.querySelectorAll(".gal-tile").map((b) => b.children[0]), imgEls, "relayout preserves exact <img> DOM identities (zero reload/flash)");
J.relayoutJustifiedGallery(galEl, 736);
assert.equal(galEl.querySelectorAll(".gal-row").length, 1, "relayout back to 736px merges back to 1 row cleanly");

// Pending tile without file_meta resolves on load event
const pNew = "~/shots/late-mobile.png";
const galLate = makeEl("div");
galLate.className = "file-gallery is-2";
galLate.dataset.justified = "1";
galLate.dataset.galKind = "file";
const rLate = makeEl("div");
rLate.className = "gal-row";
const b1 = makeEl("button"); b1.className = "gal-tile thumb file-gal-tile"; b1.dataset.img = pL1; b1.appendChild(makeEl("img"));
const b2 = makeEl("button"); b2.className = "gal-tile thumb file-gal-tile"; b2.dataset.img = pNew; b2.setAttribute("data-ar-pending", "1");
const im2 = makeEl("img"); im2.naturalWidth = 390; im2.naturalHeight = 844;
b2.appendChild(im2);
rLate.appendChild(b1); rLate.appendChild(b2);
galLate.appendChild(rLate);
body.appendChild(galLate);

doc.dispatch("load", { target: im2 });
assert.equal(b2.hasAttribute("data-ar-pending"), false, "load clears data-ar-pending after relayout");
assert.equal(b2.style.getPropertyValue("--tile-ar"), "0.462085", "load updates --tile-ar to exact 390/844");
assert.equal(b2.classList.contains("is-clamped"), false, "late-loaded 390x844 is not clamped");

console.log("ALL_JUSTIFIED_GALLERY_CONTRACTS_OK");
`

	if out, err := runNodeScript(t, filepath.Join(".."), script, appJSPath); err != nil {
		t.Fatalf("justified gallery JS contract failed: %v\n%s", err, string(out))
	}
}
