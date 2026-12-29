package web

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGalleryThumbExtensionGuardCSS(t *testing.T) {
	t.Parallel()

	sources, files := loadGuardedCSSSources(t)

	requiredProps := map[string]string{
		"user-select":         "none",
		"-webkit-user-select": "none",
		"-webkit-user-drag":   "none",
	}
	foundThumb := map[string]bool{}
	foundMdImgBtn := map[string]bool{}

	for _, file := range files {
		for _, d := range parseCSSDecls(file, sources[file]) {
			sels := strings.Split(d.selector, ",")
			for _, rawSel := range sels {
				sel := normalizeCSSWhitespace(rawSel)
				if (sel == ".thumb img" || sel == ".md-img-btn img") && d.prop == "pointer-events" {
					t.Errorf("%s:%d: %q must not set pointer-events: %s (a right click must reach the image)", d.file, d.line, sel, d.val)
				}
				if sel == ".thumb img" {
					if want, ok := requiredProps[d.prop]; ok && d.val == want {
						foundThumb[d.prop] = true
					}
				}
				if sel == ".md-img-btn img" {
					if want, ok := requiredProps[d.prop]; ok && d.val == want {
						foundMdImgBtn[d.prop] = true
					}
				}
				if d.prop == "pointer-events" && strings.HasPrefix(d.val, "none") {
					for _, protected := range []string{".lb-img", "#lb-img", "dialog.lightbox img", ".fv-img img", ".rv-img img"} {
						if strings.Contains(sel, protected) {
							t.Errorf("%s:%d: %q must not set pointer-events: %s (would break Lightbox or standalone image interaction)", d.file, d.line, sel, d.val)
						}
					}
				}
			}
		}
	}

	for prop, want := range requiredProps {
		if !foundThumb[prop] {
			t.Errorf("missing required CSS guard: .thumb img { %s: %s; }", prop, want)
		}
		if !foundMdImgBtn[prop] {
			t.Errorf("missing required CSS guard: .md-img-btn img { %s: %s; }", prop, want)
		}
	}

	indexHTML, err := rawFS.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	if !strings.Contains(string(indexHTML), `<img class="lb-img" id="lb-img"`) {
		t.Errorf("web/index.html must keep full-size Lightbox #lb-img distinct from thumbnail classes")
	}
}

