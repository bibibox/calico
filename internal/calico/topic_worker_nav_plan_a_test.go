package calico

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSuperTopicsMultiTopicWorkerMetadata(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	sp := &Super{
		st: &State{
			Workers: map[string]*Worker{
				"wk-multi": {
					Name:        "wk-multi",
					Label:       "Multi-topic worker",
					Kind:        "codex",
					Status:      "working",
					Thread:      mainThread,
					OriginEntry: "e1",
					Topic:       "Primary Topic A",
					CreatedAt:   now.Add(-2 * time.Hour),
				},
				"wk-single": {
					Name:        "wk-single",
					Label:       "Single-topic worker",
					Kind:        "claude",
					Status:      "working",
					Thread:      mainThread,
					OriginEntry: "e5",
					Topic:       "Solo Topic C",
					CreatedAt:   now.Add(-1 * time.Hour),
				},
			},
			Entries: []*Entry{
				{ID: "e1", Role: "user", Thread: mainThread, Topic: "Primary Topic A", Text: "Start primary topic A", At: now.Add(-2 * time.Hour)},
				{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Primary Topic A", Text: "Dispatched wk-multi for topic A", At: now.Add(-115 * time.Minute), Re: &Quote{Entry: "e1", Who: "you", Text: "Start primary topic A"}},
				{ID: "e3", Role: "user", Thread: mainThread, Topic: "Secondary Topic B", Text: "Follow up on cache issue", At: now.Add(-90 * time.Minute)},
				{ID: "e4", Role: "calico", Thread: mainThread, Topic: "Secondary Topic B", Text: "wk-multi also checked the cache layer", At: now.Add(-85 * time.Minute), Re: &Quote{Entry: "e3", Who: "you", Worker: "wk-multi", Text: "Follow up on cache issue"}},
				{ID: "e5", Role: "user", Thread: mainThread, Topic: "Solo Topic C", Text: "Review solo spec", At: now.Add(-60 * time.Minute)},
				{ID: "e6", Role: "calico", Thread: mainThread, Topic: "Solo Topic C", Text: "Dispatched wk-single for solo spec", At: now.Add(-55 * time.Minute), Re: &Quote{Entry: "e5", Who: "you", Text: "Review solo spec"}},
				// Recent entry inside the loaded window so e1..e6 are before cutStart.
				{ID: "e7", Role: "user", Thread: mainThread, Text: "Recent unrelated message", At: now.Add(-5 * time.Minute)},
			},
		},
	}

	topics := projectFixtureTopics(sp, now, nil, nil)
	if len(topics) < 3 {
		t.Fatalf("expected >=3 windowed-out topics, got %d: %+v", len(topics), topics)
	}
	byRoot := make(map[string]SuperTopicView, len(topics))
	for _, tp := range topics {
		byRoot[tp.RootID] = tp
	}

	tpA, ok := byRoot["e1"]
	if !ok {
		t.Fatalf("missing primary topic e1 in %+v", topics)
	}
	if tpA.Topic != "Primary Topic A" || !slices.Contains(tpA.Workers, "wk-multi") {
		t.Fatalf("primary topic e1 missing topic/worker metadata: %+v", tpA)
	}

	tpB, ok := byRoot["e3"]
	if !ok {
		t.Fatalf("missing secondary topic e3 in %+v", topics)
	}
	if tpB.Topic != "Secondary Topic B" || !slices.Contains(tpB.Workers, "wk-multi") {
		t.Fatalf("secondary topic e3 missing topic/worker metadata: %+v", tpB)
	}

	tpC, ok := byRoot["e5"]
	if !ok {
		t.Fatalf("missing solo topic e5 in %+v", topics)
	}
	if tpC.Topic != "Solo Topic C" || !slices.Contains(tpC.Workers, "wk-single") {
		t.Fatalf("solo topic e5 missing topic/worker metadata: %+v", tpC)
	}
}

func TestWebTopicWorkerNavPlanA(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert/strict");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const bundle = require("./scripts/web-bundle.cjs");
const webAppSrc = bundle.readWebInlinedAppJS();
const webCssSrc = bundle.readWebAppCSS();

// ─── 1. Static CSS contracts in web/ ───
{
  const name = "web/app.css", css = webCssSrc;
  assert.ok(
    css.includes(".sd-back-label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }"),
    name + " must smoothly truncate .sd-back-label on narrow widths",
  );
  assert.ok(
    !css.includes(".wd-head > .sd-back .sd-back-label {\n    position: absolute;"),
    name + " must NOT hide concrete topic back label on mobile <=760px",
  );
  assert.ok(
    css.includes(".wd-head > .sd-back {\n    max-width: 112px;") &&
      css.includes(".wd-head > .sd-back { max-width: 96px; }"),
    name + " must constrain concrete mobile .wd-head > .sd-back widths cleanly",
  );
}

// ─── 2. Runtime VM harness in web/app.js ───
function createHarness(bundleName, src) {
  let focusedEl = null;
  let nowMs = 1000;
  const docListeners = new Map();
  const winListeners = new Map();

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
  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&#39;/g, "'").replace(/&amp;/g, "&");
  }
  function stripTags(html) {
    return String(html || "").replace(/<[^>]*>/g, "");
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    const s = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*[^>]*>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(s))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        cur._rawText = (cur._rawText || "") + decodeAttr(m[2]);
        continue;
      }
      const full = m[1];
      const tagM = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!tagM) continue;
      const isClose = tagM[1] === "/";
      const tag = tagM[2].toUpperCase();
      const attrStr = tagM[3] || "";
      const isSelf = tagM[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE" || tag === "RECT" || tag === "LINE";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
      }
      const top = stack[stack.length - 1];
      top.appendChild(node);
      if (!isSelf) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part === ":popover-open") {
        if (node._popoverOpen) return true;
        continue;
      }
      let ok = true;
      let rest = part;
      const attrMatches = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrMatches.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clsMatches = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clsMatches) {
        if (!node.classList?.contains(cm.slice(1))) ok = false;
        rest = rest.replace(cm, "");
      }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrMatches) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) {
          ok = false;
        }
      }
      if (ok) return true;
    }
    return false;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _innerHTML = "";
    const el = {
      id, tagName, value: "",
      _className: "", _popoverOpen: false, _rawText: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "", src: "",
      dataset: {}, children: [], selectedOptions: [], options: [],
      scrollTop: 0, scrollLeft: 0, scrollHeight: 1200, clientHeight: 600, scrollWidth: 390, clientWidth: 390,
      offsetWidth: 390, offsetHeight: 776, offsetLeft: 0, offsetParent: {}, isConnected: true,
      _qs: {}, _qsa: {},
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._rawText;
      },
      set textContent(v) {
        const s = String(v ?? "");
        el._rawText = s; _innerHTML = s; el.children = [];
      },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) {
        const s = String(v ?? "");
        _innerHTML = s; el._rawText = stripTags(s); parseHtmlInto(el, s);
      },
      get childElementCount() { return el.children.length; },
      get firstElementChild() { return el.children[0] || null; },
      style: {
        top: "", right: "", left: "", bottom: "", width: "", maxWidth: "", transform: "", opacity: "", transition: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
      dispatch(type, ev = {}) {
        const e = {
          type, target: ev.target || el, currentTarget: el,
          key: ev.key || "", newState: ev.newState || "",
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          ...ev,
        };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) {
          if (matchesSimple(cur, sel)) return cur;
          cur = cur.parentNode || cur.parentElement;
        }
        return null;
      },
      contains(node) {
        let cur = node;
        while (cur) {
          if (cur === el) return true;
          cur = cur.parentNode || cur.parentElement;
        }
        return false;
      },
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        const hits = collect(el, (n) => matchesSimple(n, sel));
        if (hits.length) return hits[0];
        const c = makeEl(id + ":" + sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) {
        if (el._qsa[sel]) return el._qsa[sel];
        return collect(el, (n) => matchesSimple(n, sel));
      },
      setAttribute(k, v) {
        const sv = String(v);
        attrs.set(k, sv);
        if (k === "id") el.id = sv;
        if (k === "class") el.classList._setFromString(sv);
        if (k === "title") el.title = sv;
        if (k === "href") el.href = sv;
        if (k === "hidden") el.hidden = true;
        if (k.startsWith("data-")) {
          const prop = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[prop] = sv;
        }
      },
      getAttribute(k) {
        if (k === "title" && !attrs.has(k)) return el.title;
        return attrs.has(k) ? attrs.get(k) : null;
      },
      removeAttribute(k) { attrs.delete(k); if (k === "title") el.title = ""; },
      hasAttribute(k) { return attrs.has(k); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; n.parentElement = el; el.children.push(n); } },
      appendChild(c) { c.parentNode = el; c.parentElement = el; el.children.push(c); return c; },
      insertBefore(n, ref) { n.parentNode = el; n.parentElement = el; const i = ref ? el.children.indexOf(ref) : -1; if (i >= 0) el.children.splice(i, 0, n); else el.children.push(n); return n; },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); c.parentNode = null; c.parentElement = null; return c; },
      remove() { if (el.parentNode) el.parentNode.removeChild(el); },
      after() {},
      focus() { focusedEl = el; },
      blur() { if (focusedEl === el) focusedEl = null; },
      click() { el.dispatch("click"); },
      scrollIntoView() {},
      showPopover() { el._popoverOpen = true; el.dispatch("toggle", { newState: "open" }); },
      hidePopover() { const was = el._popoverOpen; el._popoverOpen = false; if (was) el.dispatch("toggle", { newState: "closed" }); },
      showModal() { el.open = true; },
      close() { el.open = false; },
      getBoundingClientRect() { return { top: 48, bottom: 80, left: 0, right: 390, width: 390, height: 32 }; },
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const el = makeEl(id);
      el.parentElement = makeEl(id + ":parent");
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
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

  // Wire drawer header parentage so .wd-head gets .has-back.
  const wdDrawer = getEl("#worker-drawer");
  const wdHead = makeEl("wd-head", "HEADER");
  wdHead.classList.add("wd-head", "sd-head");
  wdDrawer._qs[".wd-head"] = wdHead;
  const wdBack = getEl("#wd-return");
  wdHead.appendChild(wdBack);
  const wdTopicBtn = getEl("#wd-topic-btn");
  wdHead.appendChild(wdTopicBtn);
  getEl("#wd-topic-menu").appendChild(getEl("#wd-topic-list"));
  getEl("#wd-more-menu").appendChild(getEl("#wd-mp-info"));

  const tdDrawer = getEl("#thread-drawer");
  const tdHead = makeEl("td-head", "HEADER");
  tdHead.classList.add("td-head", "sd-head");
  tdDrawer._qs[".td-head"] = tdHead;
  tdHead.appendChild(getEl("#td-return"));

  const fvDrawer = getEl("#file-view");
  const fvHead = makeEl("fv-head", "HEADER");
  fvHead.classList.add("fv-head", "sd-head");
  fvDrawer._qs[".fv-head"] = fvHead;
  fvHead.appendChild(getEl("#fv-return"));
  const fvClose = makeEl("fv-close", "BUTTON");
  fvClose.setAttribute("data-fv-close", "");
  fvDrawer.appendChild(fvClose);

  for (const sel of [
    "#file-view", "#file-scrim", "#thread-drawer", "#thread-scrim",
    "#worker-drawer", "#worker-scrim", "#super-search", "#calico-menu",
    "#fv-return", "#td-return", "#wd-return", "#wd-topic-btn", "#wd-topic-count",
  ]) {
    getEl(sel).hidden = true;
  }
  getEl("#notes-pane").classList.add("is-hidden");

  const histEntries = [{ state: null, url: "http://127.0.0.1:7788/#/calico" }];
  let histIdx = 0;
  function applyHistUrl(url) {
    if (typeof url !== "string" || !url) return;
    const hashIdx = url.indexOf("#");
    if (hashIdx >= 0) ctx.location.hash = url.slice(hashIdx);
    ctx.location.href = url.startsWith("http") ? url : "http://127.0.0.1:7788/" + ctx.location.hash;
  }
  function firePopstate() {
    for (const fn of [...(winListeners.get("popstate") || [])]) fn({ type: "popstate", state: ctx.history.state });
  }

  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    get activeElement() { return focusedEl; },
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = docListeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = {
        type, key: ev.key || "", target: ev.target || doc.body,
        defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        stopImmediatePropagation() {},
        ...ev,
      };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: {
      get state() { return histEntries[histIdx].state; },
      get length() { return histEntries.length; },
      pushState(s, _, url) {
        histEntries.splice(histIdx + 1);
        histEntries.push({ state: s ? JSON.parse(JSON.stringify(s)) : null, url: url || ctx.location.href });
        histIdx = histEntries.length - 1;
        applyHistUrl(url);
      },
      replaceState(s, _, url) {
        histEntries[histIdx] = { state: s ? JSON.parse(JSON.stringify(s)) : null, url: url || histEntries[histIdx].url };
        applyHistUrl(url);
      },
      go(delta) {
        const next = histIdx + delta;
        if (next < 0 || next >= histEntries.length || next === histIdx) return;
        histIdx = next;
        applyHistUrl(histEntries[histIdx].url);
        firePopstate();
      },
      back() { ctx.history.go(-1); },
    },
    navigator: { platform: "iPhone", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 390, innerHeight: 844,
    visualViewport: { height: 844, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: { showPopover() {} } },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "plan-a-uuid" },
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
      matches: (q.includes("max-width: 760px") && ctx.innerWidth <= 760)
        || (q.includes("max-width: 1000px") && ctx.innerWidth <= 1000)
        || (q.includes("max-width: 1180px") && ctx.innerWidth <= 1180)
        || (q.includes("min-width: 1px"))
        || (q.includes("min-width: 1181px") && ctx.innerWidth >= 1181)
        || (q.includes("min-width: 1281px") && ctx.innerWidth >= 1281)
        || (q.includes("min-width: 1360px") && ctx.innerWidth >= 1360),
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
    removeEventListener() {},
    dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
    fetch: async () => ({
      ok: true, status: 200,
      headers: { get: () => "application/json" },
      json: async () => ({ ok: true, agents: [], shells: [], machines: [], messages: [] }),
      blob: async () => new Blob(["# Test\n"]),
    }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const instrumented = src.replace(
    marker,
    "  globalThis.__test = {"
    + " route, setView: (v) => { view = v; },"
    + " setSup: (s) => { sup = normSup(s); },"
    + " setState: (s) => { state = { agents: [], shells: [], machines: [], ...s }; },"
    + " setSidePaneOverlay: (v) => { sidePaneOverlay = v; },"
    + " setSidePanePref: (v) => { sidePanePref = v; },"
    + " syncNotebookVisibility, switchNotebookTab,"
    + " openThreadDrawer, closeThreadDrawer,"
    + " openWorkerDrawer, closeWorkerDrawer, syncWorkerDrawerMeta,"
    + " showFilePane, closeFilePane,"
    + " isWdTopicMenuOpen, isWdMoreOpen, closeWdTopicMenu, closeWdMoreMenu,"
    + " setWdTodos: (items) => { wdTodosState = { items }; setWdTodoOpen(true); },"
    + " openWdComposer: () => { wdComposerOpen = true; syncWorkerComposerUI(); wdInputEl.value = ''; wdInputEl.focus(); },"
    + " pushFileNav: (p) => { fileNavStack.push({ path: p, reqPath: p, name: p.split('/').pop(), scrollTop: 30, scrollLeft: 0 }); pushDrawerHistoryDepth(totalDrawerReturnDepth()); syncDrawerBackButtons(); },"
    + " getNotesOpen: () => notesOpen,"
    + " getActiveThreadRoot: () => activeThreadRoot,"
    + " getActiveWorkerKey: () => activeWorkerKey,"
    + " getReturnStack: () => drawerReturnStack.map((x) => ({ ...x })),"
    + " getFileNavStack: () => fileNavStack.map((x) => ({ ...x }))"
    + " };\n})();",
  );
  topicFixture.install(ctx);
  vm.runInNewContext(topicFixture.instrument(instrumented), ctx, { filename: bundleName });
  return {
    ctx, T: ctx.__test, I: ctx.CalicoI18n, getEl, doc, wdHead, fvClose,
    getFocused: () => focusedEl,
    getHistIdx: () => histIdx,
    bumpTime: (ms) => { nowMs += ms; },
  };
}

