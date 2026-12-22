package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestIOSPWAThemeColorPortraitThumbAndSelectionQuote covers three iOS PWA / WebKit fixes:
//  1. Runtime theme & coat switches rebuild <meta name="theme-color"> nodes (zero media="not all"
//     leftovers) and sync documentElement.style.colorScheme + html/body backgroundColor without
//     mutating apple-mobile-web-app-status-bar-style to black-translucent.
//  2. Single user thumbnails (.mine-media.is-single .thumb) keep a 4:3 placeholder only while
//     loading without known natural dimensions, then shrink-wrap the real portrait/landscape/square
//     aspect ratio via CSS + --thumb-ar / --thumb-nat-w without affecting .is-grid-2/.is-grid-3.
//  3. iOS touch selection-quote bar taps lock the target on touchstart/pointerdown and preserve it
//     across WebKit's premature selectionchange(isCollapsed), applying setReply / drawerReplyTarget
//     exactly once while keeping desktop mouse & keyboard activation intact.
func TestIOSPWAThemeColorPortraitThumbAndSelectionQuote(t *testing.T) {
	t.Parallel()

	htmlBytes, err := rawFS.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	htmlStr := string(htmlBytes)
	if !strings.Contains(htmlStr, `<meta name="apple-mobile-web-app-status-bar-style" content="default">`) {
		t.Fatalf("web/index.html must preserve apple-mobile-web-app-status-bar-style=default")
	}
	if strings.Contains(htmlStr, `black-translucent`) {
		t.Fatalf("web/index.html must never use black-translucent status bar style")
	}

	cssStr := string(AppCSS())

	for _, pair := range []struct {
		label string
		src   string
	}{
		{"web/app.css", cssStr},
	} {
		for _, needle := range []string{
			`.mine-media.is-single .thumb {`,
			`inline-size: fit-content;`,
			`.mine-media.is-single .thumb[style*="--thumb-ar"]`,
			`calc(var(--thumb-max-h) * var(--thumb-ar) + 2px)`,
			`.mine-media.is-single .thumb:not([style*="--thumb-ar"]):has(img:not([src])):not(.broken)`,
			`.mine-media.is-single .thumb:not([style*="--thumb-ar"]):has(img.is-img-loading:not([width])):not(.broken)`,
			`aspect-ratio: 4 / 3;`,
			`.mine-media.is-single .thumb[style*="--thumb-ar"] img`,
			`.msg.user:not(.is-media-only) .thumbs > .thumb:only-child`,
			`.mine-media:is(.is-grid-2, .is-grid-3) .thumb`,
		} {
			if !strings.Contains(pair.src, needle) {
				t.Fatalf("%s missing expected thumbnail rule %q", pair.label, needle)
			}
		}
		// Base .mine-media.is-single .thumb must not unconditionally lock 4/3 aspect-ratio.
		start := strings.Index(pair.src, ".mine-media.is-single .thumb {")
		if start < 0 {
			t.Fatalf("%s missing base .mine-media.is-single .thumb block", pair.label)
		}
		end := strings.Index(pair.src[start:], "}")
		if end < 0 {
			t.Fatalf("%s malformed .mine-media.is-single .thumb block", pair.label)
		}
		baseBlock := pair.src[start : start+end+1]
		if strings.Contains(baseBlock, "aspect-ratio") {
			t.Fatalf("%s base .mine-media.is-single .thumb must not unconditionally lock aspect-ratio:\n%s", pair.label, baseBlock)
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
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const marker = "  boot();\n})();";
assert.equal(appSrc.includes(marker), true, "expected boot() marker in assembled app.js");

function makeClassList() {
  const set = new Set();
  return {
    add(...cs) { for (const c of cs) if (c) set.add(c); },
    remove(...cs) { for (const c of cs) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return Array.from(set).join(" "); },
  };
}

function makeMeta(name = "", content = "", media = "", kind = "") {
  const attrs = new Map();
  if (name) attrs.set("name", String(name));
  if (content !== "") attrs.set("content", String(content));
  if (media) attrs.set("media", String(media));
  const m = {
    nodeType: 1,
    tagName: "META",
    name,
    content,
    media,
    dataset: kind ? { themeColor: kind } : {},
    parentNode: null,
    setAttribute(k, v) {
      const s = String(v);
      attrs.set(k, s);
      if (k === "name") m.name = s;
      else if (k === "content") m.content = s;
      else if (k === "media") m.media = s;
      else if (k === "data-theme-color") m.dataset.themeColor = s;
    },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) {
      attrs.delete(k);
      if (k === "media") m.media = "";
    },
    hasAttribute(k) { return attrs.has(k); },
    remove() {
      if (m.parentNode && Array.isArray(m.parentNode.children)) {
        const i = m.parentNode.children.indexOf(m);
        if (i >= 0) m.parentNode.children.splice(i, 1);
      }
      m.parentNode = null;
    },
  };
  return m;
}

function buildEnv(opts = {}) {
  let nowMs = 1000;
  let timerSeq = 1;
  const timers = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const mqListeners = [];
  const storage = new Map();
  const bySel = new Map();
  let osDark = !!opts.osDark;
  let touchMode = !!opts.touchMode;
  let narrowMode = opts.narrow !== undefined ? !!opts.narrow : touchMode;
  let activeSelection = null;

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map();
    const attrs = new Map();
    const styles = new Map();
    const el = {
      nodeType: 1,
      id,
      tagName: String(tagName || "DIV").toUpperCase(),
      value: "",
      textContent: "",
      innerHTML: "",
      hidden: false,
      disabled: false,
      checked: false,
      open: false,
      inert: false,
      tabIndex: 0,
      className: "",
      title: "",
      href: "",
      width: 0,
      height: 0,
      naturalWidth: 0,
      naturalHeight: 0,
      complete: false,
      dataset: {},
      classList: makeClassList(),
      children: [],
      childNodes: [],
      style: {
        colorScheme: "",
        backgroundColor: "",
        left: "",
        top: "",
        setProperty(k, v) { styles.set(String(k), String(v)); },
        getPropertyValue(k) { return styles.get(String(k)) || ""; },
        removeProperty(k) { styles.delete(String(k)); },
      },
      scrollTop: 0,
      scrollHeight: 600,
      clientHeight: 600,
      scrollWidth: 390,
      clientWidth: 390,
      offsetWidth: 104,
      offsetHeight: 34,
      offsetLeft: 0,
      offsetParent: {},
      isConnected: true,
      focusedCount: 0,
      _qs: {},
      _qsa: {},
      _closest: null,
      addEventListener(type, fn, opt) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push({ fn, opt });
      },
      removeEventListener(type, fn) {
        const list = listeners.get(type);
        if (!list) return;
        const idx = list.findIndex((x) => x.fn === fn);
        if (idx >= 0) list.splice(idx, 1);
      },
      dispatch(type, extra = {}) {
        const ev = {
          type,
          target: el,
          currentTarget: el,
          defaultPrevented: false,
          propagationStopped: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() { this.propagationStopped = true; },
          ...extra,
        };
        for (const item of [...(listeners.get(type) || [])]) item.fn(ev);
        return ev;
      },
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        const c = makeEl(id + ":" + sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) {
        const s = String(v);
        attrs.set(k, s);
        if (k === "width") el.width = Number(s) || 0;
        if (k === "height") el.height = Number(s) || 0;
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest(sel) {
        if (typeof el._closest === "function") return el._closest(sel);
        return null;
      },
      contains(n) { return n === el || el.children.includes(n); },
      appendChild(c) {
        if (c) {
          c.parentNode = el;
          c.parentElement = el;
          el.children.push(c);
          el.childNodes.push(c);
        }
        return c;
      },
      removeChild(c) {
        const i = el.children.indexOf(c);
        if (i >= 0) el.children.splice(i, 1);
        const j = el.childNodes.indexOf(c);
        if (j >= 0) el.childNodes.splice(j, 1);
        if (c) { c.parentNode = null; c.parentElement = null; }
        return c;
      },
      append() {},
      remove() {
        if (el.parentNode && typeof el.parentNode.removeChild === "function") {
          el.parentNode.removeChild(el);
        }
      },
      after() {},
      focus() { el.focusedCount++; },
      blur() {},
      click() { return el.dispatch("click"); },
      scrollIntoView() {},
      showModal() {},
      close() {},
      getBoundingClientRect() { return { top: 0, bottom: 600, left: 0, right: 390, width: 390, height: 600 }; },
    };
    Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
    return el;
  }

  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }

  for (const [formSel, inputSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
    ["#wd-composer", "#wd-input"],
  ]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send", "BUTTON");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach", "BUTTON");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]", "INPUT");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t", "SPAN");
  getEl("#re-draft")._qs[".re-who"] = makeEl("#re-draft .re-who", "SPAN");
  getEl("#re-draft")._qs[".re-topic"] = makeEl("#re-draft .re-topic", "SPAN");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button", "BUTTON");

  const metaCS = makeMeta("color-scheme", "light dark");
  const initialLight = makeMeta("theme-color", "#ffffff", "(prefers-color-scheme: light)", "light");
  const initialDark = makeMeta("theme-color", "#111113", "(prefers-color-scheme: dark)", "dark");
  const head = makeEl("head", "HEAD");
  head.appendChild(metaCS);
  head.appendChild(initialLight);
  head.appendChild(initialDark);

  const thumbImgs = [];
  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    head,
    activeElement: null,
    hidden: false,
    title: "Calico",
    hasFocus: () => true,
    createElement: (tag) => (String(tag || "").toLowerCase() === "meta" ? makeMeta() : makeEl("", tag)),
    createDocumentFragment: () => makeEl("frag", "#FRAGMENT"),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? ""), parentNode: null, parentElement: null }),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => {
      if (sel === 'meta[name="color-scheme"]') return metaCS;
      if (sel === "dialog[open]") return null;
      return getEl(sel);
    },
    querySelectorAll: (sel) => {
      if (sel === 'meta[name="theme-color"]') {
        return head.children.filter((n) => n && n.tagName === "META" && (n.name === "theme-color" || n.getAttribute?.("name") === "theme-color"));
      }
      if (sel === ".thumb[data-img] img") return [...thumbImgs];
      return [];
    },
    addEventListener(type, fn, opt) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push({ fn, opt });
    },
    removeEventListener(type, fn) {
      const list = docListeners.get(type);
      if (!list) return;
      const idx = list.findIndex((x) => x.fn === fn);
      if (idx >= 0) list.splice(idx, 1);
    },
    dispatch(type, extra = {}) {
      const ev = {
        type,
        target: doc.body,
        defaultPrevented: false,
        propagationStopped: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() { this.propagationStopped = true; },
        ...extra,
      };
      for (const item of [...(docListeners.get(type) || [])]) item.fn(ev);
      return ev;
    },
  };
  doc.activeElement = doc.body;

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout(fn, ms = 0) {
      const id = timerSeq++;
      timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) });
      return id;
    },
    clearTimeout(id) { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    queueMicrotask,
    requestAnimationFrame(fn) { fn(nowMs); return 1; },
    cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: touchMode ? "iPhone" : "MacIntel", maxTouchPoints: touchMode ? 5 : 0, language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true,
    innerWidth: narrowMode ? 390 : (touchMode ? 1024 : 1440),
    innerHeight: touchMode ? 844 : 900,
    visualViewport: { height: touchMode ? 844 : 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "ios-fix-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => ({
      get matches() {
        if (q.includes("prefers-color-scheme: dark")) return osDark;
        if (q.includes("pointer: coarse")) return touchMode;
        if (q.includes("hover: none")) return touchMode;
        if (q.includes("pointer: none")) return false;
        if (q.includes("max-width: 760px")) return narrowMode;
        return false;
      },
      addEventListener(type, fn) {
        if (q.includes("prefers-color-scheme: dark") && type === "change") mqListeners.push(fn);
      },
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => activeSelection,
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchEvent(ev) {
      for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev);
    },
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }), text: async () => "{}" }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const instrumented = appSrc
    .replace("  const setReply = ", "  let setReply = ")
    .replace(
      marker,
      [
        "  let __setReplyCalls = [];",
        "  let __inlineQuoteCalls = [];",
        "  const __origSetReply = setReply;",
        "  setReply = function(entry, opts) { __setReplyCalls.push({ entryId: entry?.id || '', mode: opts?.mode || '', excerptText: opts?.excerptText || '', focus: !!opts?.focus }); return __origSetReply(entry, opts); };",
        "  const __origOpenInlineQuote = openInlineQuoteComment;",
        "  openInlineQuoteComment = function(entry, excerptText) { __inlineQuoteCalls.push({ entryId: entry?.id || '', excerptText: excerptText || '' }); return __origOpenInlineQuote(entry, excerptText); };",
        "  globalThis.__test = {",
        "    applyLook, syncThemeColor, thumbBtn, thumbDims, syncThumbAspect, revealDecodedImg,",
        "    setSup: (s) => { sup = normSup(s); },",
        "    setView: (v) => { view = v; },",
        "    setDrawerOpen: (rootId) => { activeThreadRoot = rootId; activeThreadAnchor = rootId; if (tdDrawer) tdDrawer.hidden = !rootId; },",
        "    getReplyTo: () => replyTo,",
        "    getSetReplyCalls: () => __setReplyCalls,",
        "    clearSetReplyCalls: () => { __setReplyCalls = []; },",
        "    getInlineQuoteCalls: () => __inlineQuoteCalls,",
        "    clearInlineQuoteCalls: () => { __inlineQuoteCalls = []; },",
        "    getDrawerReply: () => ({ target: drawerReplyTarget, excerpt: drawerReplyExcerpt }),",
        "    resetDrawerReply: () => { drawerReplyTarget = ''; drawerReplyExcerpt = ''; },",
        "  };",
        "})();",
      ].join("\n"),
    );
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

  function advanceTimers(deltaMs) {
    nowMs += deltaMs;
    while (true) {
      let next = null;
      for (const t of timers.values()) {
        if (t.at <= nowMs && (!next || t.at < next.at)) next = t;
      }
      if (!next) break;
      timers.delete(next.id);
      next.fn();
    }
  }

  return {
    ctx, doc, head, metaCS, initialLight, initialDark, storage, thumbImgs, mqListeners,
    T: ctx.__test,
    makeEl, getEl,
    setOsDark: (v) => { osDark = !!v; },
    setTouchMode: (v) => { touchMode = !!v; },
    setSelection: (s) => { activeSelection = s; },
    advanceTimers,
    now: () => nowMs,
    setNow: (ms) => { nowMs = ms; },
  };
}