func TestGalleryThumbClickExtensionGuardRuntime(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..")
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.cwd();
const { readWebInlinedAppJS } = require(path.resolve(root, "scripts/web-bundle.cjs"));
const webAppJS = readWebInlinedAppJS(root);
const i18nSrc = fs.readFileSync(path.resolve(root, "web/i18n.js"), "utf8");

function attrToDatasetKey(name) {
  return name.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
}
function datasetKeyToAttr(key) {
  return "data-" + String(key).replace(/[A-Z]/g, (c) => "-" + c.toLowerCase());
}
function isCaptureOpt(opts) {
  if (typeof opts === "boolean") return opts;
  return !!(opts && typeof opts === "object" && opts.capture);
}

function runSuite(label, appSrc) {
  let bootFinished = false;
  const byId = new Map();
  const docCap = new Map();
  const docBub = new Map();
  const winCap = new Map();
  const winBub = new Map();

  function addTo(map, type, fn) {
    if (!map.has(type)) map.set(type, []);
    map.get(type).push(fn);
  }
  function removeFrom(map, type, fn) {
    const list = map.get(type);
    if (!list) return;
    const i = list.indexOf(fn);
    if (i >= 0) list.splice(i, 1);
  }

  function makeEl(tag = "div") {
    const attrs = new Map();
    const capListeners = new Map();
    const bubListeners = new Map();
    const classSet = new Set();
    const rawDataset = {};
    const dataset = new Proxy(rawDataset, {
      get(t, k) { return t[k]; },
      set(t, k, v) {
        t[k] = String(v);
        attrs.set(datasetKeyToAttr(k), String(v));
        return true;
      },
      deleteProperty(t, k) {
        delete t[k];
        attrs.delete(datasetKeyToAttr(k));
        return true;
      },
    });
    const el = {
      tagName: String(tag).toUpperCase(),
      localName: String(tag).toLowerCase(),
      nodeType: 1,
      hidden: false,
      open: false,
      disabled: false,
      tabIndex: 0,
      href: "",
      _src: "",
      _html: "",
      _text: "",
      width: 0,
      height: 0,
      naturalWidth: 0,
      naturalHeight: 0,
      complete: true,
      children: [],
      parentNode: null,
      parentElement: null,
      dataset,
      _capListeners: capListeners,
      _bubListeners: bubListeners,
      style: {
        _props: new Map(),
        setProperty(k, v) { this._props.set(k, String(v)); },
        getPropertyValue(k) { return this._props.get(k) || ""; },
        removeProperty(k) { this._props.delete(k); },
        transform: "",
      },
      get src() { return this._src; },
      set src(v) {
        this._src = String(v || "");
        if (this._src) attrs.set("src", this._src);
        else attrs.delete("src");
      },
      get currentSrc() { return this._src; },
      get className() { return [...classSet].join(" "); },
      set className(v) {
        classSet.clear();
        for (const c of String(v || "").trim().split(/\s+/).filter(Boolean)) classSet.add(c);
      },
      classList: {
        add(...cs) { for (const c of cs) if (c) classSet.add(c); },
        remove(...cs) { for (const c of cs) classSet.delete(c); },
        toggle(c, force) {
          if (force === undefined) { if (classSet.has(c)) { classSet.delete(c); return false; } classSet.add(c); return true; }
          if (force) { classSet.add(c); return true; }
          classSet.delete(c); return false;
        },
        contains(c) { return classSet.has(c); },
      },
      get isConnected() { return true; },
      get childNodes() { return this.children; },
      get childElementCount() { return this.children.length; },
      get firstChild() { return this.children[0] || null; },
      get nextSibling() {
        const p = this.parentNode;
        if (!p) return null;
        const idx = p.children.indexOf(this);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get innerHTML() { return this._html; },
      set innerHTML(v) { this._html = String(v || ""); this.children = []; },
      get textContent() { return this._text; },
      set textContent(v) { this._text = String(v || ""); },
      setAttribute(k, v) {
        const lk = String(k).toLowerCase();
        attrs.set(lk, String(v));
        if (lk === "id") byId.set(String(v), el);
        else if (lk === "class") el.className = String(v);
        else if (lk === "src") el._src = String(v);
        else if (lk === "hidden") el.hidden = true;
        else if (lk.startsWith("data-")) rawDataset[attrToDatasetKey(lk)] = String(v);
      },
      getAttribute(k) {
        const lk = String(k).toLowerCase();
        if (lk === "src") return el._src || null;
        return attrs.has(lk) ? attrs.get(lk) : null;
      },
      hasAttribute(k) { return attrs.has(String(k).toLowerCase()); },
      removeAttribute(k) {
        const lk = String(k).toLowerCase();
        attrs.delete(lk);
        if (lk === "src") el._src = "";
        if (lk === "hidden") el.hidden = false;
        if (lk.startsWith("data-")) delete rawDataset[attrToDatasetKey(lk)];
      },
      appendChild(child) {
        if (!child) return child;
        if (child.parentNode) child.remove();
        child.parentNode = el;
        child.parentElement = el;
        el.children.push(child);
        return child;
      },
      append(...nodes) { for (const n of nodes) if (n && typeof n === "object") el.appendChild(n); },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.parentNode) child.remove();
        child.parentNode = el;
        child.parentElement = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      remove() {
        const p = el.parentNode;
        if (!p) return;
        const idx = p.children.indexOf(el);
        if (idx >= 0) p.children.splice(idx, 1);
        el.parentNode = null;
        el.parentElement = null;
      },
      matches(sel) {
        for (const part of String(sel).split(",").map((s) => s.trim()).filter(Boolean)) {
          if (matchesSimple(el, part)) return true;
        }
        return false;
      },
      closest(sel) {
        let cur = el;
        while (cur) {
          if (cur.matches(sel)) return cur;
          cur = cur.parentElement;
        }
        return null;
      },
      querySelectorAll(sel) {
        const out = [];
        const parts = String(sel).split(",").map((s) => s.trim()).filter(Boolean);
        const walk = (node) => {
          for (const ch of node.children) {
            for (const p of parts) {
              if (matchesChain(ch, p, el)) { out.push(ch); break; }
            }
            walk(ch);
          }
        };
        walk(el);
        return out;
      },
      querySelector(sel) { return el.querySelectorAll(sel)[0] || (!bootFinished ? makeEl("div") : null); },
      addEventListener(type, fn, opts) {
        addTo(isCaptureOpt(opts) ? capListeners : bubListeners, type, fn);
      },
      removeEventListener(type, fn, opts) {
        removeFrom(isCaptureOpt(opts) ? capListeners : bubListeners, type, fn);
      },
      dispatchEvent(ev) {
        return dispatchDomEvent(el, ev);
      },
      showModal() { el.open = true; },
      close() {
        if (!el.open) return;
        el.open = false;
        dispatchDomEvent(el, { type: "close", bubbles: false });
      },
      focus() {},
      blur() {},
      setPointerCapture() {},
      getAnimations: () => [],
      getBoundingClientRect: () => ({ left: 0, top: 0, width: 320, height: 240, right: 320, bottom: 240 }),
    };
    return el;
  }

  function matchesSimple(el, sel) {
    let s = sel.trim();
    if (!s) return false;
    const tagMatch = s.match(/^[a-zA-Z0-9_-]+/);
    if (tagMatch) {
      if (el.localName !== tagMatch[0].toLowerCase()) return false;
      s = s.slice(tagMatch[0].length);
    }
    while (s.length) {
      if (s[0] === ".") {
        const m = s.match(/^\.([A-Za-z0-9_-]+)/);
        if (!m || !el.classList.contains(m[1])) return false;
        s = s.slice(m[0].length);
      } else if (s[0] === "#") {
        const m = s.match(/^#([A-Za-z0-9_-]+)/);
        if (!m || el.getAttribute("id") !== m[1]) return false;
        s = s.slice(m[0].length);
      } else if (s[0] === "[") {
        const m = s.match(/^\[([A-Za-z0-9_-]+)(?:="([^"]*)")?\]/);
        if (!m) return false;
        const k = m[1].toLowerCase();
        if (m[2] !== undefined) {
          if (el.getAttribute(k) !== m[2]) return false;
        } else {
          if (!el.hasAttribute(k)) return false;
        }
        s = s.slice(m[0].length);
      } else {
        return false;
      }
    }
    return true;
  }

  function matchesChain(el, chain, stopRoot) {
    const segs = chain.trim().split(/\s+/).filter(Boolean);
    if (!segs.length) return false;
    if (!matchesSimple(el, segs[segs.length - 1])) return false;
    let cur = el.parentElement;
    for (let i = segs.length - 2; i >= 0; i--) {
      let found = false;
      while (cur && cur !== stopRoot) {
        if (matchesSimple(cur, segs[i])) { found = true; cur = cur.parentElement; break; }
        cur = cur.parentElement;
      }
      if (!found) return false;
    }
    return true;
  }

  function parseHtmlInto(parent, html) {
    parent.children = [];
    const stack = [parent];
    const re = /<\/([a-zA-Z0-9-]+)>|<([a-zA-Z0-9-]+)([^>]*)>|([^<]+)/g;
    const voids = new Set(["img", "br", "hr", "input", "meta", "link", "source"]);
    let m;
    while ((m = re.exec(html)) !== null) {
      if (m[1]) {
        if (stack.length > 1) stack.pop();
      } else if (m[2]) {
        const tag = m[2].toLowerCase();
        const attrStr = m[3] || "";
        const selfClose = attrStr.trim().endsWith("/") || voids.has(tag);
        const node = makeEl(tag);
        const attrRe = /([A-Za-z0-9:_-]+)(?:="([^"]*)")?/g;
        let am;
        while ((am = attrRe.exec(attrStr)) !== null) {
          if (am[1] === "/") continue;
          const val = am[2] !== undefined ? am[2].replace(/&quot;/g, '"').replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">") : "";
          node.setAttribute(am[1], val);
        }
        stack[stack.length - 1].appendChild(node);
        if (!selfClose) stack.push(node);
      } else if (m[4]) {
        stack[stack.length - 1]._text += m[4];
      }
    }
  }

  const bodyEl = makeEl("body");
  const headEl = makeEl("head");
  const docEl = makeEl("html");
  docEl.appendChild(headEl);
  docEl.appendChild(bodyEl);

  // Full 3-phase DOM event propagation: window/doc/ancestors capture -> target -> ancestors/doc/window bubble.
  function dispatchDomEvent(targetEl, rawEv) {
    const bubbles = rawEv.bubbles !== undefined ? !!rawEv.bubbles : true;
    let stopped = false;
    let immediateStopped = false;
    const ev = {
      type: rawEv.type,
      target: rawEv.target || targetEl,
      currentTarget: null,
      button: rawEv.button !== undefined ? rawEv.button : 0,
      detail: rawEv.detail !== undefined ? rawEv.detail : 1,
      metaKey: !!rawEv.metaKey,
      ctrlKey: !!rawEv.ctrlKey,
      shiftKey: !!rawEv.shiftKey,
      altKey: !!rawEv.altKey,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { stopped = true; },
      stopImmediatePropagation() { stopped = true; immediateStopped = true; },
    };
    const ancestors = [];
    for (let cur = targetEl.parentElement; cur; cur = cur.parentElement) ancestors.unshift(cur);
    const runList = (node, list) => {
      ev.currentTarget = node;
      for (const fn of [...(list || [])]) {
        fn(ev);
        if (immediateStopped) break;
      }
    };
    // 1. Capture phase: window -> document -> ancestors
    if (!stopped) runList(ctx, winCap.get(ev.type));
    if (!stopped) runList(doc, docCap.get(ev.type));
    for (const anc of ancestors) {
      if (stopped) break;
      runList(anc, anc._capListeners.get(ev.type));
    }
    // 2. Target phase
    if (!stopped) {
      runList(targetEl, targetEl._capListeners.get(ev.type));
      if (!immediateStopped) runList(targetEl, targetEl._bubListeners.get(ev.type));
    }
    // 3. Bubble phase
    if (bubbles && !stopped) {
      for (let i = ancestors.length - 1; i >= 0; i--) {
        if (stopped) break;
        runList(ancestors[i], ancestors[i]._bubListeners.get(ev.type));
      }
      if (!stopped) runList(doc, docBub.get(ev.type));
      if (!stopped) runList(ctx, winBub.get(ev.type));
    }
    return !ev.defaultPrevented;
  }

  const lbEl = makeEl("dialog"); lbEl.setAttribute("id", "lightbox"); lbEl.className = "lightbox";
  const lbStageEl = makeEl("div"); lbStageEl.setAttribute("id", "lb-stage");
  const lbImgEl = makeEl("img"); lbImgEl.setAttribute("id", "lb-img"); lbImgEl.hidden = true;
  const lbSvgEl = makeEl("div"); lbSvgEl.setAttribute("id", "lb-svg"); lbSvgEl.hidden = true;
  const lbStatusEl = makeEl("div"); lbStatusEl.setAttribute("id", "lb-status"); lbStatusEl.hidden = true;
  const lbNameEl = makeEl("h2"); lbNameEl.setAttribute("id", "lb-name");
  const lbCountEl = makeEl("span"); lbCountEl.setAttribute("id", "lb-count"); lbCountEl.hidden = true;
  const lbMetaEl = makeEl("div"); lbMetaEl.setAttribute("id", "lb-meta");
  const lbZoomEl = makeEl("button"); lbZoomEl.setAttribute("id", "lb-zoom");
  const lbZoomPctEl = makeEl("span"); lbZoomPctEl.setAttribute("id", "lb-zoom-pct");
  const lbOpenEl = makeEl("a"); lbOpenEl.setAttribute("id", "lb-open");
  const lbDlEl = makeEl("a"); lbDlEl.setAttribute("id", "lb-dl");
  const lbPrevEl = makeEl("button"); lbPrevEl.setAttribute("id", "lb-prev"); lbPrevEl.hidden = true;
  const lbNextEl = makeEl("button"); lbNextEl.setAttribute("id", "lb-next"); lbNextEl.hidden = true;
  const lbCloseEl = makeEl("button"); lbCloseEl.setAttribute("id", "lb-close");
  lbStageEl.append(lbStatusEl, lbImgEl, lbSvgEl);
  lbEl.append(lbNameEl, lbCountEl, lbMetaEl, lbZoomEl, lbZoomPctEl, lbOpenEl, lbDlEl, lbStageEl, lbPrevEl, lbNextEl, lbCloseEl);
  bodyEl.appendChild(lbEl);

  const superThreadEl = makeEl("div"); superThreadEl.setAttribute("id", "super-thread");
  const fvEl = makeEl("section"); fvEl.setAttribute("id", "file-view"); fvEl.hidden = true;
  bodyEl.append(superThreadEl, fvEl);

  function getById(id) {
    if (!byId.has(id)) {
      const el = makeEl("div");
      el.setAttribute("id", id);
      bodyEl.appendChild(el);
    }
    return byId.get(id);
  }

  const doc = {
    documentElement: docEl,
    head: headEl,
    body: bodyEl,
    hidden: false,
    activeElement: null,
    createElement: (tag) => makeEl(tag),
    createDocumentFragment: () => makeEl("#fragment"),
    getElementById: (id) => getById(id),
    querySelector: (sel) => {
      if (sel.startsWith("#")) return getById(sel.slice(1));
      return bodyEl.querySelector(sel) || (!bootFinished ? makeEl("div") : null);
    },
    querySelectorAll: (sel) => bodyEl.querySelectorAll(sel),
    addEventListener(type, fn, opts) {
      addTo(isCaptureOpt(opts) ? docCap : docBub, type, fn);
    },
    removeEventListener(type, fn, opts) {
      removeFrom(isCaptureOpt(opts) ? docCap : docBub, type, fn);
    },
    hasFocus: () => true,
  };

  let blobSeq = 0;
  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1", href: "http://127.0.0.1/" },
    history: { state: {}, replaceState() {}, back() {} },
    navigator: { userAgent: "NodeTest" },
    localStorage: { getItem: () => null, setItem() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { addEventListener() {} close() {} },
    CSS: { escape: (s) => String(s), supports: () => false },
    URL: { createObjectURL: () => "blob:test/" + (++blobSeq), revokeObjectURL() {} },
    URLSearchParams,
    Blob,
    performance: { now: () => 0 },
    requestAnimationFrame: (fn) => { fn(); return 0; },
    cancelAnimationFrame() {},
    setTimeout: (fn) => { if (typeof fn === "function") fn(); return 0; },
    clearTimeout() {},
    setInterval: () => 0,
    clearInterval() {},
    addEventListener(type, fn, opts) {
      addTo(isCaptureOpt(opts) ? winCap : winBub, type, fn);
    },
    removeEventListener(type, fn, opts) {
      removeFrom(isCaptureOpt(opts) ? winCap : winBub, type, fn);
    },
    dispatchEvent(ev) {
      for (const fn of [...(winCap.get(ev?.type) || []), ...(winBub.get(ev?.type) || [])]) fn(ev);
      return true;
    },
    Event,
    HTMLDialogElement: { prototype: {} },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    fetch: async () => ({ ok: false, status: 404, headers: { get: () => "" }, blob: async () => new Blob([]), json: async () => ({ error: "not found" }) }),
    innerWidth: 1440,
    innerHeight: 900,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": expected boot() marker");
  let openCalls = 0;
  const instrumented = appSrc
    .replace("function openLightbox(items, index = 0) {", "function openLightbox(items, index = 0) { globalThis.__onOpenLightbox();")
    .replace(
      marker,
      "  globalThis.__T = { renderEntryArtifacts, thumbBtn, md, loadThumb, degradeFileGalleryTile, closeLightbox, showLbSlide, thumbs, getLb: () => ({ open: lightbox.open, idx: lbIdx, count: lbItems.length, items: lbItems.map((x) => ({ path: x.path || '', url: x.url || '', alt: x.alt || '' })) }) };\n})();"
    );
  ctx.__onOpenLightbox = () => { openCalls++; };
  vm.runInNewContext(instrumented, ctx, { filename: label });
  bootFinished = true;
  const T = ctx.__T;

  // Track whether document bubble click listeners receive an event.
  let docBubbleHits = 0;
  doc.addEventListener("click", () => { docBubbleHits++; });

  // ── Case 1: 2x2 .file-gallery (.file-gal-tile) survives child <img> stopPropagation + preventDefault ──
  const gal4Files = [1, 2, 3, 4].map((n) => "~/shots/grid-" + n + ".png");
  const gal4Html = T.renderEntryArtifacts({ id: "e-gal4", role: "calico", text: "四图验收", files: gal4Files }, "");
  parseHtmlInto(superThreadEl, '<div class="say"><div class="msg assistant">' + gal4Html + '</div></div>');
  const gal4El = superThreadEl.querySelector(".file-gallery");
  const gal4Tiles = superThreadEl.querySelectorAll(".file-gal-tile");
  assert.equal(gal4Tiles.length, 4, label + ": 2x2 gallery renders 4 tiles");
  for (const tile of gal4Tiles) {
    const img = tile.querySelector("img");
    assert.ok(img, label + ": tile contains <img>");
    assert.equal(img.getAttribute("draggable"), "false", label + ": file-gal-tile <img> must set draggable='false'");
    assert.equal(img.getAttribute("loading"), "lazy", label + ": file-gal-tile <img> preserves loading='lazy'");
    assert.equal(img.getAttribute("decoding"), "async", label + ": file-gal-tile <img> preserves decoding='async'");
    assert.ok(img.getAttribute("alt"), label + ": file-gal-tile <img> preserves alt text");
  }

  const targetTile = gal4Tiles[2];
  const targetImg = targetTile.querySelector("img");
  targetImg.src = "blob:test/grid-3";
  let extIntercepts = 0;
  targetImg.addEventListener("click", (ev) => {
    extIntercepts++;
    ev.stopPropagation();
    ev.preventDefault();
  });
  const onGalExt = (ev) => {
    ev.stopPropagation();
    ev.preventDefault();
  };
  gal4El.addEventListener("click", onGalExt);

  openCalls = 0;
  docBubbleHits = 0;
  targetImg.dispatchEvent({ type: "click" });
  assert.equal(extIntercepts, 1, label + ": simulated extension listener ran on child <img>");
  assert.equal(docBubbleHits, 0, label + ": extension stopPropagation blocked document bubble phase");
  assert.equal(openCalls, 1, label + ": Lightbox must still open once despite child <img> stopPropagation + preventDefault");
  assert.equal(T.getLb().open, true, label + ": Lightbox dialog is open");
  assert.equal(T.getLb().count, 4, label + ": Lightbox collected all 4 gallery items");
  assert.equal(T.getLb().idx, 2, label + ": Lightbox opened at clicked 3rd tile (index 2)");
  assert.equal(T.getLb().items[2].path, "~/shots/grid-3.png", label + ": Lightbox item matches clicked tile");
  gal4El.removeEventListener("click", onGalExt);
  T.closeLightbox();

  // ── Case 2: Normal click without extension blocking opens Lightbox ONCE (no rawImg double-open) & preserves doc bubble ──
  const cleanTile = gal4Tiles[0];
  const cleanImg = cleanTile.querySelector("img");
  cleanImg.src = "blob:test/grid-1";
  openCalls = 0;
  docBubbleHits = 0;
  cleanImg.dispatchEvent({ type: "click" });
  assert.equal(openCalls, 1, label + ": unblocked click on <img> inside .thumb must not double-open Lightbox via rawImg fallback");
  assert.equal(T.getLb().open, true);
  assert.equal(T.getLb().idx, 0);
  assert.equal(docBubbleHits, 1, label + ": thumbnail click must not block document bubble listeners (e.g. menu outside-click dismissal)");
  T.closeLightbox();

  // Right-click (button 2) must not open Lightbox
  openCalls = 0;
  cleanTile.dispatchEvent({ type: "click", button: 2 });
  assert.equal(openCalls, 0, label + ": non-primary click button must not open Lightbox");
  assert.equal(T.getLb().open, false);

  // ── Case 3: .thumbs .thumb[data-img] (inline upload thumbnail) survives extension stopPropagation ──
  const inlineThumbHtml = T.thumbBtn("~/.calico/images/abcdef01.png");
  parseHtmlInto(superThreadEl, '<div class="mine"><div class="msg user"><div class="mine-media is-single"><span class="thumbs">' + inlineThumbHtml + '</span></div></div></div>');
  const inlineImg = superThreadEl.querySelector(".thumb[data-img] img");
  assert.ok(inlineImg, label + ": thumbBtn renders inner <img>");
  assert.equal(inlineImg.getAttribute("draggable"), "false", label + ": thumbBtn <img> must set draggable='false'");
  inlineImg.addEventListener("click", (ev) => { ev.stopPropagation(); ev.preventDefault(); });
  openCalls = 0;
  docBubbleHits = 0;
  inlineImg.dispatchEvent({ type: "click" });
  assert.equal(docBubbleHits, 0);
  assert.equal(openCalls, 1, label + ": .thumbs .thumb opens Lightbox once despite child stopPropagation");
  assert.equal(T.getLb().open, true);
  assert.equal(T.getLb().items[0].path, "~/.calico/images/abcdef01.png");
  T.closeLightbox();

  // A decoded preview releases its thumbnail URL. Page through originals on their
  // own machines, even when two cards or a cached thumbnail share a path.
  const shot = (machine) => T.md("![shot](/work/s.png)", { output: { machine, at: 1 } })
    .replace("</button>", '<img src="blob:revoked"></button>');
  parseHtmlInto(superThreadEl, '<div class="turn">' + inlineThumbHtml + shot("mac") + shot("linux") + '</div>');
  assert.equal(superThreadEl.querySelectorAll(".reply-output img").length, 2);
  const requests = [], origFetch = ctx.fetch;
  ctx.fetch = (url, opts) => { requests.push(url); return origFetch(url, opts); };
  T.thumbs.set("/work/s.png", "blob:wrong-machine");
  superThreadEl.querySelector(".thumb[data-img]").dispatchEvent({ type: "click" });
  assert.equal(T.getLb().count, 3, "a picture per machine, no extra blob slides");
  T.showLbSlide(1);
  assert.equal(requests.at(-1), "/api/file?path=%2Fwork%2Fs.png&machine=mac&as=image&exact=1");
  T.showLbSlide(2);
  assert.equal(requests.at(-1), "/api/file?path=%2Fwork%2Fs.png&machine=linux&as=image&exact=1");
  T.closeLightbox();
  superThreadEl.querySelector(".reply-output-image").dispatchEvent({ type: "click" });
  assert.equal(T.getLb().idx, 1, "the preview itself opens on that slide");
  T.closeLightbox();
  const inline = T.md("看[原图](/work/s.png)。", { output: { machine: "linux", at: 1 } });
  parseHtmlInto(superThreadEl, '<div class="turn">' + shot("mac") + shot("linux") + inline + '</div>');
  for (const a of [superThreadEl.querySelectorAll("a.reply-output-name")[1], superThreadEl.querySelector("a.img-link")]) {
    assert.ok(a.dispatchEvent({ type: "click", metaKey: true }), "Cmd+click keeps native link behavior");
    assert.ok(a.dispatchEvent({ type: "click", ctrlKey: true }), "Ctrl+click keeps native link behavior");
    assert.ok(a.dispatchEvent({ type: "auxclick", button: 1 }), "middle click keeps native link behavior");
    assert.equal(T.getLb().open, false);
    assert.equal(a.dispatchEvent({ type: "click" }), false);
    assert.equal(T.getLb().count, 2, "no extra slide for an inline reference to the same output");
    assert.equal(T.getLb().idx, 1);
    assert.equal(requests.at(-1), "/api/file?path=%2Fwork%2Fs.png&machine=linux&as=image&exact=1");
    T.closeLightbox();
  }
  const reader = makeEl("article");
  reader.className = "rv-md";
  bodyEl.appendChild(reader);
  const refs = "[实现](./main.go#L10) " + String.fromCharCode(96) + "./src/a.go:42" + String.fromCharCode(96) + " ./a.go:42";
  parseHtmlInto(reader, T.md("[detail](./detail.md) " + refs + " and ![inside](./s.png)\n\n![gallery](./s.png)", {
    fileOnly: true, machine: "mac", basePath: "/work/report.md", noCache: true,
  }));
  const detail = reader.querySelector("a.fpath");
  assert.equal(detail.getAttribute("href"), "#/file?path=%2Fwork%2Fdetail.md&machine=mac&exact=1&inline=1");
  assert.ok(detail.dispatchEvent({ type: "click" }), "reader follows exact href instead of routing through conversation");
  const lines = reader.querySelectorAll("a.fpath[data-line]");
  assert.equal(lines.length, 3);
  for (const [i, path] of ["main.go", "src%2Fa.go", "a.go"].entries()) {
    assert.equal(lines[i].dataset.line, i ? "42" : "10");
    assert.equal(lines[i].getAttribute("href"), "#/file?path=%2Fwork%2F" + path + "&machine=mac&exact=1&inline=1");
    assert.ok(lines[i].dispatchEvent({ type: "click" }));
  }
  for (const output of [null, { at: 1, machine: "mac" }]) {
    const body = T.md(refs, { basePath: "/work/report.md", output });
    assert.doesNotMatch(body, /data-output-|inline=1/, "line references in regular readers and replies stay ordinary");
  }
  const images = reader.querySelectorAll(".md-thumb img");
  assert.equal(images.length, 2);
  assert.ok(!images[0].getAttribute("src") && !images[1].getAttribute("src"), "no cached thumbnail from another machine");
  T.loadThumb(images[0]);
  assert.match(requests.at(-1), /^\/api\/file\?path=%2Fwork%2Fs.png&machine=mac&as=image&w=\d+&exact=1$/);
  for (const image of images) {
    image.dispatchEvent({ type: "click" });
    assert.equal(T.getLb().items[0].path, "/work/s.png");
    assert.equal(requests.at(-1), "/api/file?path=%2Fwork%2Fs.png&machine=mac&as=image&exact=1");
    T.closeLightbox();
  }
  ctx.fetch = origFetch;

  // ── Case 4: Markdown .md-img-btn[data-img-url] & .md-gallery (.md-thumb / .md-img-btn) survive extension stopPropagation ──
  const mdInlineHtml = T.md("公式截图：![eq](https://example.com/eq.png) 和本地图 ![local](/tmp/shots/local.png)", { noCache: true });
  const mdGalleryHtml = T.md("![g1](https://example.com/g1.png)\n![g2](/tmp/shots/g2.png)", { noCache: true });
  parseHtmlInto(superThreadEl, '<div class="say"><div class="msg assistant">' + mdInlineHtml + mdGalleryHtml + '</div></div>');

  const mdImgs = superThreadEl.querySelectorAll(".md-img-btn img, .md-thumb img");
  assert.equal(mdImgs.length, 4, label + ": expected 4 rendered Markdown thumbnail <img> nodes");
  for (const img of mdImgs) {
    assert.equal(img.getAttribute("draggable"), "false", label + ": every Markdown thumbnail <img> must set draggable='false'");
  }

  const remoteMdImg = superThreadEl.querySelector('.md-img-btn[data-img-url="https://example.com/eq.png"] img');
  remoteMdImg.addEventListener("click", (ev) => { ev.stopPropagation(); ev.preventDefault(); });
  openCalls = 0;
  docBubbleHits = 0;
  remoteMdImg.dispatchEvent({ type: "click" });
  assert.equal(docBubbleHits, 0);
  assert.equal(openCalls, 1, label + ": inline .md-img-btn opens Lightbox despite child stopPropagation");
  assert.equal(T.getLb().open, true);
  assert.equal(T.getLb().items[T.getLb().idx].url, "https://example.com/eq.png");
  T.closeLightbox();

  const localGalImg = superThreadEl.querySelector('.md-gallery .md-thumb[data-img="/tmp/shots/g2.png"] img');
  localGalImg.addEventListener("click", (ev) => { ev.stopPropagation(); ev.preventDefault(); });
  openCalls = 0;
  docBubbleHits = 0;
  localGalImg.dispatchEvent({ type: "click" });
  assert.equal(docBubbleHits, 0);
  assert.equal(openCalls, 1, label + ": .md-gallery .md-thumb opens Lightbox despite child stopPropagation");
  assert.equal(T.getLb().open, true);
  assert.equal(T.getLb().items[T.getLb().idx].path, "/tmp/shots/g2.png");
  T.closeLightbox();

  // ── Case 5: Degraded file-gal-tile promotes hidden tile with draggable='false' & guard intact; fallback chip unaffected ──
  const gal5Files = [1, 2, 3, 4, 5].map((n) => "~/shots/deg-" + n + ".png");
  const gal5Html = T.renderEntryArtifacts({ id: "e-gal5", role: "calico", text: "五图降级", files: gal5Files }, "");
  parseHtmlInto(superThreadEl, '<div class="say"><div class="msg assistant">' + gal5Html + '</div></div>');
  const firstTile = superThreadEl.querySelector(".file-gal-tile");
  T.degradeFileGalleryTile(firstTile);

  const fallbackChip = superThreadEl.querySelector('.file-gallery-fallbacks .snap-chip[data-open-file="~/shots/deg-1.png"]');
  assert.ok(fallbackChip, label + ": failed tile degraded to fallback snap-chip");
  const promotedTile = superThreadEl.querySelector('.file-gal-tile[data-img="~/shots/deg-5.png"]');
  assert.ok(promotedTile, label + ": 5th hidden image promoted to visible tile");
  const promotedImg = promotedTile.querySelector("img");
  assert.equal(promotedImg.getAttribute("draggable"), "false", label + ": promoted file-gal-tile <img> must set draggable='false'");

  promotedImg.addEventListener("click", (ev) => { ev.stopPropagation(); ev.preventDefault(); });
  openCalls = 0;
  promotedImg.dispatchEvent({ type: "click" });
  assert.equal(openCalls, 1, label + ": promoted tile opens Lightbox despite child stopPropagation");
  assert.equal(T.getLb().open, true);
  assert.equal(T.getLb().items[T.getLb().idx].path, "~/shots/deg-5.png");
  T.closeLightbox();

  // Degraded fallback chip routes via bubble [data-open-file] (not thumbnail capture),
  // opening single-item preview when unblocked and respecting preventDefault().
  openCalls = 0;
  fallbackChip.dispatchEvent({ type: "click" });
  assert.equal(openCalls, 1, label + ": clicking degraded fallback chip still opens image via [data-open-file]");
  assert.equal(T.getLb().count, 1, label + ": degraded fallback chip routes via openFile (single item), not gallery capture");
  assert.equal(T.getLb().items[0].path, "~/shots/deg-1.png");
  T.closeLightbox();

  const cancelChip = (ev) => { ev.stopPropagation(); ev.preventDefault(); };
  fallbackChip.addEventListener("click", cancelChip);
  openCalls = 0;
  fallbackChip.dispatchEvent({ type: "click" });
  assert.equal(openCalls, 0, label + ": thumbnail capture listener must not hijack degraded fallback chip");
  fallbackChip.removeEventListener("click", cancelChip);
}

runSuite("web/app.js", webAppJS);
`

	if out, err := runNodeScript(t, root, script); err != nil {
		t.Fatalf("gallery click extension guard runtime test failed: %v\n%s", err, string(out))
	}
}