{
  const bundleName = "web/app.js", bundleSrc = webAppSrc;
  const H = createHarness(bundleName, bundleSrc);
  const { ctx, T, I, getEl, doc, wdHead, fvClose } = H;
  I.setLang("zh");

  T.setState({
    agents: [
      { pane_id: "p-solo", name: "wk-solo", label: "单话题任务", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/solo" },
      { pane_id: "p-pair", name: "wk-pair", label: "双话题任务", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/pair" },
      { pane_id: "p-tri", name: "wk-tri", label: "三话题任务", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/tri" },
    ],
  });
  T.setSup({
    router: { alive: true, status: "idle" },
    workers: [
      { name: "wk-solo", label: "单话题任务", topic: "单话题需求评审", pane_id: "p-solo", kind: "claude", status: "working", ended: false },
      { name: "wk-pair", label: "双话题任务", topic: "主话题A", pane_id: "p-pair", kind: "codex", status: "working", ended: false },
      { name: "wk-tri", label: "三话题任务", topic: "主话题A", pane_id: "p-tri", kind: "codex", status: "working", ended: false },
    ],
    entries: [
      // Solo topic
      { id: "r-solo", role: "user", topic: "单话题需求评审", text: "推进单话题需求评审", at: "2026-12-05T10:00:00Z" },
      { id: "r-solo-2", role: "calico", topic: "单话题需求评审", text: "已派 wk-solo 处理", at: "2026-12-05T10:01:00Z", re: { entry: "r-solo", worker: "wk-solo", text: "推进单话题需求评审" } },

      // Primary topic A (linked to wk-pair and wk-tri)
      { id: "r-a", role: "user", topic: "主话题A", text: "推进主话题A", at: "2026-12-05T08:00:00Z" },
      { id: "r-a-2", role: "calico", topic: "主话题A", text: "已派 wk-pair 和 wk-tri 处理主话题A", at: "2026-12-05T08:05:00Z", re: { entry: "r-a", worker: "wk-pair", text: "推进主话题A" } },

      // Secondary topic B (linked to wk-pair and wk-tri)
      { id: "r-b", role: "user", topic: "次要话题B", text: "核查次要话题B缓存", at: "2026-12-05T11:00:00Z" },
      { id: "r-b-2", role: "calico", topic: "次要话题B", text: "wk-pair 与 wk-tri 已排查次要话题B", at: "2026-12-05T11:05:00Z", re: { entry: "r-b", worker: "wk-pair", text: "核查次要话题B缓存" } },

      // Tertiary topic C (linked to wk-tri only)
      { id: "r-c", role: "user", topic: "第三话题C", text: "验证第三话题C脚本", at: "2026-12-05T12:00:00Z" },
      { id: "r-c-2", role: "calico", topic: "第三话题C", text: "已让 wk-tri 顺手验证第三话题C", at: "2026-12-05T12:05:00Z", re: { entry: "r-c", worker: "wk-tri", text: "验证第三话题C脚本" } },
    ],
  });

  T.route();
  assert.equal(T.getActiveWorkerKey(), null);

  // ── Case 3: 直进 Worker（主聊天流 / 左侧列表，无话题来源栈）左无返回键，右显清晰溯源胶囊；移动端切换话题关闭 Worker 抽屉 ──
  T.openWorkerDrawer({ worker: "wk-solo", paneId: "p-solo" });
  assert.equal(getEl("#wd-return").hidden, true, bundleName + ": direct open has no left back button");
  assert.equal(getEl("#wd-topic-btn").hidden, false, bundleName + ": direct open shows single provenance topic pill");
  assert.equal(getEl("#wd-topic-btn").classList.contains("is-other-topics"), false);
  assert.equal(getEl("#wd-topic-label").textContent, "单话题需求评审");
  assert.equal(getEl("#wd-topic-count").hidden, true);
  getEl("#wd-topic-btn").dispatch("click");
  assert.equal(T.getActiveThreadRoot(), "r-solo", bundleName + ": clicking direct provenance pill opens topic filter");
  assert.equal(T.getActiveWorkerKey(), null, bundleName + ": mobile linked-topic click closes worker drawer");
  T.closeThreadDrawer({ immediate: true });

  T.openWorkerDrawer({ worker: "wk-pair", paneId: "p-pair" });
  assert.equal(getEl("#wd-return").hidden, true);
  assert.equal(getEl("#wd-topic-label").textContent, "主话题A");
  assert.equal(getEl("#wd-topic-count").hidden, false);
  assert.equal(getEl("#wd-topic-count").textContent, "+1");
  assert.equal(getEl("#wd-topic-list").querySelectorAll(".wd-topic-source").length, 0, bundleName + ": direct open popover has no source footer");
  assert.equal(getEl("#wd-topic-list").querySelectorAll(".wd-topic-item[data-wd-thread-root]").length, 2);
  // Popover keyboard nav + Escape closes popover only
  getEl("#wd-topic-btn").dispatch("keydown", { key: "ArrowDown" });
  assert.equal(T.isWdTopicMenuOpen(), true);
  H.bumpTime(200);
  doc.dispatch("keydown", { key: "Escape" });
  assert.equal(T.isWdTopicMenuOpen(), false, bundleName + ": 1st Escape closes topic popover only");
  assert.equal(T.getActiveWorkerKey(), "wk-pair", bundleName + ": worker drawer remains open after closing popover");
  assert.equal(H.getFocused(), getEl("#wd-topic-btn"), bundleName + ": Escape restores focus to trigger");
  T.closeWorkerDrawer({ immediate: true });

  // From 小本本「进行中」(returnTo.kind === "notes"): left shows ← 小本本, right STILL shows provenance topic
  T.setSidePaneOverlay("notes");
  T.syncNotebookVisibility({ immediate: true });
  T.openWorkerDrawer({ worker: "wk-solo", paneId: "p-solo", returnTo: { kind: "notes", tab: "notes", scrollTop: 80 } });
  assert.equal(getEl("#wd-return").hidden, false);
  assert.equal(getEl("#wd-return-label").textContent, "小本本");
  assert.equal(getEl("#wd-topic-btn").hidden, false, bundleName + ": notes-origin worker still shows provenance topic pill");
  assert.equal(getEl("#wd-topic-label").textContent, "单话题需求评审");
  T.closeWorkerDrawer({ dismissAll: true });

  // ── Case 4: × 一键全关 & Esc 语义 vs ← / 移动端系统返回逐层回退（Mobile 390x844） ──
  const hist4 = H.getHistIdx();
  T.setSidePaneOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  getEl("#np-body").scrollTop = 130;
  T.openWorkerDrawer({ worker: "wk-pair", paneId: "p-pair", returnTo: { kind: "notes", tab: "threads", scrollTop: 130 } });
  assert.equal(T.getReturnStack().length, 1, bundleName + ": return stack [notes] active");
  assert.equal(H.getHistIdx(), hist4 + 1, bundleName + ": 1 synthetic mobile history entry pushed");

  // 4a) Clicking #wd-close (×) closes right drawer straight to main chat, clears stack & unwinds ALL history
  getEl("#wd-close").dispatch("click");
  assert.equal(T.getActiveWorkerKey(), null, bundleName + ": × closes worker drawer");
  assert.equal(T.getNotesOpen(), false, bundleName + ": × does NOT reopen mobile notes");
  assert.equal(T.getReturnStack().length, 0, bundleName + ": × clears entire return stack");
  assert.equal(getEl("#wd-return").hidden, true);
  assert.equal(H.getHistIdx(), hist4, bundleName + ": × unwinds all synthetic mobile history cleanly");

  // 4b) Esc inner-layer priority (todo sheet -> composer -> full close) & full close clears stack + history
  T.setSidePaneOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  T.openWorkerDrawer({ worker: "wk-pair", paneId: "p-pair", returnTo: { kind: "notes", tab: "threads", scrollTop: 130 } });
  assert.equal(T.getReturnStack().length, 1);
  assert.equal(H.getHistIdx(), hist4 + 1);

  T.setWdTodos([{ content: "Step 1", status: "in_progress" }]);
  H.bumpTime(200);
  doc.dispatch("keydown", { key: "Escape" });
  assert.equal(getEl("#wd-dock-wrap").classList.contains("is-todo-open"), false, bundleName + ": Esc closes todo sheet first");
  assert.equal(T.getActiveWorkerKey(), "wk-pair", bundleName + ": drawer stays open after closing todo sheet");

  T.openWdComposer();
  H.bumpTime(200);
  doc.dispatch("keydown", { key: "Escape" });
  assert.equal(getEl("#wd-composer").hidden, true, bundleName + ": Esc collapses empty focused composer next");
  assert.equal(T.getActiveWorkerKey(), "wk-pair", bundleName + ": drawer stays open after collapsing composer");

  H.bumpTime(200);
  doc.dispatch("keydown", { key: "Escape" });
  assert.equal(T.getActiveWorkerKey(), null, bundleName + ": final Esc closes entire drawer straight to main chat");
  assert.equal(T.getNotesOpen(), false);
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(H.getHistIdx(), hist4, bundleName + ": final Esc unwinds all synthetic mobile history");

  // 4c) File drawer × with nested drawerReturnStack + fileNavStack (depth 2!) unwinds all depths cleanly
  T.setSidePaneOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  T.showFilePane({ returnTo: { kind: "notes", tab: "threads", scrollTop: 130 } });
  T.pushFileNav("/tmp/a.md");
  assert.equal(T.getReturnStack().length, 1);
  assert.equal(T.getFileNavStack().length, 1);
  assert.equal(H.getHistIdx(), hist4 + 2);
  getEl("#file-view").dispatch("click", { target: fvClose });
  assert.equal(getEl("#app").classList.contains("has-file"), false);
  assert.equal(T.getNotesOpen(), false);
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(T.getFileNavStack().length, 0);
  assert.equal(H.getHistIdx(), hist4, bundleName + ": file × unwinds drawerReturnStack + fileNavStack history completely");

  // 4d) Contrast: mobile system Back (history.back) returns to 小本本 with scrollTop preserved
  T.setSidePaneOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  getEl("#np-body").scrollTop = 135;
  T.openWorkerDrawer({ worker: "wk-pair", paneId: "p-pair", returnTo: { kind: "notes", tab: "threads", scrollTop: 135 } });
  assert.equal(H.getHistIdx(), hist4 + 1);
  ctx.history.back();
  assert.equal(T.getActiveWorkerKey(), null);
  assert.equal(T.getNotesOpen(), true, bundleName + ": system back returns to 小本本");
  assert.equal(getEl("#np-body").scrollTop, 135);
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(H.getHistIdx(), hist4);

  // ── Case 5: Desktop 1440x900 — Worker #wd-topic-btn switches center topic filter in-place while keeping Worker drawer open ──
  ctx.innerWidth = 1440; ctx.innerHeight = 900;
  ctx.dispatchEvent({ type: "resize" });
  T.setSidePanePref("none");
  T.syncNotebookVisibility({ immediate: true });
  const histDesktop = H.getHistIdx();

  T.openWorkerDrawer({ worker: "wk-solo", paneId: "p-solo" });
  getEl("#wd-topic-btn").dispatch("click");
  assert.equal(T.getActiveThreadRoot(), "r-solo", bundleName + ": desktop #wd-topic-btn activates center topic filter");
  assert.equal(T.getActiveWorkerKey(), "wk-solo", bundleName + ": desktop #wd-topic-btn keeps Worker drawer open");
  assert.equal(H.getHistIdx(), histDesktop + 1, bundleName + ": Back leads out of the topic");

  getEl("#wd-close").dispatch("click");
  assert.equal(T.getActiveWorkerKey(), null, bundleName + ": desktop × closes Worker drawer");
  assert.equal(T.getActiveThreadRoot(), "r-solo", bundleName + ": closing Worker drawer preserves active center topic filter");
  T.closeThreadDrawer({ immediate: true });

  T.openWorkerDrawer({ worker: "wk-pair", paneId: "p-pair" });
  H.bumpTime(200);
  doc.dispatch("keydown", { key: "Escape" });
  assert.equal(T.getActiveWorkerKey(), null, bundleName + ": desktop Esc closes Worker drawer cleanly");
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(H.getHistIdx(), histDesktop + 2, "the topic opened and left: a step each");
}

console.log("ALL_TOPIC_WORKER_NAV_PLAN_A_TESTS_OK");
`
	out, err := runTopicNodeScript(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("topic-worker nav Plan A test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ALL_TOPIC_WORKER_NAV_PLAN_A_TESTS_OK") {
		t.Fatalf("missing completion marker in output:\n%s", out)
	}
}