// ─── Bug 1: iOS PWA runtime theme-color node rebuild + colorScheme + html/body bg ───
{
  const E = buildEnv({ osDark: false, touchMode: true });
  const metas = () => E.doc.querySelectorAll('meta[name="theme-color"]');

  // Boot replaces initial metas with 2 fresh system nodes
  const m0 = metas();
  assert.equal(m0.length, 2, "system boot must have 2 theme-color metas");
  assert.equal(m0[0] === E.initialLight, false, "boot must replace initial light meta node");
  assert.equal(m0[1] === E.initialDark, false, "boot must replace initial dark meta node");
  assert.equal(m0[0].getAttribute("media"), "(prefers-color-scheme: light)");
  assert.equal(m0[0].content, "#ffffff");
  assert.equal(m0[1].getAttribute("media"), "(prefers-color-scheme: dark)");
  assert.equal(m0[1].content, "#111113");
  assert.equal(E.doc.documentElement.style.colorScheme, "light dark");
  assert.equal(E.doc.documentElement.style.backgroundColor, "#ffffff");
  assert.equal(E.doc.body.style.backgroundColor, "#ffffff");

  // Switch light -> dark + ragdoll coat: 1 fresh media-less meta, zero media="not all"
  E.storage.set("calico.theme", JSON.stringify("dark"));
  E.storage.set("calico.coat", JSON.stringify("ragdoll"));
  E.T.applyLook();
  const m1 = metas();
  assert.equal(m1.length, 1, "explicit dark must keep exactly 1 theme-color meta");
  assert.equal(m1[0] === m0[0] || m1[0] === m0[1], false, "explicit dark must insert a brand new meta node");
  assert.equal(m1[0].hasAttribute("media"), false, "explicit dark meta must have no media attribute");
  assert.equal(m1[0].content, "#14131b", "dark ragdoll theme-color must be #14131b");
  assert.equal(E.head.children.some((n) => n.getAttribute?.("media") === "not all"), false, "zero media='not all' leftovers");
  assert.equal(E.metaCS.content, "dark");
  assert.equal(E.doc.documentElement.style.colorScheme, "dark");
  assert.equal(E.doc.documentElement.style.backgroundColor, "#14131b");
  assert.equal(E.doc.body.style.backgroundColor, "#14131b");

  // Switch dark ragdoll -> light shiba: replaces with fresh #faf4e8 single node
  E.storage.set("calico.theme", JSON.stringify("light"));
  E.storage.set("calico.coat", JSON.stringify("shiba"));
  E.T.applyLook();
  const m2 = metas();
  assert.equal(m2.length, 1);
  assert.equal(m2[0] === m1[0], false, "switching coat/theme must rebuild meta node");
  assert.equal(m2[0].hasAttribute("media"), false);
  assert.equal(m2[0].content, "#faf4e8");
  assert.equal(E.metaCS.content, "light");
  assert.equal(E.doc.documentElement.style.colorScheme, "light");
  assert.equal(E.doc.documentElement.style.backgroundColor, "#faf4e8");
  assert.equal(E.doc.body.style.backgroundColor, "#faf4e8");

  // Switch back to system with OS dark + husky coat: 2 fresh media-scoped nodes
  E.setOsDark(true);
  E.storage.set("calico.theme", JSON.stringify("system"));
  E.storage.set("calico.coat", JSON.stringify("husky"));
  E.T.applyLook();
  const m3 = metas();
  assert.equal(m3.length, 2);
  assert.equal(m3[0] === m2[0] || m3[1] === m2[0], false, "returning to system must insert 2 fresh nodes");
  assert.equal(m3[0].getAttribute("media"), "(prefers-color-scheme: light)");
  assert.equal(m3[0].content, "#f4f7fa");
  assert.equal(m3[1].getAttribute("media"), "(prefers-color-scheme: dark)");
  assert.equal(m3[1].content, "#11161d");
  assert.equal(E.head.children.some((n) => n.getAttribute?.("media") === "not all"), false);
  assert.equal(E.doc.documentElement.style.colorScheme, "light dark");
  assert.equal(E.doc.documentElement.style.backgroundColor, "#11161d");
  assert.equal(E.doc.body.style.backgroundColor, "#11161d");

  // OS dark -> light change event updates html/body background and rebuilds fresh nodes
  E.setOsDark(false);
  for (const fn of E.mqListeners) fn();
  const m4 = metas();
  assert.equal(m4.length, 2);
  assert.equal(m4[0] === m3[0], false);
  assert.equal(E.doc.documentElement.style.backgroundColor, "#f4f7fa");
  assert.equal(E.doc.body.style.backgroundColor, "#f4f7fa");
}

// ─── Bug 2: Single portrait/landscape thumbnail aspect-ratio & grid isolation ───
{
  const E = buildEnv({ touchMode: true });
  const portPath = "~/.calico/images/11112222.png";
  const landPath = "~/.calico/images/33334444.png";
  const gridPath = "~/.calico/images/55556666.png";

  // Before load: thumbBtn omits --thumb-ar so CSS loading 4:3 placeholder applies
  const beforeHtml = E.T.thumbBtn(portPath);
  assert.equal(beforeHtml.includes("--thumb-ar"), false, "unloaded thumbBtn must not emit --thumb-ar before natural dimensions are known");
  assert.equal(beforeHtml.includes("width="), false, "unloaded thumbBtn must not emit width before load");

  // Portrait 9:19.5 (1179x2556) load event stamps --thumb-ar, --thumb-nat-w, width/height & clears is-img-loading
  const portBtn = E.makeEl("port-btn", "BUTTON");
  portBtn.classList.add("thumb");
  portBtn.dataset.img = portPath;
  const portImg = E.makeEl("port-img", "IMG");
  portImg.classList.add("is-img-loading");
  portImg.naturalWidth = 1179;
  portImg.naturalHeight = 2556;
  portImg.setAttribute("src", "blob:port");
  portBtn.appendChild(portImg);
  E.thumbImgs.push(portImg);

  E.doc.dispatch("load", { target: portImg });
  assert.equal(portImg.classList.contains("is-img-loading"), false, "portrait load clears is-img-loading");
  assert.equal(portImg.getAttribute("width"), "1179", "portrait load stamps natural width");
  assert.equal(portImg.getAttribute("height"), "2556", "portrait load stamps natural height");
  assert.equal(portBtn.style.getPropertyValue("--thumb-ar"), "0.461268", "portrait load stamps exact --thumb-ar");
  assert.equal(portBtn.style.getPropertyValue("--thumb-nat-w"), "1179px", "portrait load stamps --thumb-nat-w");

  // Subsequent re-renders emit --thumb-ar & dimensions immediately (zero CLS + zero black bars)
  const afterHtml = E.T.thumbBtn(portPath);
  assert.equal(afterHtml.includes('style="--thumb-ar:0.461268;--thumb-nat-w:1179px"'), true, "cached portrait thumbBtn emits --thumb-ar & --thumb-nat-w");
  assert.equal(afterHtml.includes('width="1179" height="2556"'), true, "cached portrait thumbBtn emits width & height");

  // Landscape 16:9 (1920x1080) load event stamps landscape aspect-ratio
  const landBtn = E.makeEl("land-btn", "BUTTON");
  landBtn.classList.add("thumb");
  landBtn.dataset.img = landPath;
  const landImg = E.makeEl("land-img", "IMG");
  landImg.classList.add("is-img-loading");
  landImg.naturalWidth = 1920;
  landImg.naturalHeight = 1080;
  landImg.setAttribute("src", "blob:land");
  landBtn.appendChild(landImg);
  E.thumbImgs.push(landImg);

  E.doc.dispatch("load", { target: landImg });
  assert.equal(landBtn.style.getPropertyValue("--thumb-ar"), "1.777778", "landscape load stamps 16:9 --thumb-ar");
  assert.equal(landBtn.style.getPropertyValue("--thumb-nat-w"), "1920px", "landscape load stamps --thumb-nat-w");

  // Multi-image grid (.mine-media.is-grid-2) must remain untouched by syncThumbAspect
  const gridBtn = E.makeEl("grid-btn", "BUTTON");
  gridBtn.classList.add("thumb");
  gridBtn.dataset.img = gridPath;
  const gridImg = E.makeEl("grid-img", "IMG");
  gridImg.classList.add("is-img-loading");
  gridImg.naturalWidth = 1179;
  gridImg.naturalHeight = 2556;
  gridImg.setAttribute("src", "blob:grid");
  gridImg._closest = (sel) => (sel.includes(".mine-media.is-grid-2") ? gridBtn : null);
  gridBtn.appendChild(gridImg);
  E.thumbImgs.push(gridImg);

  E.doc.dispatch("load", { target: gridImg });
  assert.equal(gridBtn.style.getPropertyValue("--thumb-ar"), "", "grid-2 thumb must not receive single-image --thumb-ar");
  assert.equal(gridImg.getAttribute("width"), null, "grid-2 img must not get width mutated");
}

// ─── Bug 3: iOS touch selection-quote race + drawer + desktop + keyboard ───
{
  const E = buildEnv({ touchMode: true });
  E.T.setView("calico");
  E.getEl("#v-calico").hidden = false;
  E.T.setSup({
    router: { alive: true, status: "idle" },
    entries: [
      { id: "e1", role: "calico", text: "第一段重点结论：请优先处理 iOS 状态栏同步", ts: 1000 },
      { id: "e2", role: "calico", text: "抽屉里的关键说明：保留单图自然比例", ts: 2000, reply_to: "e1" },
    ],
    workers: [], pending: [], pinned: [],
  });

  function makeMainSelection(text, entryId = "e2") {
    const msgEl = E.makeEl("msg-" + entryId, "DIV");
    msgEl.dataset.id = entryId;
    const spanEl = E.makeEl("msg-" + entryId + "-span", "SPAN");
    spanEl._closest = (sel) => {
      if (sel.includes("#super-thread .msg[data-id]")) return msgEl;
      return null;
    };
    msgEl._closest = (sel) => (sel.includes(".viewer.chatbg") ? E.getEl("#v-calico .viewer.chatbg") : null);
    const range = {
      startContainer: spanEl,
      endContainer: spanEl,
      startOffset: 0,
      endOffset: 0,
      commonAncestorContainer: spanEl,
      getBoundingClientRect: () => ({ top: 120, bottom: 140, left: 40, right: 240, width: 200, height: 20 }),
      getClientRects: () => [{ top: 120, bottom: 140, left: 40, right: 240, width: 200, height: 20 }],
    };
    return {
      isCollapsed: false,
      rangeCount: 1,
      toString: () => text,
      getRangeAt: () => range,
      removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
    };
  }

  function makeDrawerSelection(text) {
    const tdNode = E.makeEl("td-node-e2", "DIV");
    tdNode.dataset.entryId = "e2";
    const tdText = E.makeEl("td-text-e2", "DIV");
    tdText._closest = (sel) => {
      if (sel.includes("#td-list .td-node[data-entry-id] .td-text")) return tdText;
      if (sel.includes(".td-node[data-entry-id]")) return tdNode;
      return null;
    };
    const range = {
      startContainer: tdText,
      endContainer: tdText,
      startOffset: 0,
      endOffset: 0,
      commonAncestorContainer: tdText,
      getBoundingClientRect: () => ({ top: 160, bottom: 180, left: 30, right: 220, width: 190, height: 20 }),
      getClientRects: () => [{ top: 160, bottom: 180, left: 30, right: 220, width: 190, height: 20 }],
    };
    return {
      isCollapsed: false,
      rangeCount: 1,
      toString: () => text,
      getRangeAt: () => range,
      removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
    };
  }

  const mainBar = E.getEl("#sel-quote-bar");
  const mainBarBtn = E.getEl("#sel-quote-bar-btn");
  const tdBar = E.getEl("#td-sel-quote-bar");
  const tdBarBtn = E.getEl("#td-sel-quote-bar-btn");
  const popBtn = E.getEl("#sel-quote-btn");
  mainBarBtn._closest = (sel) => (sel.includes(".sel-quote-bar") ? mainBar : sel === "button" ? mainBarBtn : null);
  mainBar._closest = (sel) => (sel.includes(".sel-quote-bar") ? mainBar : null);
  tdBarBtn._closest = (sel) => (sel.includes(".sel-quote-bar") ? tdBar : sel === "button" ? tdBarBtn : null);
  tdBar._closest = (sel) => (sel.includes(".sel-quote-bar") ? tdBar : null);
  popBtn._closest = (sel) => (sel.includes(".sel-quote-pop") ? E.getEl("#sel-quote-pop") : sel === "button" ? popBtn : null);

  // 3a) iOS touch: selectionchange(isCollapsed) fires DURING press (after touchstart, before touchend/click)
  E.T.clearSetReplyCalls();
  const selA = makeMainSelection("优先处理 iOS 状态栏同步");
  E.setSelection(selA);
  E.doc.dispatch("selectionchange");
  E.advanceTimers(120);
  assert.equal(mainBar.classList.contains("is-open"), true, "3a: touch selection opens #sel-quote-bar");

  E.doc.dispatch("touchstart", { target: mainBarBtn });
  mainBarBtn.dispatch("touchstart", { touches: [{ clientX: 320, clientY: 700 }] });
  // WebKit collapses selection before touchend/click
  selA.isCollapsed = true;
  selA.rangeCount = 0;
  E.doc.dispatch("selectionchange");
  assert.equal(mainBar.classList.contains("is-open"), true, "3a: locked bar stays open across selectionchange collapse during press");
  mainBarBtn.dispatch("touchend", { changedTouches: [{ clientX: 321, clientY: 701 }] });
  // Synthetic click right after touchend must be deduped
  mainBarBtn.dispatch("click");
  const callsA = E.T.getSetReplyCalls();
  assert.equal(callsA.length, 1, "3a: bottom-most quote applies to main composer exactly once (never swallowed, never double-fired)");
  assert.equal(callsA[0].entryId, "e2");
  assert.equal(callsA[0].mode, "quote");
  assert.equal(callsA[0].excerptText, "优先处理 iOS 状态栏同步");
  assert.equal(mainBar.classList.contains("is-open"), false, "3a: bar closes after quote applies");

  // 3a2) iOS phone (<=760px) touch on historical (non-bottom-most) message routes to bottom composer quote bar exactly once (Plan 2: no mid-stream inline box)
  E.T.clearSetReplyCalls();
  E.T.clearInlineQuoteCalls();
  E.advanceTimers(600);
  const selHist = makeMainSelection("第一段重点结论", "e1");
  E.setSelection(selHist);
  E.doc.dispatch("selectionchange");
  E.advanceTimers(120);
  assert.equal(mainBar.classList.contains("is-open"), true, "3a2: touch selection on historical entry opens #sel-quote-bar");
  E.doc.dispatch("touchstart", { target: mainBarBtn });
  mainBarBtn.dispatch("touchstart", { touches: [{ clientX: 320, clientY: 700 }] });
  selHist.isCollapsed = true;
  selHist.rangeCount = 0;
  E.doc.dispatch("selectionchange");
  mainBarBtn.dispatch("touchend", { changedTouches: [{ clientX: 321, clientY: 701 }] });
  mainBarBtn.dispatch("click");
  const histCalls = E.T.getSetReplyCalls();
  assert.equal(histCalls.length, 1, "3a2: narrow (<=760px) historical selection routes to bottom composer setReply exactly once");
  assert.equal(histCalls[0].entryId, "e1");
  assert.equal(histCalls[0].mode, "quote");
  assert.equal(histCalls[0].excerptText, "第一段重点结论");
  assert.equal(histCalls[0].focus, true);
  assert.equal(E.T.getInlineQuoteCalls().length, 0, "3a2: narrow (<=760px) historical selection does not open mid-stream inline quote box");

  // 3a3) Wide touch (>760px, e.g. iPad) on historical message still routes to in-place quote comment exactly once
  {
    const EW = buildEnv({ touchMode: true, narrow: false });
    EW.T.setView("calico");
    EW.T.setSup({
      chat_revision: 1,
      router: { status: "idle", alive: true },
      entries: [
        { id: "e1", role: "calico", thread: "chat:main", text: "第一段重点结论：优先处理 iOS 状态栏同步与选区引用防吞点。", topic: "移动端修复" },
        { id: "e2", role: "calico", thread: "chat:main", text: "第二段最新结论：最底末条走底部主输入框。", topic: "移动端修复" },
      ],
      workers: [], pending: [], pinned: [],
    });
    const wBar = EW.getEl("#sel-quote-bar");
    const wBarBtn = EW.getEl("#sel-quote-bar-btn");
    const wMsg = EW.makeEl("msg-e1-w", "DIV");
    wMsg.dataset.id = "e1";
    const wSpan = EW.makeEl("msg-e1-w-span", "SPAN");
    wSpan._closest = (sel) => (sel.includes("#super-thread .msg[data-id]") ? wMsg : null);
    EW.setSelection({
      isCollapsed: false, rangeCount: 1, toString: () => "第一段重点结论",
      getRangeAt: () => ({ commonAncestorContainer: wSpan, startContainer: wSpan, endContainer: wSpan, getBoundingClientRect: () => ({ top: 200, bottom: 222, left: 40, right: 240, width: 200, height: 22 }) }),
      removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
    });
    EW.doc.dispatch("selectionchange");
    EW.advanceTimers(120);
    assert.equal(wBar.classList.contains("is-open"), true, "3a3: wide touch historical selection opens #sel-quote-bar");
    wBarBtn.dispatch("touchstart", { touches: [{ clientX: 320, clientY: 700 }] });
    wBarBtn.dispatch("touchend", { changedTouches: [{ clientX: 321, clientY: 701 }] });
    wBarBtn.dispatch("click");
    assert.equal(EW.T.getSetReplyCalls().length, 0, "3a3: wide (>760px) historical selection keeps inline quote box");
    const wIq = EW.T.getInlineQuoteCalls();
    assert.equal(wIq.length, 1, "3a3: wide (>760px) historical selection routes to openInlineQuoteComment exactly once");
    assert.equal(wIq[0].entryId, "e1");
    assert.equal(wIq[0].excerptText, "第一段重点结论");
  }

  // 3b) iOS touch: selectionchange(isCollapsed) fires right BEFORE touchstart/click
  E.T.clearSetReplyCalls();
  E.advanceTimers(600);
  const selB = makeMainSelection("第一段重点结论");
  E.setSelection(selB);
  E.doc.dispatch("selectionchange");
  E.advanceTimers(120);
  assert.equal(mainBar.classList.contains("is-open"), true, "3b: bar opens for second selection");

  selB.isCollapsed = true;
  selB.rangeCount = 0;
  E.doc.dispatch("selectionchange");
  E.advanceTimers(30); // user tap lands 30ms after premature selection collapse
  assert.equal(mainBar.classList.contains("is-open"), true, "3b: bar remains clickable within pre-press collapse grace window");
  E.doc.dispatch("pointerdown", { target: mainBarBtn });
  mainBarBtn.dispatch("pointerdown");
  mainBarBtn.dispatch("click");
  const callsB = E.T.getSetReplyCalls();
  assert.equal(callsB.length, 1, "3b: pre-press collapse still applies quote exactly once");
  assert.equal(callsB[0].excerptText, "第一段重点结论");

  // 3b2) iOS touch tapping .sel-quote-bar container (preview area) also locks & applies once
  E.T.clearSetReplyCalls();
  E.advanceTimers(600);
  const selBarTap = makeMainSelection("点击整条引用栏");
  E.setSelection(selBarTap);
  E.doc.dispatch("selectionchange");
  E.advanceTimers(120);
  assert.equal(mainBar.classList.contains("is-open"), true);
  E.doc.dispatch("touchstart", { target: mainBar });
  mainBar.dispatch("touchstart", { target: mainBar, touches: [{ clientX: 120, clientY: 700 }] });
  selBarTap.isCollapsed = true;
  selBarTap.rangeCount = 0;
  E.doc.dispatch("selectionchange");
  mainBar.dispatch("touchend", { target: mainBar, changedTouches: [{ clientX: 120, clientY: 700 }] });
  mainBar.dispatch("click", { target: mainBar });
  const callsBarTap = E.T.getSetReplyCalls();
  assert.equal(callsBarTap.length, 1, "3b2: tapping bar container applies quote exactly once");
  assert.equal(callsBarTap[0].excerptText, "点击整条引用栏");

  // 3c) iOS touch in Thread Drawer: selectionchange(isCollapsed) during press still sets drawerReplyTarget/Excerpt once
  E.T.resetDrawerReply();
  E.T.setDrawerOpen("e1");
  E.advanceTimers(600);
  const tdInput = E.getEl("#td-input");
  const beforeTdFocus = tdInput.focusedCount;
  const selC = makeDrawerSelection("保留单图自然比例");
  E.setSelection(selC);
  E.doc.dispatch("selectionchange");
  E.advanceTimers(120);
  assert.equal(tdBar.classList.contains("is-open"), true, "3c: drawer touch selection opens #td-sel-quote-bar");

  E.doc.dispatch("touchstart", { target: tdBarBtn });
  tdBarBtn.dispatch("touchstart", { touches: [{ clientX: 300, clientY: 720 }] });
  selC.isCollapsed = true;
  selC.rangeCount = 0;
  E.doc.dispatch("selectionchange");
  tdBarBtn.dispatch("touchend", { changedTouches: [{ clientX: 300, clientY: 720 }] });
  tdBarBtn.dispatch("click");
  const dr = E.T.getDrawerReply();
  assert.equal(dr.target, "e2", "3c: drawerReplyTarget updated");
  assert.equal(dr.excerpt, "保留单图自然比例", "3c: drawerReplyExcerpt updated");
  assert.equal(tdInput.focusedCount, beforeTdFocus + 1, "3c: drawer input focused exactly once");
  E.T.setDrawerOpen("");

  // 3d) iOS touch tapping outside bar dismisses immediately on selectionchange(isCollapsed)
  E.advanceTimers(600);
  const selD = makeMainSelection("外部点击取消");
  E.setSelection(selD);
  E.doc.dispatch("selectionchange");
  E.advanceTimers(120);
  assert.equal(mainBar.classList.contains("is-open"), true);
  const outsideEl = E.makeEl("outside", "DIV");
  E.doc.dispatch("pointerdown", { target: outsideEl });
  selD.isCollapsed = true;
  selD.rangeCount = 0;
  E.doc.dispatch("selectionchange");
  assert.equal(mainBar.classList.contains("is-open"), false, "3d: outside tap dismisses bar immediately");

  // 3e) Desktop mouse click on #sel-quote-btn + keyboard Enter/Space click work cleanly
  E.setTouchMode(false);
  E.T.clearSetReplyCalls();
  E.advanceTimers(600);
  const selDesktop = makeMainSelection("桌面鼠标划词");
  E.setSelection(selDesktop);
  E.doc.dispatch("pointerup", { target: E.doc.body });
  assert.equal(E.getEl("#sel-quote-pop").classList.contains("is-open"), true, "3e: desktop selection opens #sel-quote-pop");
  popBtn.dispatch("pointerdown");
  popBtn.dispatch("mousedown");
  popBtn.dispatch("click");
  const callsDesk = E.T.getSetReplyCalls();
  assert.equal(callsDesk.length, 1, "3e: desktop mouse click applies quote exactly once");
  assert.equal(callsDesk[0].excerptText, "桌面鼠标划词");

  // Keyboard click (Enter/Space on focused button without pointerdown/touchstart)
  E.T.clearSetReplyCalls();
  E.advanceTimers(600);
  const selKbd = makeMainSelection("键盘回车引用");
  E.setSelection(selKbd);
  E.doc.dispatch("selectionchange");
  popBtn.dispatch("click");
  const callsKbd = E.T.getSetReplyCalls();
  assert.equal(callsKbd.length, 1, "3e: keyboard click applies quote exactly once");
  assert.equal(callsKbd[0].excerptText, "键盘回车引用");
}

console.log("OK_IOS_PWA_THEME_THUMB_QUOTE");
`

	out, err := runNodeScript(t, "", script, appJSPath)
	if err != nil {
		t.Fatalf("iOS PWA theme/thumb/quote node test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK_IOS_PWA_THEME_THUMB_QUOTE") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
